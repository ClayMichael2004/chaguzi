package crypto

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/cloudflare/circl/blindsign/blindrsa"
)

const BlindRSABits = 2048

// BlindVariant is the RFC 9474 RSABSSA-SHA384-PSSZERO-Deterministic suite used across Go and JS.
const BlindVariant = blindrsa.SHA384PSSZeroDeterministic

// GenerateBlindRSAKeypair generates a 2048-bit RSA keypair with public exponent 65537.
func GenerateBlindRSAKeypair() (*rsa.PrivateKey, error) {
	priv, err := rsa.GenerateKey(rand.Reader, BlindRSABits)
	if err != nil {
		return nil, fmt.Errorf("generate rsa blind key: %w", err)
	}
	return priv, nil
}

// MarshalRSAPrivateKeyDER encodes an RSA private key in PKCS#8 DER bytes.
func MarshalRSAPrivateKeyDER(priv *rsa.PrivateKey) ([]byte, error) {
	return x509.MarshalPKCS8PrivateKey(priv)
}

// ParseRSAPrivateKeyDER parses PKCS#8 DER bytes into an RSA private key.
func ParseRSAPrivateKeyDER(der []byte) (*rsa.PrivateKey, error) {
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("parse pkcs8 private key: %w", err)
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("key is not RSA private key")
	}
	return rsaKey, nil
}

// MarshalRSAPublicKeyDER encodes an RSA public key in PKIX/SPKI DER bytes.
func MarshalRSAPublicKeyDER(pub *rsa.PublicKey) ([]byte, error) {
	return x509.MarshalPKIXPublicKey(pub)
}

// ParseRSAPublicKeyDER parses PKIX/SPKI DER bytes into an RSA public key.
func ParseRSAPublicKeyDER(der []byte) (*rsa.PublicKey, error) {
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("parse pkix public key: %w", err)
	}
	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("key is not RSA public key")
	}
	return rsaPub, nil
}

// RSAPublicModulusB64 exports the 256-byte big-endian RSA modulus N encoded as base64url for browser JS.
func RSAPublicModulusB64(pub *rsa.PublicKey) string {
	nBytes := make([]byte, (pub.N.BitLen()+7)/8)
	pub.N.FillBytes(nBytes)
	return base64.RawURLEncoding.EncodeToString(nBytes)
}

// BlindSignToken computes a blind RSA signature over a client-blinded message without learning the token.
func BlindSignToken(priv *rsa.PrivateKey, blindedMsg []byte) ([]byte, error) {
	if priv == nil {
		return nil, errors.New("signing key is nil")
	}
	signer := blindrsa.NewSigner(priv)
	sig, err := signer.BlindSign(blindedMsg)
	if err != nil {
		return nil, fmt.Errorf("blind sign: %w", err)
	}
	return sig, nil
}

// BlindVerifier caches an RFC 9474 blind-signature verifier for a position's immutable public key.
type BlindVerifier struct {
	inner blindrsa.Verifier
}

// NewBlindVerifier builds a reusable, read-only verifier for an RSA public key.
func NewBlindVerifier(pub *rsa.PublicKey) (*BlindVerifier, error) {
	if pub == nil {
		return nil, errors.New("public key is nil")
	}
	v, err := blindrsa.NewVerifier(BlindVariant, pub)
	if err != nil {
		return nil, fmt.Errorf("new blind verifier: %w", err)
	}
	return &BlindVerifier{inner: v}, nil
}

// Verify checks an unblinded token and signature in O(1) without allocating a new verifier.
func (v *BlindVerifier) Verify(token, signature []byte) error {
	if v == nil {
		return errors.New("verifier is nil")
	}
	return v.inner.Verify(token, signature)
}

// VerifyBlindToken verifies an unblinded token and signature under RFC 9474 RSABSSA-SHA384-PSSZERO-Deterministic.
func VerifyBlindToken(pub *rsa.PublicKey, token, signature []byte) error {
	v, err := NewBlindVerifier(pub)
	if err != nil {
		return err
	}
	return v.Verify(token, signature)
}
