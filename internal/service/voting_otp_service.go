package service

import (
	"context"
	crand "crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/google/uuid"
)

const (
	voterOTPTTL        = 10 * time.Minute
	voterMaxOTPAttempt = 5
)

type VoterRepository interface {
	FindByEmailHash(ctx context.Context, tenantID, electionID uuid.UUID, emailHash string) (domain.Voter, error)
	FindByID(ctx context.Context, tenantID, electionID, voterID uuid.UUID) (domain.Voter, error)
	FindOrCreateDomainVoter(ctx context.Context, tenantID, electionID uuid.UUID, emailHash, emailPlain, fullName string) (domain.Voter, error)
}

type TokenVaultRepository interface {
	GetElectionKeys(ctx context.Context, tenantID, electionID uuid.UUID) (pubB64 string, privEnc []byte, err error)
	ListPositionKeys(ctx context.Context, tenantID, electionID uuid.UUID) ([]domain.PositionKey, error)
	GetPositionKey(ctx context.Context, tenantID, electionID, positionID uuid.UUID) (domain.PositionKey, error)
	IssueTokensIdempotent(ctx context.Context, tenantID, electionID, voterID uuid.UUID, reqs []store.BlindIssueRequest, signFn func(positionID uuid.UUID, blindedMsg []byte) ([]byte, error)) ([]store.BlindIssueResult, error)
}

type BallotBoxRepository interface {
	InsertBallots(ctx context.Context, tenantID, electionID uuid.UUID, items []store.BallotCastItem) error
}

type voterOTPRecord struct {
	TenantID   uuid.UUID `json:"t"`
	ElectionID uuid.UUID `json:"e"`
	VoterID    uuid.UUID `json:"v"`
	CodeHash   string    `json:"h"`
	Attempts   int       `json:"a"`
	Email      string    `json:"m,omitempty"`
	Phone      string    `json:"p,omitempty"`
}

type voterChannelRecord struct {
	Email string `json:"m,omitempty"`
	Phone string `json:"p,omitempty"`
}

type EligiblePosition struct {
	Position      domain.Position
	Candidates    []domain.Candidate
	RSAModulusB64 string
}

type PersonalizedBallot struct {
	Election      domain.Election
	Voter         domain.Voter
	ElectionPubB64 string
	Positions     []EligiblePosition
}

const maxPublicKeyCacheElections = 256

type pubKeyCacheKey struct {
	tenantID   uuid.UUID
	electionID uuid.UUID
}

type cachedPosPublicKey struct {
	pub        *rsa.PublicKey
	verifier   *crypto.BlindVerifier
	modulusB64 string
}

type cachedElectionPublicKeys struct {
	electionPubB64 string
	byPosition     map[uuid.UUID]cachedPosPublicKey
}

type VotingService struct {
	elections ElectionRepo
	config    BallotConfigReader
	voters    VoterRepository
	tokens    TokenVaultRepository
	ballots   BallotBoxRepository
	cache     cache.Store
	limiter   *cache.RateLimiter
	mailer       mailer.Sender
	sms          mailer.SMSSender
	kek          []byte
	otpPepper    []byte
	voterIPLimit int64
	otpTTL       time.Duration
	sessionTTL   time.Duration

	// Bounded O(1) cache of immutable PUBLIC keys/verifiers only.
	// Private signing keys are NEVER cached so DestroyPositionSigningKeys takes effect immediately.
	pubCacheMu sync.RWMutex
	pubCache   map[pubKeyCacheKey]*cachedElectionPublicKeys
}

// SetVoterIPRateLimit configures the per-IP voter OTP quota (set high enough for campus NAT Wi-Fi).
func (s *VotingService) SetVoterIPRateLimit(limit int64) {
	if limit > 0 {
		s.voterIPLimit = limit
	}
}

// SetOTPTTL configures the lifetime of voter OTP challenges.
func (s *VotingService) SetOTPTTL(ttl time.Duration) {
	if ttl > 0 {
		s.otpTTL = ttl
	}
}

// SetVoterSessionTTL configures the lifetime of cached voter notification channels.
func (s *VotingService) SetVoterSessionTTL(ttl time.Duration) {
	if ttl > 0 {
		s.sessionTTL = ttl
	}
}

func (s *VotingService) effectiveOTPTTL() time.Duration {
	if s.otpTTL > 0 {
		return s.otpTTL
	}
	return voterOTPTTL
}

func (s *VotingService) effectiveSessionTTL() time.Duration {
	if s.sessionTTL > 0 {
		return s.sessionTTL
	}
	return 30 * time.Minute
}

func NewVotingService(
	elections ElectionRepo,
	cfg BallotConfigReader,
	voters VoterRepository,
	tokens TokenVaultRepository,
	ballots BallotBoxRepository,
	c cache.Store,
	mail mailer.Sender,
	kek, otpPepper []byte,
) *VotingService {
	return &VotingService{
		elections: elections,
		config:    cfg,
		voters:    voters,
		tokens:    tokens,
		ballots:   ballots,
		cache:     c,
		limiter:   cache.NewRateLimiter(c),
		mailer:    mail,
		kek:       kek,
		otpPepper: otpPepper,
		pubCache:  make(map[pubKeyCacheKey]*cachedElectionPublicKeys),
	}
}

// SetSMSSender enables optional SMS OTP delivery when a voter provides a phone number.
func (s *VotingService) SetSMSSender(sms mailer.SMSSender) {
	s.sms = sms
}

// RequestVoterOTP checks eligibility without leaking voter roll membership (anti-enumeration),
// enforces per-IP and per-email rate limits, stores a hashed 6-digit OTP, and dispatches
// the code to email (and optionally SMS when a phone number is provided).
func (s *VotingService) RequestVoterOTP(
	ctx context.Context,
	tenant domain.Tenant,
	election domain.Election,
	rawFullName, rawEmail, rawPhone, clientIP string,
) (challengeID string, err error) {
	if election.Status != domain.StatusOpen {
		return "", errors.New("voting is not currently open for this election")
	}
	fullName := strings.TrimSpace(rawFullName)
	if len(fullName) < 2 {
		return "", errors.New("enter your full name")
	}
	email, err := mailer.ValidateEmail(rawEmail)
	if err != nil {
		return "", errors.New("enter a valid email address")
	}
	phone := ""
	if strings.TrimSpace(rawPhone) != "" {
		phone, err = mailer.NormalizePhone(rawPhone)
		if err != nil {
			return "", errors.New("enter a valid phone number")
		}
	}

	ipLimit := s.voterIPLimit
	if ipLimit <= 0 {
		ipLimit = 1500
	}
	if allowed, _, _ := s.limiter.Allow(ctx, "voter_otp_ip", clientIP, ipLimit, 5*time.Minute); !allowed {
		return "", errors.New("too many verification requests from your network; wait a few minutes")
	}
	emailHash := crypto.HashIdentifier(s.otpPepper, email)
	if allowed, _, _ := s.limiter.Allow(ctx, "voter_otp_email", tenant.ID.String()+":"+emailHash, 4, 10*time.Minute); !allowed {
		return "", errors.New("too many verification codes sent to this address; wait a few minutes")
	}

	challengeID, err = crypto.RandomTokenHex(24)
	if err != nil {
		return "", err
	}

	// Verify domain requirement if DOMAIN_ONLY or HYBRID
	if election.EligibilityMode == domain.EligibilityDomainOnly || election.EligibilityMode == domain.EligibilityHybrid {
		if tenant.AllowedEmailDomain == "" || store.EmailDomain(email) != strings.ToLower(tenant.AllowedEmailDomain) {
			// Anti-enumeration: return opaque challenge ID without sending email/SMS
			return challengeID, nil
		}
	}

	var voter domain.Voter
	if election.EligibilityMode == domain.EligibilityDomainOnly {
		voter, err = s.voters.FindOrCreateDomainVoter(ctx, tenant.ID, election.ID, emailHash, email, fullName)
	} else {
		voter, err = s.voters.FindByEmailHash(ctx, tenant.ID, election.ID, emailHash)
	}
	if err != nil {
		// Anti-enumeration: do not disclose whether email is absent
		return challengeID, nil
	}

	// Verify full name matches voter roll record when one was imported (anti-enumeration on mismatch)
	if election.EligibilityMode != domain.EligibilityDomainOnly && strings.TrimSpace(voter.FullName) != "" {
		if normalizeName(voter.FullName) != normalizeName(fullName) {
			return challengeID, nil
		}
	}

	if voter.TokenIssued {
		return "", errors.New("You have already voted in this election. Each eligible voter may only vote once.")
	}

	code, err := crypto.GenerateOTP()
	if err != nil {
		return "", err
	}
	scope := "voterotp:" + tenant.ID.String() + ":" + election.ID.String() + ":" + voter.ID.String()
	rec := voterOTPRecord{
		TenantID:   tenant.ID,
		ElectionID: election.ID,
		VoterID:    voter.ID,
		CodeHash:   crypto.HashOTP(s.otpPepper, scope, code),
		Email:      email,
		Phone:      phone,
	}
	otpTTL := s.effectiveOTPTTL()
	expiresLabel := fmt.Sprintf("%d minutes", int(otpTTL.Minutes()))
	raw, _ := json.Marshal(rec)
	if err := s.cache.Set(ctx, "otp:voter:"+challengeID, string(raw), otpTTL); err != nil {
		return "", err
	}

	if err := s.mailer.SendOTP(ctx, mailer.OTPMessage{
		To:        email,
		OrgName:   tenant.Name,
		Purpose:   election.Title + " Verification Code",
		Code:      code,
		ExpiresIn: expiresLabel,
	}); err != nil {
		// Preserve anti-enumeration response while surfacing sanitized delivery failure in logs.
		log.Printf("[otp] email delivery failed for election %s: %v", election.ID, err)
	}
	if phone != "" && s.sms != nil {
		if err := s.sms.SendOTPSMS(ctx, mailer.SMSMessage{
			To:        phone,
			OrgName:   tenant.Name,
			Purpose:   election.Title + " Verification Code",
			Code:      code,
			ExpiresIn: expiresLabel,
		}); err != nil {
			log.Printf("[otp] sms delivery failed for election %s: %v", election.ID, err)
		}
	}
	return challengeID, nil
}

func normalizeName(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// VerifyVoterOTP verifies the 6-digit code in constant time and enforces max 5 attempts.
func (s *VotingService) VerifyVoterOTP(ctx context.Context, tenantID, electionID uuid.UUID, challengeID, inputCode string) (uuid.UUID, error) {
	if challengeID == "" {
		return uuid.Nil, errors.New("verification session expired")
	}
	cacheKey := "otp:voter:" + challengeID
	raw, err := s.cache.Get(ctx, cacheKey)
	if err != nil {
		return uuid.Nil, errors.New("invalid or expired verification code")
	}
	var rec voterOTPRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return uuid.Nil, errors.New("invalid verification record")
	}
	if rec.TenantID != tenantID || rec.ElectionID != electionID {
		return uuid.Nil, errors.New("verification session does not match this election")
	}

	scope := "voterotp:" + tenantID.String() + ":" + electionID.String() + ":" + rec.VoterID.String()
	if !crypto.VerifyOTP(s.otpPepper, scope, inputCode, rec.CodeHash) {
		rec.Attempts++
		if rec.Attempts >= voterMaxOTPAttempt {
			_ = s.cache.Del(ctx, cacheKey)
			return uuid.Nil, errors.New("too many invalid attempts; request a new verification code")
		}
		updated, _ := json.Marshal(rec)
		_ = s.cache.Set(ctx, cacheKey, string(updated), s.effectiveOTPTTL())
		return uuid.Nil, errors.New("invalid verification code")
	}

	_ = s.cache.Del(ctx, cacheKey)
	if rec.Email != "" || rec.Phone != "" {
		chanKey := "voter:chan:" + tenantID.String() + ":" + electionID.String() + ":" + rec.VoterID.String()
		chanRaw, _ := json.Marshal(voterChannelRecord{Email: rec.Email, Phone: rec.Phone})
		_ = s.cache.Set(ctx, chanKey, string(chanRaw), s.effectiveSessionTTL())
	}
	return rec.VoterID, nil
}

// SendParticipationConfirmation dispatches a privacy-safe confirmation (zero ballot choices)
// over the verification channel used by the voter. Strictly idempotent per voter+election.
func (s *VotingService) SendParticipationConfirmation(
	ctx context.Context,
	tenant domain.Tenant,
	election domain.Election,
	voterID uuid.UUID,
	receiptHash string,
) error {
	confirmedKey := "voter:confirmed:" + tenant.ID.String() + ":" + election.ID.String() + ":" + voterID.String()
	if _, err := s.cache.Get(ctx, confirmedKey); err == nil {
		return nil
	}
	// Mark as confirmed first (best-effort single dispatch against double clicks/retries).
	_ = s.cache.Set(ctx, confirmedKey, "1", 24*time.Hour)

	chanKey := "voter:chan:" + tenant.ID.String() + ":" + election.ID.String() + ":" + voterID.String()
	var ch voterChannelRecord
	if raw, err := s.cache.Get(ctx, chanKey); err == nil {
		_ = json.Unmarshal([]byte(raw), &ch)
	}
	if ch.Email == "" {
		if voter, err := s.voters.FindByID(ctx, tenant.ID, election.ID, voterID); err == nil && voter.EmailPlain != "" {
			ch.Email = voter.EmailPlain
		}
	}

	refCode := mailer.FormatConfirmationCode(receiptHash)
	castAt := time.Now().UTC().Format("2006-01-02 15:04 UTC")
	var firstErr error

	if ch.Phone != "" {
		if smsConf, ok := s.sms.(mailer.ConfirmationSMSSender); ok {
			if err := smsConf.SendVoteConfirmationSMS(ctx, mailer.SMSConfirmationMessage{
				To:            ch.Phone,
				OrgName:       tenant.Name,
				ElectionTitle: election.Title,
				ReferenceCode: refCode,
			}); err != nil {
				log.Printf("[confirm] sms confirmation failed for election %s: %v", election.ID, err)
				firstErr = err
			}
		}
	}
	if ch.Email != "" {
		if emailConf, ok := s.mailer.(mailer.ConfirmationEmailSender); ok {
			if err := emailConf.SendVoteConfirmation(ctx, mailer.VoteConfirmationMessage{
				To:            ch.Email,
				OrgName:       tenant.Name,
				ElectionTitle: election.Title,
				ReferenceCode: refCode,
				CastAtUTC:     castAt,
			}); err != nil {
				log.Printf("[confirm] email confirmation failed for election %s: %v", election.ID, err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}

	_ = s.cache.Del(ctx, chanKey)
	return firstErr
}

// BuildPersonalizedBallot filters positions by voter-roll tags, attaches per-position RSA public moduli,
// and shuffles candidate order when enabled.
func (s *VotingService) BuildPersonalizedBallot(ctx context.Context, tenantID, electionID, voterID uuid.UUID) (PersonalizedBallot, error) {
	el, err := s.elections.GetElectionByID(ctx, tenantID, electionID)
	if err != nil {
		return PersonalizedBallot{}, err
	}
	if el.Status != domain.StatusOpen {
		return PersonalizedBallot{}, errors.New("election is not open")
	}
	voter, err := s.voters.FindByID(ctx, tenantID, electionID, voterID)
	if err != nil {
		return PersonalizedBallot{}, err
	}

	cachedKeys, err := s.getOrLoadElectionPublicKeys(ctx, tenantID, electionID, true)
	if err != nil {
		return PersonalizedBallot{}, err
	}
	positions, err := s.config.ListPositions(ctx, tenantID, electionID)
	if err != nil {
		return PersonalizedBallot{}, err
	}
	candidates, err := s.config.ListCandidates(ctx, tenantID, electionID)
	if err != nil {
		return PersonalizedBallot{}, err
	}

	candsByPos := make(map[uuid.UUID][]domain.Candidate, len(positions))
	for _, c := range candidates {
		candsByPos[c.PositionID] = append(candsByPos[c.PositionID], c)
	}

	eligible := make([]EligiblePosition, 0, len(positions))
	for _, p := range positions {
		if !domain.VoterEligibleForPosition(voter.Tags, p.RequiredTags) {
			continue
		}
		list := append([]domain.Candidate(nil), candsByPos[p.ID]...)
		if p.RandomizeOrder && len(list) > 1 {
			shuffleCandidates(list)
		}
		modulus := ""
		if ck, ok := cachedKeys.byPosition[p.ID]; ok {
			modulus = ck.modulusB64
		}
		eligible = append(eligible, EligiblePosition{
			Position:      p,
			Candidates:    list,
			RSAModulusB64: modulus,
		})
	}

	return PersonalizedBallot{
		Election:       el,
		Voter:          voter,
		ElectionPubB64: cachedKeys.electionPubB64,
		Positions:      eligible,
	}, nil
}

func shuffleCandidates(items []domain.Candidate) {
	for i := len(items) - 1; i > 0; i-- {
		jBig, err := crand.Int(crand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			continue
		}
		j := int(jBig.Int64())
		items[i], items[j] = items[j], items[i]
	}
}
