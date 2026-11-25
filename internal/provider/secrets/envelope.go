// Package secrets provides the small, deliberately boring secret envelope
// used by provider credentials. The database stores only the envelope and a
// key version; plaintext is released to a provider adapter for one action and
// is never included in an execution snapshot or queue payload.
package secrets

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	AES256KeySize      = 32
	MaxVersionBytes    = 128
	MaxAssociatedData  = 4 << 10
	MaxPlaintextBytes  = 16 << 20
	maxEnvelopeBytes   = MaxPlaintextBytes + 256
	envelopeMagic      = "M2ASEC"
	envelopeVersion    = 1
	envelopeHeaderSize = len(envelopeMagic) + 1 + 1 + 1 + 2 + 4
	wrappedKeySize     = AES256KeySize + 16 // AES-GCM tag
)

var (
	ErrInvalidKey        = errors.New("secret key is invalid")
	ErrInvalidVersion    = errors.New("secret key version is invalid")
	ErrUnknownKeyVersion = errors.New("secret key version is unavailable")
	ErrInvalidEnvelope   = errors.New("secret envelope is invalid")
	ErrAuthentication    = errors.New("secret envelope authentication failed")
	ErrPlaintextTooLarge = errors.New("secret plaintext exceeds the configured limit")
	ErrEnvelopeTooLarge  = errors.New("secret envelope exceeds the configured limit")
)

// Keyring contains immutable copies of the master keys indexed by the
// version stored beside each provider credential. A Keyring is safe for
// concurrent use.
type Keyring struct {
	keys map[string][]byte
}

// NewKeyring validates and copies a set of AES-256 master keys.
func NewKeyring(keys map[string][]byte) (*Keyring, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: no keys configured", ErrInvalidKey)
	}
	copyOfKeys := make(map[string][]byte, len(keys))
	for version, key := range keys {
		if err := validateVersion(version); err != nil {
			return nil, err
		}
		if err := validateKey(key); err != nil {
			return nil, err
		}
		copyOfKeys[version] = append([]byte(nil), key...)
	}
	return &Keyring{keys: copyOfKeys}, nil
}

// NewSingleKeyring is the normal deployment constructor when one active
// master key is configured. Older versions can be added with NewKeyring when
// rotating credentials.
func NewSingleKeyring(version string, key []byte) (*Keyring, error) {
	return NewKeyring(map[string][]byte{version: key})
}

// ValidateKeyVersion validates the external version label used beside an
// encrypted credential. It is exported for configuration and provisioning
// commands without exposing the envelope implementation.
func ValidateKeyVersion(version string) error {
	return validateVersion(version)
}

// Seal encrypts plaintext with one master key without constructing a
// Keyring. It is useful for provisioning tools and tests; long-lived Workers
// should normally use Keyring so rotation can be configured explicitly.
func Seal(masterKey []byte, version string, plaintext, associatedData []byte) ([]byte, error) {
	return seal(masterKey, version, plaintext, associatedData)
}

// Open decrypts one envelope with one master key.
func Open(masterKey []byte, version string, envelope, associatedData []byte) ([]byte, error) {
	return open(masterKey, version, envelope, associatedData)
}

// Seal encrypts plaintext with the selected version. associatedData should be
// stable identity data such as tenant/channel/credential IDs; it is not
// stored in the envelope and must be supplied again to Open.
func (keyring *Keyring) Seal(version string, plaintext, associatedData []byte) ([]byte, error) {
	if keyring == nil {
		return nil, fmt.Errorf("%w: keyring is nil", ErrInvalidKey)
	}
	key, ok := keyring.keys[version]
	if !ok {
		return nil, fmt.Errorf("%w: requested version is unavailable", ErrUnknownKeyVersion)
	}
	return seal(key, version, plaintext, associatedData)
}

// Open authenticates and decrypts an envelope using the selected key version.
// Authentication failures intentionally do not distinguish tampering from an
// incorrect associated-data value.
func (keyring *Keyring) Open(version string, envelope, associatedData []byte) ([]byte, error) {
	if keyring == nil {
		return nil, fmt.Errorf("%w: keyring is nil", ErrInvalidKey)
	}
	key, ok := keyring.keys[version]
	if !ok {
		return nil, fmt.Errorf("%w: requested version is unavailable", ErrUnknownKeyVersion)
	}
	return open(key, version, envelope, associatedData)
}

func seal(masterKey []byte, version string, plaintext, associatedData []byte) ([]byte, error) {
	if err := validateVersion(version); err != nil {
		return nil, err
	}
	if err := validateKey(masterKey); err != nil {
		return nil, err
	}
	if len(associatedData) > MaxAssociatedData {
		return nil, fmt.Errorf("%w: associated data is too large", ErrInvalidEnvelope)
	}
	if len(plaintext) > MaxPlaintextBytes {
		return nil, ErrPlaintextTooLarge
	}

	master, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("%w: cipher construction failed", ErrInvalidKey)
	}
	masterGCM, err := cipher.NewGCM(master)
	if err != nil {
		return nil, fmt.Errorf("%w: cipher construction failed", ErrInvalidKey)
	}
	dataKey := make([]byte, AES256KeySize)
	defer zero(dataKey)
	if _, err := io.ReadFull(rand.Reader, dataKey); err != nil {
		return nil, fmt.Errorf("%w: random key generation failed", ErrInvalidEnvelope)
	}
	masterNonce := make([]byte, masterGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, masterNonce); err != nil {
		return nil, fmt.Errorf("%w: random nonce generation failed", ErrInvalidEnvelope)
	}
	dataCipher, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, fmt.Errorf("%w: data cipher construction failed", ErrInvalidEnvelope)
	}
	dataGCM, err := cipher.NewGCM(dataCipher)
	if err != nil {
		return nil, fmt.Errorf("%w: data cipher construction failed", ErrInvalidEnvelope)
	}
	dataNonce := make([]byte, dataGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, dataNonce); err != nil {
		return nil, fmt.Errorf("%w: random nonce generation failed", ErrInvalidEnvelope)
	}
	versionedData := versionedAAD(version, associatedData)
	wrappedKey := masterGCM.Seal(nil, masterNonce, dataKey, append([]byte("media2api:dek:"), versionedData...))
	ciphertext := dataGCM.Seal(nil, dataNonce, plaintext, append([]byte("media2api:secret:"), versionedData...))
	if len(wrappedKey) != wrappedKeySize || len(ciphertext) > MaxPlaintextBytes+dataGCM.Overhead() {
		return nil, fmt.Errorf("%w: generated payload has an invalid size", ErrInvalidEnvelope)
	}

	envelope := make([]byte, envelopeHeaderSize+len(masterNonce)+len(dataNonce)+len(wrappedKey)+len(ciphertext))
	if len(envelope) > maxEnvelopeBytes {
		return nil, ErrEnvelopeTooLarge
	}
	copy(envelope, envelopeMagic)
	offset := len(envelopeMagic)
	envelope[offset] = envelopeVersion
	offset++
	envelope[offset] = byte(len(masterNonce))
	offset++
	envelope[offset] = byte(len(dataNonce))
	offset++
	binary.BigEndian.PutUint16(envelope[offset:offset+2], uint16(len(wrappedKey)))
	offset += 2
	binary.BigEndian.PutUint32(envelope[offset:offset+4], uint32(len(ciphertext)))
	offset += 4
	offset += copy(envelope[offset:], masterNonce)
	offset += copy(envelope[offset:], dataNonce)
	offset += copy(envelope[offset:], wrappedKey)
	copy(envelope[offset:], ciphertext)
	return envelope, nil
}

func open(masterKey []byte, version string, envelope, associatedData []byte) ([]byte, error) {
	if err := validateVersion(version); err != nil {
		return nil, err
	}
	if err := validateKey(masterKey); err != nil {
		return nil, err
	}
	if len(associatedData) > MaxAssociatedData {
		return nil, fmt.Errorf("%w: associated data is too large", ErrInvalidEnvelope)
	}
	if len(envelope) < envelopeHeaderSize {
		return nil, ErrInvalidEnvelope
	}
	if len(envelope) > maxEnvelopeBytes {
		return nil, ErrEnvelopeTooLarge
	}
	if !bytes.Equal(envelope[:len(envelopeMagic)], []byte(envelopeMagic)) {
		return nil, ErrInvalidEnvelope
	}
	offset := len(envelopeMagic)
	if envelope[offset] != envelopeVersion {
		return nil, ErrInvalidEnvelope
	}
	offset++
	masterNonceSize := int(envelope[offset])
	offset++
	dataNonceSize := int(envelope[offset])
	offset++
	wrappedSize := int(binary.BigEndian.Uint16(envelope[offset : offset+2]))
	offset += 2
	ciphertextSize := int(binary.BigEndian.Uint32(envelope[offset : offset+4]))
	offset += 4
	if masterNonceSize < 1 || dataNonceSize < 1 || wrappedSize != wrappedKeySize || ciphertextSize < 0 || ciphertextSize > MaxPlaintextBytes+32 {
		return nil, ErrInvalidEnvelope
	}
	if masterNonceSize > len(envelope)-offset || dataNonceSize > len(envelope)-offset-masterNonceSize || wrappedSize > len(envelope)-offset-masterNonceSize-dataNonceSize || ciphertextSize != len(envelope)-offset-masterNonceSize-dataNonceSize-wrappedSize {
		return nil, ErrInvalidEnvelope
	}
	masterNonce := envelope[offset : offset+masterNonceSize]
	offset += masterNonceSize
	dataNonce := envelope[offset : offset+dataNonceSize]
	offset += dataNonceSize
	wrappedKey := envelope[offset : offset+wrappedSize]
	offset += wrappedSize
	ciphertext := envelope[offset:]

	master, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("%w: cipher construction failed", ErrInvalidKey)
	}
	masterGCM, err := cipher.NewGCM(master)
	if err != nil || len(masterNonce) != masterGCM.NonceSize() {
		return nil, ErrInvalidEnvelope
	}
	versionedData := versionedAAD(version, associatedData)
	dataKey, err := masterGCM.Open(nil, masterNonce, wrappedKey, append([]byte("media2api:dek:"), versionedData...))
	if err != nil || len(dataKey) != AES256KeySize {
		zero(dataKey)
		return nil, ErrAuthentication
	}
	defer zero(dataKey)
	dataCipher, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	dataGCM, err := cipher.NewGCM(dataCipher)
	if err != nil || len(dataNonce) != dataGCM.NonceSize() {
		return nil, ErrInvalidEnvelope
	}
	plaintext, err := dataGCM.Open(nil, dataNonce, ciphertext, append([]byte("media2api:secret:"), versionedData...))
	if err != nil {
		zero(plaintext)
		return nil, ErrAuthentication
	}
	return plaintext, nil
}

func validateKey(key []byte) error {
	if len(key) != AES256KeySize {
		return fmt.Errorf("%w: AES-256 requires exactly %d bytes", ErrInvalidKey, AES256KeySize)
	}
	return nil
}

func validateVersion(version string) error {
	if version == "" || strings.TrimSpace(version) != version || len(version) > MaxVersionBytes {
		return ErrInvalidVersion
	}
	for _, character := range version {
		if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') && character != '-' && character != '_' && character != '.' {
			return ErrInvalidVersion
		}
	}
	return nil
}

func versionedAAD(version string, associatedData []byte) []byte {
	result := make([]byte, 0, len(version)+len(associatedData)+3)
	result = append(result, byte(len(version)>>8), byte(len(version)))
	result = append(result, version...)
	result = append(result, associatedData...)
	return result
}

func zero(value []byte) {
	for index := range value {
		value[index] = 0
	}
}
