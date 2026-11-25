package clientkey

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/yukkcat/media2api/internal/intake"
)

const (
	tokenPrefix        = "m2a_live_"
	secretBytes        = 32
	lookupPrefixBytes  = 8
	minimumPepperBytes = 32
)

var (
	ErrInvalid    = errors.New("invalid Client Key")
	prefixPattern = regexp.MustCompile(`^[A-Za-z0-9]{8,32}$`)
)

type Authenticator interface {
	Authenticate(context.Context, string) (intake.AuthenticatedClient, error)
}

type AuthenticatorFunc func(context.Context, string) (intake.AuthenticatedClient, error)

func (f AuthenticatorFunc) Authenticate(ctx context.Context, token string) (intake.AuthenticatedClient, error) {
	return f(ctx, token)
}

type Generated struct {
	Token      string
	KeyPrefix  string
	SecretHash [sha256.Size]byte
}

func Generate(pepper []byte) (Generated, error) {
	return GenerateWithRandom(pepper, rand.Reader)
}

func GenerateWithRandom(pepper []byte, source io.Reader) (Generated, error) {
	if source == nil {
		return Generated{}, fmt.Errorf("Client Key random source is required")
	}
	prefixBytes := make([]byte, lookupPrefixBytes)
	if _, err := io.ReadFull(source, prefixBytes); err != nil {
		return Generated{}, fmt.Errorf("generate Client Key prefix: %w", err)
	}
	secret := make([]byte, secretBytes)
	if _, err := io.ReadFull(source, secret); err != nil {
		return Generated{}, fmt.Errorf("generate Client Key secret: %w", err)
	}
	keyPrefix := hex.EncodeToString(prefixBytes)
	token := tokenPrefix + keyPrefix + "_" + base64.RawURLEncoding.EncodeToString(secret)
	hash, err := Hash(pepper, token)
	if err != nil {
		return Generated{}, err
	}
	return Generated{Token: token, KeyPrefix: keyPrefix, SecretHash: hash}, nil
}

func LookupPrefix(token string) (string, error) {
	remainder, found := strings.CutPrefix(token, tokenPrefix)
	if !found {
		return "", ErrInvalid
	}
	keyPrefix, encodedSecret, found := strings.Cut(remainder, "_")
	if !found || !prefixPattern.MatchString(keyPrefix) || encodedSecret == "" {
		return "", ErrInvalid
	}
	secret, err := base64.RawURLEncoding.DecodeString(encodedSecret)
	if err != nil || len(secret) != secretBytes {
		return "", ErrInvalid
	}
	return keyPrefix, nil
}

func Hash(pepper []byte, token string) ([sha256.Size]byte, error) {
	if len(pepper) < minimumPepperBytes {
		return [sha256.Size]byte{}, fmt.Errorf("Client Key pepper must contain at least %d bytes", minimumPepperBytes)
	}
	mac := hmac.New(sha256.New, pepper)
	_, _ = mac.Write([]byte(token))
	var result [sha256.Size]byte
	copy(result[:], mac.Sum(nil))
	return result, nil
}
