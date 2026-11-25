package secrets

import (
	"bytes"
	"errors"
	"testing"
)

func testMasterKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func TestSealOpenRoundTripAndKeyringCopiesInputs(t *testing.T) {
	t.Parallel()

	key := testMasterKey()
	version := "v1"
	aad := []byte("tenant-1/channel-1/credential-1")
	plaintext := []byte(`{"api_key":"secret-value","headers":{"X-Test":"value"}}`)
	keyring, err := NewSingleKeyring(version, key)
	if err != nil {
		t.Fatal(err)
	}
	key[0] = 'x'

	envelope, err := keyring.Seal(version, plaintext, aad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(envelope, plaintext) {
		t.Fatal("secret envelope contains plaintext")
	}
	opened, err := keyring.Open(version, envelope, aad)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("opened plaintext = %q, want %q", opened, plaintext)
	}

	// The keyring owns its key copy; changing the caller's buffer must not
	// change the result of a later decrypt.
	if _, err := Open(testMasterKey(), version, envelope, aad); err != nil {
		t.Fatalf("decrypt with original key: %v", err)
	}
}

func TestOpenRejectsTamperingVersionAndAssociatedData(t *testing.T) {
	t.Parallel()

	key := testMasterKey()
	envelope, err := Seal(key, "v1", []byte("secret"), []byte("stable-id"))
	if err != nil {
		t.Fatal(err)
	}

	tampered := append([]byte(nil), envelope...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := Open(key, "v1", tampered, []byte("stable-id")); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("tampered envelope error = %v, want ErrAuthentication", err)
	}
	if _, err := Open(key, "v1", envelope, []byte("other-id")); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("wrong associated data error = %v, want ErrAuthentication", err)
	}
	if _, err := Open(key, "v2", envelope, []byte("stable-id")); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("wrong version error = %v, want ErrAuthentication", err)
	}
}

func TestEnvelopeRejectsInvalidAndOversizedInputs(t *testing.T) {
	t.Parallel()

	key := testMasterKey()
	if _, err := Seal([]byte("short"), "v1", []byte("value"), nil); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("short key error = %v", err)
	}
	if _, err := Seal(key, " bad", []byte("value"), nil); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("invalid version error = %v", err)
	}
	if _, err := Seal(key, "v1", make([]byte, MaxPlaintextBytes+1), nil); !errors.Is(err, ErrPlaintextTooLarge) {
		t.Fatalf("large plaintext error = %v", err)
	}
	if _, err := Seal(key, "v1", []byte("value"), make([]byte, MaxAssociatedData+1)); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("large associated data error = %v", err)
	}

	envelope, err := Seal(key, "v1", []byte("value"), nil)
	if err != nil {
		t.Fatal(err)
	}
	tooLarge := append(append([]byte(nil), envelope...), make([]byte, maxEnvelopeBytes-len(envelope)+1)...)
	if _, err := Open(key, "v1", tooLarge, nil); !errors.Is(err, ErrEnvelopeTooLarge) {
		t.Fatalf("large envelope error = %v", err)
	}
	if _, err := Open(key, "v1", []byte("short"), nil); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("short envelope error = %v", err)
	}
}

func TestKeyringRejectsUnknownVersions(t *testing.T) {
	t.Parallel()

	keyring, err := NewSingleKeyring("v1", testMasterKey())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Seal("v2", []byte("value"), nil); !errors.Is(err, ErrUnknownKeyVersion) {
		t.Fatalf("unknown seal version error = %v", err)
	}
	if _, err := keyring.Open("v2", []byte("value"), nil); !errors.Is(err, ErrUnknownKeyVersion) {
		t.Fatalf("unknown open version error = %v", err)
	}
}
