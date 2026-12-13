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

	malformed := []string{
		"",
		"$bcrypt$2b$10$abc$def",
		"$argon2id$v=99$m=65536,t=3,p=2$YWJj$ZGVm",
		"$argon2id$v=19$badparams$YWJj$ZGVm",
		"$argon2id$v=19$m=65536,t=3,p=2$***$ZGVm",
	}
	for _, m := range malformed {
		if ok, err := VerifyPassword("CorrectHorseBatteryStaple!", m); err == nil || ok {
			t.Fatalf("expected error for malformed hash %q, got ok=%v err=%v", m, ok, err)
		}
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
	if VerifyOTP([]byte("different-pepper"), "org1:elec1:voter@school.ac.ke", code, digest) {
		t.Fatal("expected OTP verification to fail with wrong pepper")
	}
	if VerifyOTP(pepper, "org1:elec1:voter@school.ac.ke", "000000", digest) && code != "000000" {
		t.Fatal("expected wrong OTP code to fail")
	}
}

func TestEnvelopeEncryptionAndBitFlipRejection(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	aad := []byte("tenant:election")
	secret := []byte("private-election-key-bytes")

	if _, err := EncryptEnvelope([]byte("short-key"), secret, aad); err == nil {
		t.Fatal("expected 16/short key to be rejected")
	}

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

	// Single-bit ciphertext tamper MUST fail GCM authentication
	tampered := append([]byte(nil), blob...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := DecryptEnvelope(key, tampered, aad); err == nil {
		t.Fatal("expected single-bit tamper to fail envelope decryption")
	}
}

func TestBallotSealUnsealAndAdversarialTamper(t *testing.T) {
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
	if _, err := UnsealBallot(privRaw, "elec-2", "pos-1", sealed); err == nil {
		t.Fatal("expected election AAD mismatch to fail")
	}

	// Single-bit flip in sealed ciphertext MUST fail
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-3] ^= 0x80
	if _, err := UnsealBallot(privRaw, "elec-1", "pos-1", tampered); err == nil {
		t.Fatal("expected tampered ballot ciphertext to fail")
	}

	// Wrong private key MUST fail
	_, otherPriv, _ := GenerateElectionKeypair()
	if _, err := UnsealBallot(otherPriv, "elec-1", "pos-1", sealed); err == nil {
		t.Fatal("expected wrong election private key to fail")
	}
}

func TestBlindSignatureFlowAndCrossPositionReplayRejection(t *testing.T) {
	privA, err := GenerateBlindRSAKeypair()
	if err != nil {
		t.Fatalf("GenerateBlindRSAKeypair A failed: %v", err)
	}
	privB, err := GenerateBlindRSAKeypair()
	if err != nil {
		t.Fatalf("GenerateBlindRSAKeypair B failed: %v", err)
	}

	client, err := blindrsa.NewClient(BlindVariant, &privA.PublicKey)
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
	blindSig, err := BlindSignToken(privA, blindedMsg)
	if err != nil {
		t.Fatalf("BlindSignToken failed: %v", err)
	}
	sig, err := client.Finalize(state, blindSig)
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	if err := VerifyBlindToken(&privA.PublicKey, token, sig); err != nil {
		t.Fatalf("VerifyBlindToken failed: %v", err)
	}
	if err := VerifyBlindToken(&privA.PublicKey, []byte("tampered-token"), sig); err == nil {
		t.Fatal("expected tampered token verification to fail")
	}
	// Cross-position replay: signature signed by Position A key MUST fail against Position B key
	if err := VerifyBlindToken(&privB.PublicKey, token, sig); err == nil {
		t.Fatal("expected cross-position blind signature replay to fail")
	}
}

func TestShamirSecretSharingAndEdgeCases(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	if _, err := SplitSecret(secret, 1, 3); err == nil {
		t.Fatal("expected threshold < 2 to be rejected")
	}
	if _, err := SplitSecret(secret, 4, 3); err == nil {
		t.Fatal("expected threshold > totalShares to be rejected")
	}

	shares, err := SplitSecret(secret, 3, 5)
	if err != nil {
		t.Fatalf("SplitSecret failed: %v", err)
	}
	if len(shares) != 5 {
		t.Fatalf("expected 5 shares, got %d", len(shares))
	}

	recovered3, err := CombineShares([]Share{shares[0], shares[2], shares[4]})
	if err != nil || !bytes.Equal(recovered3, secret) {
		t.Fatal("3 shares failed to reconstruct secret")
	}
	recovered4, err := CombineShares([]Share{shares[1], shares[2], shares[3], shares[4]})
	if err != nil || !bytes.Equal(recovered4, secret) {
		t.Fatal("4 (>threshold) shares failed to reconstruct secret")
	}

	if _, err := CombineShares([]Share{shares[0], shares[0], shares[1]}); err == nil {
		t.Fatal("expected duplicate share index to be rejected")
	}
	if _, err := CombineShares([]Share{{Index: 0, Data: shares[0].Data}, shares[1]}); err == nil {
		t.Fatal("expected share index 0 to be rejected")
	}

	insufficient, err := CombineShares([]Share{shares[0], shares[1]})
	if err != nil {
		t.Fatalf("CombineShares(2) errored: %v", err)
	}
	if bytes.Equal(insufficient, secret) {
		t.Fatal("2 shares should not reconstruct a 3-threshold secret")
	}
}

func TestAuditHashChainTamperAtAnyPosition(t *testing.T) {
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

	e3 := AuditEntryInput{
		TenantID:  "t1",
		ActorRole: "returning_officer",
		Action:    "ELECTION_OPENED",
		Details:   `{}`,
		PrevHash:  h2,
		CreatedAt: "2026-12-08T09:10:00Z",
	}
	h3 := ComputeAuditHash(e3)

	ok, idx := VerifyAuditChain([]AuditEntryInput{e1, e2, e3}, []string{h1, h2, h3})
	if !ok || idx != -1 {
		t.Fatalf("expected valid 3-entry chain, got ok=%v idx=%d", ok, idx)
	}

	// Tamper genesis entry
	e1Bad := e1
	e1Bad.Details = `{"title":"Guild 2027"}`
	if ok, idx := VerifyAuditChain([]AuditEntryInput{e1Bad, e2, e3}, []string{h1, h2, h3}); ok || idx != 0 {
		t.Fatalf("expected tamper detection at index 0, got ok=%v idx=%d", ok, idx)
	}

	// Tamper middle entry
	e2Bad := e2
	e2Bad.Action = "ELECTION_TAMPERED"
	if ok, idx := VerifyAuditChain([]AuditEntryInput{e1, e2Bad, e3}, []string{h1, h2, h3}); ok || idx != 1 {
		t.Fatalf("expected tamper detection at index 1, got ok=%v idx=%d", ok, idx)
	}

	// Tamper tail link hash
	e3Bad := e3
	e3Bad.PrevHash = AuditGenesisHash
	if ok, idx := VerifyAuditChain([]AuditEntryInput{e1, e2, e3Bad}, []string{h1, h2, h3}); ok || idx != 2 {
		t.Fatalf("expected tamper detection at index 2, got ok=%v idx=%d", ok, idx)
	}
}
