package clientkey

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
)

func TestGenerateProducesParseableKeyAndKeyedHash(t *testing.T) {
	t.Parallel()

	pepper := bytes.Repeat([]byte{0x42}, 32)
	random := bytes.NewReader(bytes.Repeat([]byte{0x24}, lookupPrefixBytes+secretBytes))
	generated, err := GenerateWithRandom(pepper, random)
	if err != nil {
		t.Fatalf("GenerateWithRandom() error = %v", err)
	}
	prefix, err := LookupPrefix(generated.Token)
	if err != nil {
		t.Fatalf("LookupPrefix() error = %v", err)
	}
	if prefix != generated.KeyPrefix || len(generated.SecretHash) != sha256.Size {
		t.Fatalf("generated Client Key = %+v", generated)
	}
	want, err := Hash(pepper, generated.Token)
	if err != nil {
		t.Fatalf("Hash() error = %v", err)
	}
	if !bytes.Equal(generated.SecretHash[:], want[:]) {
		t.Fatal("stored hash does not authenticate generated token")
	}
}

func TestLookupPrefixRejectsMalformedKeys(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"", "m2a_live_short_bad", "m2a_test_12345678_value", "m2a_live_12345678_bad"} {
		if _, err := LookupPrefix(token); !errors.Is(err, ErrInvalid) {
			t.Fatalf("LookupPrefix(%q) error = %v, want ErrInvalid", token, err)
		}
	}
}

func TestHashRequiresHighEntropyPepper(t *testing.T) {
	t.Parallel()

	if _, err := Hash([]byte("short"), "token"); err == nil {
		t.Fatal("Hash() accepted a short pepper")
	}
}
