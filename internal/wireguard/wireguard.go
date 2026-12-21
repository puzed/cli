// Package wireguard makes and reads WireGuard keys for private network devices. A device's private
// key is generated here and never sent to the API: only its public key is.
package wireguard

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
)

// PrivateKeyPlaceholder stands where the private key goes in a configuration the API renders.
const PrivateKeyPlaceholder = "<paste the device's private key here>"

// GenerateKey returns a fresh X25519 key pair, base64 as WireGuard writes them.
func GenerateKey() (privateKey string, publicKey string, err error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(key.Bytes()), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// PublicKeyOf derives the public key of a base64 private key.
func PublicKeyOf(privateKey string) (string, error) {
	raw, err := decodeKey(privateKey)
	if err != nil {
		return "", err
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// FillPrivateKey puts a private key into a configuration rendered with the placeholder.
func FillPrivateKey(config, privateKey string) string {
	return strings.Replace(config, PrivateKeyPlaceholder, strings.TrimSpace(privateKey), 1)
}

// PrivateKeyFromConfig reads the PrivateKey line of a wg-quick file, or the file itself when it
// holds only a key.
func PrivateKeyFromConfig(text string) (string, error) {
	text = strings.TrimSpace(text)
	if _, err := decodeKey(text); err == nil {
		return text, nil
	}
	for _, line := range strings.Split(text, "\n") {
		// Cut splits at the first "=", so base64 padding stays in the value.
		name, value, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "PrivateKey") {
			continue
		}
		value = strings.TrimSpace(value)
		if _, err := decodeKey(value); err != nil {
			return "", errors.New("the PrivateKey line does not hold a key")
		}
		return value, nil
	}
	return "", errors.New("no PrivateKey line")
}

func decodeKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if len(value) != 44 {
		return nil, errors.New("a key is 44 base64 characters")
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("a key is 32 bytes of base64")
	}
	return raw, nil
}
