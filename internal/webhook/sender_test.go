package webhook

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestSignPayloadAndVerifySignature(t *testing.T) {
	secret := []byte("secret")
	timestamp := "1700000000"
	payload := []byte(`{"a":1}`)
	want := "sha256=49f24e537407743fa4a0242bb63b94b9a47ee99cbbe071ccd8a22550ae411686"
	if got := SignPayload(secret, timestamp, payload); got != want {
		t.Fatalf("SignPayload() = %q, want %q", got, want)
	}
	if !VerifySignature(secret, timestamp, payload, want) {
		t.Fatal("VerifySignature() rejected a valid signature")
	}
	if VerifySignature(secret, timestamp, []byte(`{"a":2}`), want) {
		t.Fatal("VerifySignature() accepted a changed payload")
	}
	if VerifySignature([]byte("other"), timestamp, payload, want) {
		t.Fatal("VerifySignature() accepted a changed secret")
	}
}

func TestTargetPolicyBlocksInternalAndReservedAddresses(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "169.254.169.254", "192.0.2.1",
		"::1", "fc00::1", "2001:db8::1",
	}
	for _, value := range blocked {
		if !blockedAddress(parseTestIP(t, value)) {
			t.Errorf("blockedAddress(%s) = false", value)
		}
	}
	allowed := []string{"8.8.8.8", "2001:4860:4860::8888"}
	for _, value := range allowed {
		if blockedAddress(parseTestIP(t, value)) {
			t.Errorf("blockedAddress(%s) = true", value)
		}
	}
}

func TestTargetPolicyRejectsMalformedOrUnsafeTargets(t *testing.T) {
	policy := TargetPolicy{RequireHTTPS: true}
	for _, target := range []string{
		"http://example.com/callback",
		"https://127.0.0.1/callback",
		"https://user:pass@example.com/callback",
		"https://example.com/callback#fragment",
		"ftp://example.com/callback",
	} {
		if _, _, err := policy.resolve(context.Background(), target); err == nil {
			t.Errorf("resolve(%q) accepted an unsafe target", target)
		} else if !isTargetRejected(err) {
			t.Errorf("resolve(%q) error = %v, want ErrTargetRejected", target, err)
		}
	}
}

func TestTargetPolicyAcceptsPublicLiteral(t *testing.T) {
	policy := TargetPolicy{RequireHTTPS: true}
	_, addresses, err := policy.resolve(context.Background(), "https://8.8.8.8/callback")
	if err != nil {
		t.Fatalf("resolve() error = %v", err)
	}
	if len(addresses) != 1 || addresses[0].String() != "8.8.8.8" {
		t.Fatalf("resolved addresses = %v", addresses)
	}
}

func parseTestIP(t *testing.T, value string) []byte {
	t.Helper()
	// net.ParseIP returns a 16-byte representation; converting through the
	// policy is intentionally left to the production code under test.
	parsed := net.ParseIP(value)
	if parsed == nil {
		t.Fatalf("net.ParseIP(%q) returned nil", value)
	}
	return parsed
}

func isTargetRejected(err error) bool {
	return errors.Is(err, ErrTargetRejected)
}
