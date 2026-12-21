package domain

import (
	"time"

	"github.com/google/uuid"
)

// ElectionStatus represents the strict forward-only lifecycle of an election.
type ElectionStatus string

const (
	StatusDraft     ElectionStatus = "DRAFT"
	StatusLocked    ElectionStatus = "LOCKED"
	StatusOpen      ElectionStatus = "OPEN"
	StatusClosed    ElectionStatus = "CLOSED"
	StatusCertified ElectionStatus = "CERTIFIED"
	StatusArchived  ElectionStatus = "ARCHIVED"
)

// EligibilityMode defines how voter identities are validated for an election.
type EligibilityMode string

const (
	EligibilityRollOnly   EligibilityMode = "ROLL_ONLY"
	EligibilityDomainOnly EligibilityMode = "DOMAIN_ONLY"
	EligibilityHybrid     EligibilityMode = "HYBRID"
)

// OrgRole defines institutional team permissions.
type OrgRole string

const (
	RoleOwner            OrgRole = "owner"
	RoleReturningOfficer OrgRole = "returning_officer"
	RoleObserver         OrgRole = "observer"
)

func (r OrgRole) CanManageOrg() bool {
	return r == RoleOwner
}

func (r OrgRole) CanManageElections() bool {
	return r == RoleOwner || r == RoleReturningOfficer
}

type Tenant struct {
	ID                 uuid.UUID
	Slug               string
	Name               string
	AllowedEmailDomain string
	LogoKey            string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

type OrgUser struct {
	ID           uuid.UUID
	TenantID     uuid.UUID
	FullName     string
	Email        string
	PasswordHash string
	Role         OrgRole
	AvatarKey    string
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type OrgInvitation struct {
	ID         uuid.UUID
	TenantID   uuid.UUID
	Email      string
	Role       OrgRole
	TokenHash  string
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	CreatedAt  time.Time
}

type AdminSession struct {
	ID        uuid.UUID
	TenantID  uuid.UUID
	UserID    uuid.UUID
	TokenHash string
	ExpiresAt time.Time
	CreatedAt time.Time
}

type Election struct {
	ID               uuid.UUID
	TenantID         uuid.UUID
	Slug             string
	Title            string
	Description      string
	Status           ElectionStatus
	EligibilityMode  EligibilityMode
	IsSandbox        bool
	VoterRollHash    string
	PIIRetentionDays int
	PIIPurgedAt      *time.Time
	StartsAt         *time.Time
	EndsAt           *time.Time
	LockedAt         *time.Time
	OpenedAt         *time.Time
	ClosedAt         *time.Time
	CertifiedAt      *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type Category struct {
	ID           uuid.UUID
	TenantID     uuid.UUID
	ElectionID   uuid.UUID
	Name         string
	Description  string
	DisplayOrder int
	CreatedAt    time.Time
}

type Position struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	ElectionID     uuid.UUID
	CategoryID     uuid.UUID
	CategoryName   string
	Title          string
	Description    string
	MaxSelections  int
	AllowAbstain   bool
	RandomizeOrder bool
	RequiredTags   []string
	DisplayOrder   int
	CreatedAt      time.Time
}

type Candidate struct {
	ID           uuid.UUID
	TenantID     uuid.UUID
	ElectionID   uuid.UUID
	PositionID   uuid.UUID
	PositionName string
	FullName     string
	Department   string
	Motto        string
	PhotoKey     string
	DisplayOrder int
	CreatedAt    time.Time
}

type Voter struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	ElectionID  uuid.UUID
	EmailHash   string
	EmailPlain  string
	FullName    string
	Tags        []string
	TokenIssued bool
	CreatedAt   time.Time
}

// TagTurnout holds aggregated zero-PII turnout counts per eligibility/demographic tag.
type TagTurnout struct {
	Tag      string
	Eligible int
	Voted    int
}

type PositionKey struct {
	TenantID      uuid.UUID
	ElectionID    uuid.UUID
	PositionID    uuid.UUID
	RSAPublicDER  []byte
	RSAPrivateEnc []byte
	DestroyedAt   *time.Time
}

type SealedBallot struct {
	ID            uuid.UUID
	TenantID      uuid.UUID
	ElectionID    uuid.UUID
	PositionID    uuid.UUID
	TokenHash     string
	SealedPayload []byte
}

type TallyRow struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	ElectionID  uuid.UUID
	PositionID  uuid.UUID
	CandidateID *uuid.UUID
	VoteCount   int
}

type CertifiedManifest struct {
	TenantID       uuid.UUID
	ElectionID     uuid.UUID
	EligibleCount  int
	TurnoutCount   int
	BallotsCounted int
	ManifestHash   string
	PDFObjectKey   string
	CertifiedBy    uuid.UUID
	CertifiedAt    time.Time
}

type AuditLog struct {
	ID         int64
	TenantID   uuid.UUID
	ElectionID *uuid.UUID
	ActorID    *uuid.UUID
	ActorRole  string
	Action     string
	Details    string
	PrevHash   string
	EntryHash  string
	CreatedAt  time.Time
}
