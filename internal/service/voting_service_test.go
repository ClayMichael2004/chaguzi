package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ClayMichael2004/chaguzi/internal/cache"
	"github.com/ClayMichael2004/chaguzi/internal/crypto"
	"github.com/ClayMichael2004/chaguzi/internal/domain"
	"github.com/ClayMichael2004/chaguzi/internal/mailer"
	"github.com/ClayMichael2004/chaguzi/internal/store"
	"github.com/cloudflare/circl/blindsign/blindrsa"
	"github.com/google/uuid"
)

type memVoterTestRepo struct {
	mu     sync.Mutex
	voters map[uuid.UUID]domain.Voter
}

func (m *memVoterTestRepo) FindByEmailHash(_ context.Context, tenantID, electionID uuid.UUID, emailHash string) (domain.Voter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range m.voters {
		if v.TenantID == tenantID && v.ElectionID == electionID && v.EmailHash == emailHash {
			return v, nil
		}
	}
	return domain.Voter{}, store.ErrNotFound
}

func (m *memVoterTestRepo) FindByID(_ context.Context, tenantID, electionID, voterID uuid.UUID) (domain.Voter, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.voters[voterID]
	if !ok || v.TenantID != tenantID || v.ElectionID != electionID {
		return domain.Voter{}, store.ErrNotFound
	}
	return v, nil
}

func (m *memVoterTestRepo) FindOrCreateDomainVoter(_ context.Context, tenantID, electionID uuid.UUID, emailHash, emailPlain, fullName string) (domain.Voter, error) {
	return domain.Voter{}, errors.New("not used in roll-only test")
}

type memTokenVaultTestRepo struct {
	mu        sync.Mutex
	elPub     string
	elPrivEnc []byte
	posKeys   map[uuid.UUID]domain.PositionKey
	voters    *memVoterTestRepo
	issuances map[string]map[uuid.UUID][]byte
	issHashes map[string]string
}

func (m *memTokenVaultTestRepo) GetElectionKeys(_ context.Context, _, _ uuid.UUID) (string, []byte, error) {
	return m.elPub, m.elPrivEnc, nil
}

func (m *memTokenVaultTestRepo) ListPositionKeys(_ context.Context, _, _ uuid.UUID) ([]domain.PositionKey, error) {
	var out []domain.PositionKey
	for _, k := range m.posKeys {
		out = append(out, k)
	}
	return out, nil
}

func (m *memTokenVaultTestRepo) GetPositionKey(_ context.Context, _, _, pid uuid.UUID) (domain.PositionKey, error) {
	k, ok := m.posKeys[pid]
	if !ok {
		return k, store.ErrNotFound
	}
	return k, nil
}

func (m *memTokenVaultTestRepo) IssueTokensIdempotent(
	_ context.Context,
	_, _ uuid.UUID,
	voterID uuid.UUID,
	reqs []store.BlindIssueRequest,
	signFn func(positionID uuid.UUID, blindedMsg []byte) ([]byte, error),
) ([]store.BlindIssueResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.voters.mu.Lock()
	defer m.voters.mu.Unlock()

	v := m.voters.voters[voterID]
	var out []store.BlindIssueResult
	if v.TokenIssued {
		for _, r := range reqs {
			k := voterID.String() + ":" + r.PositionID.String()
			if m.issHashes[k] != r.BlindedMsgHash {
				return nil, errors.New("ballot tokens have already been issued for this voter")
			}
			out = append(out, store.BlindIssueResult{PositionID: r.PositionID, BlindSignature: m.issuances[k][r.PositionID]})
		}
		return out, nil
	}

	v.TokenIssued = true
	m.voters.voters[voterID] = v
	for _, r := range reqs {
		sig, err := signFn(r.PositionID, r.BlindedMsg)
		if err != nil {
			return nil, err
		}
		k := voterID.String() + ":" + r.PositionID.String()
		if m.issuances == nil {
			m.issuances = make(map[string]map[uuid.UUID][]byte)
			m.issHashes = make(map[string]string)
		}
		m.issuances[k] = map[uuid.UUID][]byte{r.PositionID: sig}
		m.issHashes[k] = r.BlindedMsgHash
		out = append(out, store.BlindIssueResult{PositionID: r.PositionID, BlindSignature: sig})
	}
	return out, nil
}

type memBallotBox struct {
	mu      sync.Mutex
	seenTok map[string]bool
	items   []store.BallotCastItem
}

func (b *memBallotBox) InsertBallots(_ context.Context, _, _ uuid.UUID, items []store.BallotCastItem) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seenTok == nil {
		b.seenTok = make(map[string]bool)
	}
	for _, it := range items {
		k := it.PositionID.String() + ":" + it.TokenHash
		if b.seenTok[k] {
			return errors.New("duplicate ballot token detected")
		}
		b.seenTok[k] = true
		b.items = append(b.items, it)
	}
	return nil
}

func TestVoterOTPAndAnonymousCastSecurity(t *testing.T) {
	ctx := context.Background()
	pepper := []byte("voter-test-pepper-0123456789")
	kekSum := sha256.Sum256([]byte("test-kek-32-bytes"))

	tenant := domain.Tenant{ID: uuid.New(), Slug: "kabarak", Name: "Kabarak University"}
	elID := uuid.New()
	posOpenID := uuid.New()
	posPwdID := uuid.New()
	voterID := uuid.New()
	lockoutVoterID := uuid.New()

	elRepo := &memElectionLifecycleRepo{
		el: domain.Election{ID: elID, TenantID: tenant.ID, Slug: "guild-2026", Title: "Guild 2026", Status: domain.StatusOpen, EligibilityMode: domain.EligibilityRollOnly},
	}
	cfg := memBallotConfig{
		positions: []domain.Position{
			{ID: posOpenID, TenantID: tenant.ID, ElectionID: elID, Title: "President", AllowAbstain: true},
			{ID: posPwdID, TenantID: tenant.ID, ElectionID: elID, Title: "PWD Rep", RequiredTags: []string{"group:pwd"}, AllowAbstain: true},
		},
		candidates: []domain.Candidate{
			{ID: uuid.New(), TenantID: tenant.ID, ElectionID: elID, PositionID: posOpenID, FullName: "Alice"},
			{ID: uuid.New(), TenantID: tenant.ID, ElectionID: elID, PositionID: posPwdID, FullName: "Joy"},
		},
	}

	voters := &memVoterTestRepo{
		voters: map[uuid.UUID]domain.Voter{
			voterID: {
				ID: voterID, TenantID: tenant.ID, ElectionID: elID,
				FullName:  "Alice Wanjiku",
				EmailHash: crypto.HashIdentifier(pepper, "alice@kabarak.ac.ke"),
				Tags:      []string{"faculty:computing"},
			},
			lockoutVoterID: {
				ID: lockoutVoterID, TenantID: tenant.ID, ElectionID: elID,
				FullName:  "", // blank roll name accepts any valid full name
				EmailHash: crypto.HashIdentifier(pepper, "bob@kabarak.ac.ke"),
			},
		},
	}

	elPub, elPrivRaw, _ := crypto.GenerateElectionKeypair()
	elPrivEnc, _ := crypto.EncryptEnvelope(kekSum[:], elPrivRaw, []byte(tenant.ID.String()+":"+elID.String()))

	rsaPrivOpen, _ := crypto.GenerateBlindRSAKeypair()
	rsaPrivPwd, _ := crypto.GenerateBlindRSAKeypair()
	makePosKey := func(pid uuid.UUID, priv *rsa.PrivateKey) domain.PositionKey {
		pubD, _ := crypto.MarshalRSAPublicKeyDER(&priv.PublicKey)
		privD, _ := crypto.MarshalRSAPrivateKeyDER(priv)
		enc, _ := crypto.EncryptEnvelope(kekSum[:], privD, []byte(tenant.ID.String()+":"+elID.String()+":"+pid.String()))
		return domain.PositionKey{TenantID: tenant.ID, ElectionID: elID, PositionID: pid, RSAPublicDER: pubD, RSAPrivateEnc: enc}
	}

	vault := &memTokenVaultTestRepo{
		elPub:     elPub,
		elPrivEnc: elPrivEnc,
		voters:    voters,
		posKeys: map[uuid.UUID]domain.PositionKey{
			posOpenID: makePosKey(posOpenID, rsaPrivOpen),
			posPwdID:  makePosKey(posPwdID, rsaPrivPwd),
		},
	}
	ballotBox := &memBallotBox{}
	mail := mailer.NewConsoleSender()
	sms := mailer.NewConsoleSMSSender()
	svc := NewVotingService(elRepo, cfg, voters, vault, ballotBox, cache.NewMemoryStore(), mail, kekSum[:], pepper)
	svc.SetSMSSender(sms)

	// 0. Empty name rejected; invalid phone rejected
	if _, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "", "alice@kabarak.ac.ke", "", "10.0.0.1"); err == nil {
		t.Fatal("expected empty full name to be rejected")
	}
	if _, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "Alice Wanjiku", "alice@kabarak.ac.ke", "bad-phone", "10.0.0.1"); err == nil {
		t.Fatal("expected invalid phone number to be rejected")
	}

	// 1. Anti-enumeration: non-existent voter still returns challenge ID without sending mail/sms
	chUnknown, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "Outsider Person", "outsider@gmail.com", "0712345678", "10.0.0.1")
	if err != nil || chUnknown == "" {
		t.Fatalf("expected opaque challenge for anti-enumeration, got err=%v", err)
	}
	if _, ok := mail.Last(); ok {
		t.Fatal("should not send OTP email to unlisted voter")
	}
	if _, ok := sms.Last(); ok {
		t.Fatal("should not send OTP SMS to unlisted voter")
	}

	// 1b. Anti-enumeration: wrong full name for a registered voter sends neither email nor SMS
	chBadName, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "Wrong Name", "alice@kabarak.ac.ke", "0712345678", "10.0.0.1")
	if err != nil || chBadName == "" {
		t.Fatalf("expected opaque challenge on name mismatch, got err=%v", err)
	}
	if _, ok := mail.Last(); ok {
		t.Fatal("should not send OTP email when full name does not match roll")
	}
	if _, ok := sms.Last(); ok {
		t.Fatal("should not send OTP SMS when full name does not match roll")
	}

	// 2. OTP lockout after 5 invalid attempts MUST invalidate even the real code on attempt 6
	chLockout, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "Bob Otieno", "bob@kabarak.ac.ke", "", "10.0.0.3")
	if err != nil {
		t.Fatalf("RequestVoterOTP bob failed: %v", err)
	}
	bobMsg, _ := mail.Last()
	badCode := "000000"
	if bobMsg.Code == badCode {
		badCode = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, err := svc.VerifyVoterOTP(ctx, tenant.ID, elID, chLockout, badCode); err == nil {
			t.Fatalf("attempt %d should have failed", i+1)
		}
	}
	if _, err := svc.VerifyVoterOTP(ctx, tenant.ID, elID, chLockout, bobMsg.Code); err == nil {
		t.Fatal("expected locked-out OTP challenge to reject valid code after 5 failed attempts")
	}

	// 3. Registered voter with case/whitespace-normalized full name receives both Email and SMS OTP
	chValid, err := svc.RequestVoterOTP(ctx, tenant, elRepo.el, "  alice   WANJIKU ", "alice@kabarak.ac.ke", "0712345678", "10.0.0.2")
	if err != nil {
		t.Fatalf("RequestVoterOTP failed: %v", err)
	}
	msg, ok := mail.Last()
	if !ok {
		t.Fatal("expected OTP email to be sent")
	}
	smsMsg, ok := sms.Last()
	if !ok || smsMsg.Code != msg.Code || smsMsg.To != "+254712345678" {
		t.Fatalf("expected matching SMS OTP to +254712345678, got ok=%v sms=%+v", ok, smsMsg)
	}
	verifiedVoterID, err := svc.VerifyVoterOTP(ctx, tenant.ID, elID, chValid, msg.Code)
	if err != nil || verifiedVoterID != voterID {
		t.Fatalf("VerifyVoterOTP failed: %v", err)
	}

	// 4. Eligibility filtering: non-PWD voter sees only President, not PWD Rep
	ballot, err := svc.BuildPersonalizedBallot(ctx, tenant.ID, elID, verifiedVoterID)
	if err != nil {
		t.Fatalf("BuildPersonalizedBallot failed: %v", err)
	}
	if len(ballot.Positions) != 1 || ballot.Positions[0].Position.ID != posOpenID {
		t.Fatalf("expected only President position for non-PWD voter, got %d positions", len(ballot.Positions))
	}

	// 5. Requesting blind token for ineligible PWD position fails
	dummyBlinded := make([]byte, 256)
	if _, err := svc.IssueBlindTokens(ctx, tenant.ID, elID, verifiedVoterID, []BlindTokenInput{
		{PositionID: posPwdID, BlindedMsgB64: base64.RawURLEncoding.EncodeToString(dummyBlinded)},
	}); err == nil {
		t.Fatal("expected ineligible position token request to be rejected")
	}

	// 6. Full blind-token issuance, idempotent retry, cast, and double-cast prevention
	client, _ := blindrsa.NewClient(crypto.BlindVariant, &rsaPrivOpen.PublicKey)
	tok := make([]byte, 32)
	_, _ = rand.Read(tok)
	prep, _ := client.Prepare(rand.Reader, tok)
	blindedMsg, state, _ := client.Blind(rand.Reader, prep)
	blindedB64 := base64.RawURLEncoding.EncodeToString(blindedMsg)

	issued1, err := svc.IssueBlindTokens(ctx, tenant.ID, elID, verifiedVoterID, []BlindTokenInput{
		{PositionID: posOpenID, BlindedMsgB64: blindedB64},
	})
	if err != nil || len(issued1) != 1 {
		t.Fatalf("IssueBlindTokens failed: %v", err)
	}

	issuedRetry, err := svc.IssueBlindTokens(ctx, tenant.ID, elID, verifiedVoterID, []BlindTokenInput{
		{PositionID: posOpenID, BlindedMsgB64: blindedB64},
	})
	if err != nil || issuedRetry[0].BlindSigB64 != issued1[0].BlindSigB64 {
		t.Fatalf("expected idempotent retry to return same blind signature, err=%v", err)
	}

	otherBlinded := make([]byte, 256)
	_, _ = rand.Read(otherBlinded)
	if _, err := svc.IssueBlindTokens(ctx, tenant.ID, elID, verifiedVoterID, []BlindTokenInput{
		{PositionID: posOpenID, BlindedMsgB64: base64.RawURLEncoding.EncodeToString(otherBlinded)},
	}); err == nil {
		t.Fatal("expected second distinct token request from same voter to fail")
	}

	blindSigBytes, _ := base64.RawURLEncoding.DecodeString(issued1[0].BlindSigB64)
	finalSig, err := client.Finalize(state, blindSigBytes)
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	sealed, _ := crypto.SealBallot(elPub, elID.String(), posOpenID.String(), []byte(`{"position_id":"p","candidate_id":"c","abstain":false}`))

	// Cross-position replay: valid token signed for posOpenID submitted under posPwdID MUST fail
	if _, err := svc.CastAnonymousBallot(ctx, tenant.ID, elID, []AnonymousCastItem{{
		PositionID:      posPwdID,
		TokenB64:        base64.RawURLEncoding.EncodeToString(tok),
		SignatureB64:    base64.RawURLEncoding.EncodeToString(finalSig),
		SealedBallotB64: base64.RawURLEncoding.EncodeToString(sealed),
	}}); err == nil {
		t.Fatal("expected cross-position blind signature replay on cast to fail")
	}

	castItems := []AnonymousCastItem{{
		PositionID:      posOpenID,
		TokenB64:        base64.RawURLEncoding.EncodeToString(tok),
		SignatureB64:    base64.RawURLEncoding.EncodeToString(finalSig),
		SealedBallotB64: base64.RawURLEncoding.EncodeToString(sealed),
	}}
	receipt, err := svc.CastAnonymousBallot(ctx, tenant.ID, elID, castItems)
	if err != nil || receipt == "" {
		t.Fatalf("CastAnonymousBallot failed: %v", err)
	}

	// Replaying the same unblinded token fails
	if _, err := svc.CastAnonymousBallot(ctx, tenant.ID, elID, castItems); err == nil {
		t.Fatal("expected replay of cast ballot token to fail")
	}

	// Casting after election closes fails
	elRepo.el.Status = domain.StatusClosed
	if _, err := svc.CastAnonymousBallot(ctx, tenant.ID, elID, castItems); err == nil {
		t.Fatal("expected cast after election CLOSED to fail")
	}

	// Re-open and verify explicit already-voted rejection on Step 1 (matching email + name)
	elRepo.el.Status = domain.StatusOpen
	prevMailCount := len(mail.Sent)
	prevSMSCount := len(sms.Sent)
	_, err = svc.RequestVoterOTP(ctx, tenant, elRepo.el, "Alice Wanjiku", "alice@kabarak.ac.ke", "0712345678", "10.0.0.9")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "already voted") {
		t.Fatalf("expected explicit already-voted error on Step 1, got %v", err)
	}
	if len(mail.Sent) != prevMailCount || len(sms.Sent) != prevSMSCount {
		t.Fatal("already-voted voter MUST NOT receive a second OTP email or SMS")
	}

	// Post-vote confirmation: Alice used email+phone -> receives BOTH SMS and email, idempotent on repeat
	if err := svc.SendParticipationConfirmation(ctx, tenant, elRepo.el, verifiedVoterID, receipt); err != nil {
		t.Fatalf("SendParticipationConfirmation failed: %v", err)
	}
	if len(mail.Confirmations) != 1 || len(sms.Confirmations) != 1 {
		t.Fatalf("expected 1 confirmation email and 1 confirmation SMS for Alice, got email=%d sms=%d", len(mail.Confirmations), len(sms.Confirmations))
	}
	if sms.Confirmations[0].To != "+254712345678" || mail.Confirmations[0].To != "alice@kabarak.ac.ke" {
		t.Fatalf("unexpected confirmation targets: email=%s sms=%s", mail.Confirmations[0].To, sms.Confirmations[0].To)
	}
	if err := svc.SendParticipationConfirmation(ctx, tenant, elRepo.el, verifiedVoterID, receipt); err != nil {
		t.Fatalf("second SendParticipationConfirmation failed: %v", err)
	}
	if len(mail.Confirmations) != 1 || len(sms.Confirmations) != 1 {
		t.Fatalf("expected idempotent zero-duplicate confirmation sends, got email=%d sms=%d", len(mail.Confirmations), len(sms.Confirmations))
	}
}
