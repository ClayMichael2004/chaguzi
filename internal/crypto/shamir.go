package crypto

import (
	"crypto/rand"
	"errors"
	"fmt"
)

// Share represents a single GF(256) Shamir secret share.
type Share struct {
	Index byte
	Data  []byte
}

// SplitSecret splits secret into totalShares shares requiring threshold shares to reconstruct.
func SplitSecret(secret []byte, threshold, totalShares int) ([]Share, error) {
	if len(secret) == 0 {
		return nil, errors.New("secret cannot be empty")
	}
	if threshold < 2 || threshold > totalShares || totalShares > 255 {
		return nil, errors.New("require 2 <= threshold <= totalShares <= 255")
	}

	shares := make([]Share, totalShares)
	for i := 0; i < totalShares; i++ {
		shares[i] = Share{
			Index: byte(i + 1),
			Data:  make([]byte, len(secret)),
		}
	}

	coeffs := make([]byte, threshold)
	for byteIdx, s := range secret {
		coeffs[0] = s
		if _, err := rand.Read(coeffs[1:]); err != nil {
			return nil, fmt.Errorf("read random polynomial coefficients: %w", err)
		}
		for i := 0; i < totalShares; i++ {
			x := shares[i].Index
			shares[i].Data[byteIdx] = evalPoly(coeffs, x)
		}
	}
	return shares, nil
}

// CombineShares reconstructs the secret from at least threshold valid shares using Lagrange interpolation over GF(256).
func CombineShares(shares []Share) ([]byte, error) {
	if len(shares) < 2 {
		return nil, errors.New("need at least 2 shares")
	}
	secretLen := len(shares[0].Data)
	if secretLen == 0 {
		return nil, errors.New("share data cannot be empty")
	}
	seen := make(map[byte]bool, len(shares))
	for _, sh := range shares {
		if sh.Index == 0 {
			return nil, errors.New("invalid share index 0")
		}
		if len(sh.Data) != secretLen {
			return nil, errors.New("mismatched share lengths")
		}
		if seen[sh.Index] {
			return nil, fmt.Errorf("duplicate share index %d", sh.Index)
		}
		seen[sh.Index] = true
	}

	out := make([]byte, secretLen)
	for byteIdx := 0; byteIdx < secretLen; byteIdx++ {
		var acc byte
		for i, si := range shares {
			var num byte = 1
			var den byte = 1
			for j, sj := range shares {
				if i == j {
					continue
				}
				num = gfMul(num, sj.Index)
				den = gfMul(den, si.Index^sj.Index)
			}
			lagrange := gfDiv(num, den)
			acc ^= gfMul(si.Data[byteIdx], lagrange)
		}
		out[byteIdx] = acc
	}
	return out, nil
}

func evalPoly(coeffs []byte, x byte) byte {
	var res byte
	for i := len(coeffs) - 1; i >= 0; i-- {
		res = gfMul(res, x) ^ coeffs[i]
	}
	return res
}

// GF(256) arithmetic using AES irreducible polynomial x^8 + x^4 + x^3 + x + 1 (0x11b).
func gfMul(a, b byte) byte {
	var p byte
	for i := 0; i < 8; i++ {
		if b&1 != 0 {
			p ^= a
		}
		hiBit := a & 0x80
		a <<= 1
		if hiBit != 0 {
			a ^= 0x1b
		}
		b >>= 1
	}
	return p
}

func gfPow(a, e byte) byte {
	var res byte = 1
	base := a
	for e > 0 {
		if e&1 != 0 {
			res = gfMul(res, base)
		}
		base = gfMul(base, base)
		e >>= 1
	}
	return res
}

func gfDiv(a, b byte) byte {
	if b == 0 {
		panic("division by zero in GF(256)")
	}
	if a == 0 {
		return 0
	}
	inv := gfPow(b, 254)
	return gfMul(a, inv)
}
