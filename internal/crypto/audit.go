package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// AuditGenesisHash is the previous hash for the first audit log entry of a tenant.
const AuditGenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// AuditEntryInput holds the canonical fields hashed into an audit log entry.
type AuditEntryInput struct {
	TenantID   string
	ElectionID string
	ActorID    string
	ActorRole  string
	Action     string
	Details    string
	PrevHash   string
	CreatedAt  string
}

// ComputeAuditHash computes a deterministic SHA-256 link hash for an audit log entry.
func ComputeAuditHash(in AuditEntryInput) string {
	prev := strings.TrimSpace(in.PrevHash)
	if prev == "" {
		prev = AuditGenesisHash
	}
	payload := fmt.Sprintf(
		"%s|%s|%s|%s|%s|%s|%s|%s",
		in.TenantID,
		in.ElectionID,
		in.ActorID,
		in.ActorRole,
		in.Action,
		in.Details,
		prev,
		in.CreatedAt,
	)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// VerifyAuditChain verifies a contiguous, ordered slice of audit records from oldest to newest.
func VerifyAuditChain(entries []AuditEntryInput, entryHashes []string) (bool, int) {
	if len(entries) != len(entryHashes) {
		return false, 0
	}
	expectedPrev := AuditGenesisHash
	for i, e := range entries {
		if e.PrevHash != expectedPrev {
			return false, i
		}
		computed := ComputeAuditHash(e)
		if computed != entryHashes[i] {
			return false, i
		}
		expectedPrev = computed
	}
	return true, -1
}
