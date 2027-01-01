// Package signing defines the ML-DSA-87 formats shared by the Windows
// package builder, release publisher and their respective verifiers.
package signing

import (
	"crypto/mldsa"
	"encoding/base64"
	"errors"
)

// Use distinct FIPS 204 contexts even though the keys are independent.
type Purpose string

const (
	Client   Purpose = "Tungsten client SHA-256"
	Manifest Purpose = "Tungsten update.json"
)

func Public(key *mldsa.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
}

func ParsePublic(encoded string) (*mldsa.PublicKey, error) {
	if len(encoded) != base64.StdEncoding.EncodedLen(mldsa.MLDSA87PublicKeySize) {
		return nil, errors.New("invalid ML-DSA-87 public key length")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	return mldsa.NewPublicKey(mldsa.MLDSA87(), raw)
}

func (p Purpose) Sign(key *mldsa.PrivateKey, data []byte) ([]byte, error) {
	return key.Sign(nil, data, &mldsa.Options{Context: string(p)})
}

func (p Purpose) Verify(public string, data, sig []byte) bool {
	key, err := ParsePublic(public)
	return err == nil && mldsa.Verify(key, data, sig, &mldsa.Options{Context: string(p)}) == nil
}
