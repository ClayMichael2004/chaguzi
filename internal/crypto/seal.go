package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

const (
	eciesInfo       = "chaguzi-ballot-v1"
	p256PubKeyBytes = 65
	gcmNonceBytes   = 12
)

// GenerateElectionKeypair generates a P-256 ECDH keypair for ballot sealing.
// Returns base64url-encoded uncompressed public key and raw 32-byte private key.
func GenerateElectionKeypair() (pubB64 string, privRaw []byte, err error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, fmt.Errorf("generate p256 key: %w", err)
	}
	pub := priv.PublicKey().Bytes()
	return base64.RawURLEncoding.EncodeToString(pub), priv.Bytes(), nil
}

// SealBallot encrypts a serialized ballot payload using ECIES P-256 + HKDF-SHA256 + AES-256-GCM.
// Output format: ephemeralPub (65 bytes) || nonce (12 bytes) || ciphertext+tag.
func SealBallot(electionPubB64, electionID, positionID string, plaintext []byte) ([]byte, error) {
	pubBytes, err := base64.RawURLEncoding.DecodeString(electionPubB64)
	if err != nil {
		return nil, fmt.Errorf("decode election public key: %w", err)
	}
	recipientPub, err := ecdh.P256().NewPublicKey(pubBytes)
	if err != nil {
		return nil, fmt.Errorf("parse election public key: %w", err)
	}

	ephemPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral key: %w", err)
	}
	shared, err := ephemPriv.ECDH(recipientPub)
	if err != nil {
		return nil, fmt.Errorf("ecdh: %w", err)
	}

	aesKey, err := deriveBallotAESKey(shared, electionID)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, fmt.Errorf("new aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new gcm: %w", err)
	}
	nonce := make([]byte, gcmNonceBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("read nonce: %w", err)
	}

	aad := buildBallotAAD(electionID, positionID)
	ct := gcm.Seal(nil, nonce, plaintext, aad)
	ephemPubBytes := ephemPriv.PublicKey().Bytes()

	out := make([]byte, 0, len(ephemPubBytes)+len(nonce)+len(ct))
	out = append(out, ephemPubBytes...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// ParseElectionPrivateKey parses a raw 32-byte P-256 election private key once for batch unsealing.
func ParseElectionPrivateKey(privRaw []byte) (*ecdh.PrivateKey, error) {
	priv, err := ecdh.P256().NewPrivateKey(privRaw)
	if err != nil {
		return nil, fmt.Errorf("parse election private key: %w", err)
	}
	return priv, nil
}

func buildBallotAAD(electionID, positionID string) []byte {
	aad := make([]byte, len(electionID)+1+len(positionID))
	copy(aad, electionID)
	aad[len(electionID)] = ':'
	copy(aad[len(electionID)+1:], positionID)
	return aad
}

// UnsealBallot decrypts a sealed ballot payload using the election's raw P-256 private key bytes.
func UnsealBallot(privRaw []byte, electionID, positionID string, sealed []byte) ([]byte, error) {
	priv, err := ParseElectionPrivateKey(privRaw)
	if err != nil {
		return nil, err
	}
	return UnsealBallotWithKey(priv, electionID, positionID, sealed)
}

// UnsealBallotWithKey decrypts a sealed ballot payload using an already-parsed P-256 private key,
// avoiding repeated curve/key parsing overhead during tallying.
func UnsealBallotWithKey(priv *ecdh.PrivateKey, electionID, positionID string, sealed []byte) ([]byte, error) {
	if priv == nil {
		return nil, errors.New("election private key is nil")
	}
	if len(sealed) <= p256PubKeyBytes+gcmNonceBytes {
		return nil, errors.New("sealed ballot too short")
	}

	ephemPubBytes := sealed[:p256PubKeyBytes]
	nonce := sealed[p256PubKeyBytes : p256PubKeyBytes+gcmNonceBytes]
	ct := sealed[p256PubKeyBytes+gcmNonceBytes:]

	ephemPub, err := ecdh.P256().NewPublicKey(ephemPubBytes)
	if err != nil {
		return nil, fmt.Errorf("parse ephemeral public key: %w", err)
	}
	shared, err := priv.ECDH(ephemPub)
	if err != nil {
		return nil, fmt.Errorf("ecdh: %w", err)
	}

	aesKey, err := deriveBallotAESKey(shared, electionID)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, fmt.Errorf("new aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("new gcm: %w", err)
	}

	aad := buildBallotAAD(electionID, positionID)
	plaintext, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, fmt.Errorf("unseal ballot: %w", err)
	}
	return plaintext, nil
}

func deriveBallotAESKey(shared []byte, electionID string) ([]byte, error) {
	r := hkdf.New(sha256.New, shared, []byte(electionID), []byte(eciesInfo))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, fmt.Errorf("derive hkdf key: %w", err)
	}
	return key, nil
}
