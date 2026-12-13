package crypto

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/cloudflare/circl/blindsign/blindrsa"
)

func TestPasswordArgon2id(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error for short password")
	}
	hash, err := HashPassword("CorrectHorseBatteryStaple!")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	ok, err := VerifyPassword("CorrectHorseBatteryStaple!", hash)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword failed: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("WrongPassword123", hash)
	if err != nil || ok {
		t.Fatalf("VerifyPassword accepted wrong password")
	}
}

func TestOTPGenerationAndVerification(t *testing.T) {
	pepper := []byte("test-pepper-secret-123456")
	code, err := GenerateOTP()
	if err != nil {
		t.Fatalf("GenerateOTP failed: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("expected 6-digit OTP, got %q", code)
	}
	digest := HashOTP(pepper, "org1:elec1:voter@school.ac.ke", code)
	if !VerifyOTP(pepper, "org1:elec1:VOTER@SCHOOL.AC.KE", code, digest) {
		t.Fatal("expected OTP verification to succeed case-insensitively on scope")
	}
	if VerifyOTP(pepper, "org1:elec2:voter@school.ac.ke", code, digest) {
		t.Fatal("expected OTP verification to fail on different election scope")
	}
	if VerifyOTP(pepper, "org1:elec1:voter@school.ac.ke", "000000", digest) && code != "000000" {
		t.Fatal("expected wrong OTP code to fail")
	}
}

func TestEnvelopeEncryption(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	aad := []byte("tenant:election")
	secret := []byte("private-election-key-bytes")

	blob, err := EncryptEnvelope(key, secret, aad)
	if err != nil {
		t.Fatalf("EncryptEnvelope failed: %v", err)
	}
	plain, err := DecryptEnvelope(key, blob, aad)
	if err != nil {
		t.Fatalf("DecryptEnvelope failed: %v", err)
	}
	if !bytes.Equal(plain, secret) {
		t.Fatalf("decrypted mismatch: got %q", plain)
	}
	if _, err := DecryptEnvelope(key, blob, []byte("wrong-aad")); err == nil {
		t.Fatal("expected AAD mismatch to fail")
	}
}

func TestBallotSealAndUnseal(t *testing.T) {
	pubB64, privRaw, err := GenerateElectionKeypair()
	if err != nil {
		t.Fatalf("GenerateElectionKeypair failed: %v", err)
	}
	payload := []byte(`{"position_id":"p1","candidate_id":"c1","abstain":false}`)
	sealed, err := SealBallot(pubB64, "elec-1", "pos-1", payload)
	if err != nil {
		t.Fatalf("SealBallot failed: %v", err)
	}
	plain, err := UnsealBallot(privRaw, "elec-1", "pos-1", sealed)
	if err != nil {
		t.Fatalf("UnsealBallot failed: %v", err)
	}
	if !bytes.Equal(plain, payload) {
		t.Fatalf("ballot payload mismatch")
	}
	if _, err := UnsealBallot(privRaw, "elec-1", "pos-2", sealed); err == nil {
		t.Fatal("expected position AAD mismatch to fail")
	}
}

func TestBlindSignatureFlow(t *testing.T) {
	priv, err := GenerateBlindRSAKeypair()
	if err != nil {
		t.Fatalf("GenerateBlindRSAKeypair failed: %v", err)
	}
	client, err := blindrsa.NewClient(BlindVariant, &priv.PublicKey)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	token := []byte("anonymous-random-token-32-bytes!!")
	prepared, err := client.Prepare(rand.Reader, token)
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	blindedMsg, state, err := client.Blind(rand.Reader, prepared)
	if err != nil {
		t.Fatalf("Blind failed: %v", err)
	}
	blindSig, err := BlindSignToken(priv, blindedMsg)
	if err != nil {
		t.Fatalf("BlindSignToken failed: %v", err)
	}
	sig, err := client.Finalize(state, blindSig)
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	if err := VerifyBlindToken(&priv.PublicKey, token, sig); err != nil {
		t.Fatalf("VerifyBlindToken failed: %v", err)
	}
	if err := VerifyBlindToken(&priv.PublicKey, []byte("tampered-token"), sig); err == nil {
		t.Fatal("expected tampered token verification to fail")
	}
}

func TestShamirSecretSharing(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	shares, err := SplitSecret(secret, 3, 5)
	if err != nil {
		t.Fatalf("SplitSecret failed: %v", err)
	}
	if len(shares) != 5 {
		t.Fatalf("expected 5 shares, got %d", len(shares))
	}

	recovered, err := CombineShares([]Share{shares[0], shares[2], shares[4]})
	if err != nil {
		t.Fatalf("CombineShares failed: %v", err)
	}
	if !bytes.Equal(recovered, secret) {
		t.Fatal("recovered secret does not match original")
	}

	insufficient, err := CombineShares([]Share{shares[0], shares[1]})
	if err != nil {
		t.Fatalf("CombineShares(2) errored: %v", err)
	}
	if bytes.Equal(insufficient, secret) {
		t.Fatal("2 shares should not reconstruct a 3-threshold secret")
	}
}

func TestAuditHashChain(t *testing.T) {
	e1 := AuditEntryInput{
		TenantID:  "t1",
		ActorRole: "owner",
		Action:    "ELECTION_CREATED",
		Details:   `{"title":"Guild 2026"}`,
		PrevHash:  AuditGenesisHash,
		CreatedAt: "2026-12-08T09:00:00Z",
	}
	h1 := ComputeAuditHash(e1)

	e2 := AuditEntryInput{
		TenantID:  "t1",
		ActorRole: "returning_officer",
		Action:    "ELECTION_LOCKED",
		Details:   `{"roll_hash":"abc"}`,
		PrevHash:  h1,
		CreatedAt: "2026-12-08T09:05:00Z",
	}
	h2 := ComputeAuditHash(e2)

	ok, idx := VerifyAuditChain([]AuditEntryInput{e1, e2}, []string{h1, h2})
	if !ok || idx != -1 {
		t.Fatalf("expected valid chain, got ok=%v idx=%d", ok, idx)
	}

	e2Tampered := e2
	e2Tampered.Action = "ELECTION_TAMPERED"
	ok, idx = VerifyAuditChain([]AuditEntryInput{e1, e2Tampered}, []string{h1, h2})
	if ok || idx != 1 {
		t.Fatalf("expected tamper detection at index 1, got ok=%v idx=%d", ok, idx)
	}
}
