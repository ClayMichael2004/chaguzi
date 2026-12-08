package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
)

// GenerateOTP generates a cryptographically random 6-digit numeric code.
func GenerateOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("generate otp: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// HashOTP computes an HMAC-SHA256 digest of a scoped OTP code using the server pepper.
func HashOTP(pepper []byte, scope, code string) string {
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(scope))))
	mac.Write([]byte{':'})
	mac.Write([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyOTP compares a candidate OTP against a stored HMAC-SHA256 digest in constant time.
func VerifyOTP(pepper []byte, scope, candidateCode, expectedHex string) bool {
	actualHex := HashOTP(pepper, scope, candidateCode)
	actualBytes, err1 := hex.DecodeString(actualHex)
	expectedBytes, err2 := hex.DecodeString(expectedHex)
	if err1 != nil || err2 != nil || len(actualBytes) != len(expectedBytes) {
		return false
	}
	return subtle.ConstantTimeCompare(actualBytes, expectedBytes) == 1
}

// HashIdentifier produces a deterministic keyed HMAC-SHA256 hex digest for email/token lookups.
func HashIdentifier(pepper []byte, value string) string {
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(mac.Sum(nil))
}

// RandomTokenHex generates n random bytes encoded as lowercase hex.
func RandomTokenHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}
