package cryptocodec

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/fips140"
	"encoding/base64"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/cryptoutils"
	"github.com/stackrox/rox/pkg/sync"
)

const gcmNonceSizeBytes = 12

var (
	once sync.Once
	cc   CryptoCodec
)

// CryptoCodec interface allows encrypting and decrypting secrets using a key
type CryptoCodec interface {
	// Encrypt encrypts the given text and returns the encrypted
	// bytes as a base64 std encoded string. The encryption key should be a base64 std encoded string.
	Encrypt(keyString string, stringToEncrypt string) (string, error)

	// Decrypt decrypts the given base64 std encoded encrypted string
	// and returns the decrypted bytes as string. The encryption key should be a base64 std encoded string.
	Decrypt(keyString string, stringToDecrypt string) (string, error)
}

// Singleton returns singleton instance of the crypto codec
func Singleton() CryptoCodec {
	once.Do(func() {
		cc = NewGCMCryptoCodec()
	})
	return cc
}

// NewGCMCryptoCodec returns new CryptoCodec that can perform GCM encryption/decryption
func NewGCMCryptoCodec() CryptoCodec {
	return &gcmCryptoCodecImpl{
		nonceGen: cryptoutils.NewNonceGenerator(gcmNonceSizeBytes, nil),
	}
}

type gcmCryptoCodecImpl struct {
	nonceGen cryptoutils.NonceGenerator
}

// Encrypt GCM encrypts the given text and returns the encrypted
// bytes as a base64 std encoded string. The encryption key should be a base64 std encoded string.
func (gcm *gcmCryptoCodecImpl) Encrypt(keyString string, stringToEncrypt string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(keyString)
	if err != nil {
		return "", err
	}
	bytesToEncrypt := []byte(stringToEncrypt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	// ALLOW-NOTE(fips140=only): this codec manages nonces itself (they are
	// crypto/rand-generated and prepended to the ciphertext), which the
	// FIPS module models as "GCM with arbitrary IVs". Follow-up: migrate to
	// NewGCMWithRandomNonce.
	var aesgcm cipher.AEAD
	fips140.WithoutEnforcement(func() {
		aesgcm, err = cipher.NewGCMWithNonceSize(block, gcmNonceSizeBytes)
	})
	if err != nil {
		return "", err
	}

	nonce, err := gcm.nonceGen.NonceBytes()
	if err != nil {
		return "", err
	}

	cipherText := aesgcm.Seal(nil, nonce, bytesToEncrypt, nil)
	// Append nonce at the beginning of encrypted string so that it can be reused at decryption
	cipherText = append(nonce, cipherText...)
	return base64.StdEncoding.EncodeToString(cipherText), nil
}

// Decrypt decrypts the given base64 std encoded encrypted string
// and returns the decrypted bytes as string. The encryption key should be a base64 std encoded string.
func (gcm *gcmCryptoCodecImpl) Decrypt(keyString string, stringToDecrypt string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(keyString)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	// ALLOW-NOTE(fips140=only): this codec manages nonces itself (they are
	// crypto/rand-generated and prepended to the ciphertext), which the
	// FIPS module models as "GCM with arbitrary IVs". Follow-up: migrate to
	// NewGCMWithRandomNonce.
	var aesgcm cipher.AEAD
	fips140.WithoutEnforcement(func() {
		aesgcm, err = cipher.NewGCMWithNonceSize(block, gcmNonceSizeBytes)
	})
	if err != nil {
		return "", err
	}

	cipherText, err := base64.StdEncoding.DecodeString(stringToDecrypt)
	if err != nil {
		return "", err
	}
	if len(cipherText) < aesgcm.NonceSize() {
		return "", errors.New("Invalid encrypted string")
	}
	nonce := cipherText[:aesgcm.NonceSize()]
	decrypted, err := aesgcm.Open(nil, nonce, cipherText[aesgcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(decrypted), nil
}
