package crypto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNodeJSInteropBlindSignAndBallotSeal(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node binary not installed; skipping JS<->Go crypto interop test")
	}

	rsaPriv, err := GenerateBlindRSAKeypair()
	if err != nil {
		t.Fatalf("GenerateBlindRSAKeypair failed: %v", err)
	}
	modulusB64 := RSAPublicModulusB64(&rsaPriv.PublicKey)

	elPubB64, elPrivRaw, err := GenerateElectionKeypair()
	if err != nil {
		t.Fatalf("GenerateElectionKeypair failed: %v", err)
	}

	jsPath, err := filepath.Abs(filepath.Join("..", "..", "web", "static", "js", "ballot-crypto.js"))
	if err != nil {
		t.Fatalf("resolve ballot-crypto.js path: %v", err)
	}

	electionID := "elec-interop-2026"
	positionID := "pos-president"
	candidateID := "cand-sarah"

	// Step 1: Run JS blindToken() + sealBallot() in Node.js
	script1 := `
const fs = require('fs');
const cryptoMod = require(process.argv[1]);
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
(async () => {
  const tokenBytes = cryptoMod.randomTokenBytes();
  const blind = await cryptoMod.blindToken(input.modulusB64, tokenBytes);
  const sealedB64 = await cryptoMod.sealBallot(
    input.elPubB64,
    input.electionID,
    input.positionID,
    { position_id: input.positionID, candidate_id: input.candidateID, abstain: false }
  );
  process.stdout.write(JSON.stringify({
    tokenB64: cryptoMod.bytesToB64url(tokenBytes),
    blindedMsgB64: blind.blindedMsgB64,
    invDec: blind.inv.toString(),
    kLen: blind.kLen,
    nDec: blind.n.toString(),
    sealedB64
  }));
})().catch(err => { console.error(err); process.exit(1); });
`
	in1, _ := json.Marshal(map[string]string{
		"modulusB64":  modulusB64,
		"elPubB64":    elPubB64,
		"electionID":  electionID,
		"positionID":  positionID,
		"candidateID": candidateID,
	})
	cmd1 := exec.Command("node", "-e", script1, jsPath)
	cmd1.Stdin = bytes.NewReader(in1)
	out1, err := cmd1.CombinedOutput()
	if err != nil {
		t.Fatalf("node step 1 failed: %v\noutput: %s", err, string(out1))
	}

	var step1 struct {
		TokenB64      string `json:"tokenB64"`
		BlindedMsgB64 string `json:"blindedMsgB64"`
		InvDec        string `json:"invDec"`
		KLen          int    `json:"kLen"`
		NDec          string `json:"nDec"`
		SealedB64     string `json:"sealedB64"`
	}
	if err := json.Unmarshal(out1, &step1); err != nil {
		t.Fatalf("parse node step 1 output: %v (%s)", err, string(out1))
	}

	// Step 2: Go BlindSignToken + UnsealBallot
	blindedBytes, err := base64.RawURLEncoding.DecodeString(step1.BlindedMsgB64)
	if err != nil {
		t.Fatalf("decode blindedMsg: %v", err)
	}
	blindSig, err := BlindSignToken(rsaPriv, blindedBytes)
	if err != nil {
		t.Fatalf("Go BlindSignToken failed: %v", err)
	}

	sealedBytes, err := base64.RawURLEncoding.DecodeString(step1.SealedB64)
	if err != nil {
		t.Fatalf("decode sealedB64: %v", err)
	}
	unsealed, err := UnsealBallot(elPrivRaw, electionID, positionID, sealedBytes)
	if err != nil {
		t.Fatalf("Go UnsealBallot failed on JS ciphertext: %v", err)
	}
	var decodedPayload struct {
		PositionID  string `json:"position_id"`
		CandidateID string `json:"candidate_id"`
		Abstain     bool   `json:"abstain"`
	}
	if err := json.Unmarshal(unsealed, &decodedPayload); err != nil {
		t.Fatalf("unmarshal unsealed ballot: %v", err)
	}
	if decodedPayload.PositionID != positionID || decodedPayload.CandidateID != candidateID || decodedPayload.Abstain {
		t.Fatalf("unexpected unsealed ballot payload: %+v", decodedPayload)
	}

	// Step 3: Node finalizeBlindSignature()
	script2 := `
const fs = require('fs');
const cryptoMod = require(process.argv[1]);
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const sigB64 = cryptoMod.finalizeBlindSignature(
  { inv: BigInt(input.invDec), kLen: input.kLen, n: BigInt(input.nDec) },
  input.blindSigB64
);
process.stdout.write(sigB64);
`
	in2, _ := json.Marshal(map[string]any{
		"invDec":      step1.InvDec,
		"kLen":        step1.KLen,
		"nDec":        step1.NDec,
		"blindSigB64": base64.RawURLEncoding.EncodeToString(blindSig),
	})
	cmd2 := exec.Command("node", "-e", script2, jsPath)
	cmd2.Stdin = bytes.NewReader(in2)
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("node step 2 failed: %v\noutput: %s", err, string(out2))
	}

	// Step 4: Go VerifyBlindToken()
	tokenBytes, err := base64.RawURLEncoding.DecodeString(step1.TokenB64)
	if err != nil {
		t.Fatalf("decode tokenB64: %v", err)
	}
	finalSigBytes, err := base64.RawURLEncoding.DecodeString(string(out2))
	if err != nil {
		t.Fatalf("decode finalSigB64: %v", err)
	}
	if err := VerifyBlindToken(&rsaPriv.PublicKey, tokenBytes, finalSigBytes); err != nil {
		t.Fatalf("Go VerifyBlindToken failed on JS unblinded signature: %v", err)
	}
}
