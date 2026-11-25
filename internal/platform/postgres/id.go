package postgres

import (
	"fmt"
	"strings"

	"github.com/oklog/ulid/v2"
)

const (
	idPrefixTenant        = "ten"
	idPrefixClientKey     = "ck"
	idPrefixPublicModel   = "pm"
	idPrefixModelRevision = "mr"
	idPrefixRequest       = "req"
	idPrefixJob           = "job"
	idPrefixEvent         = "evt"
	idPrefixOutbox        = "out"
	idPrefixArtifact      = "art"
	idPrefixIngress       = "ing"
	idPrefixChannel       = "chn"
	idPrefixCredential    = "cred"
	idPrefixAttempt       = "att"
)

func databaseID(publicID, prefix string) (string, error) {
	raw, found := strings.CutPrefix(publicID, prefix+"_")
	if !found {
		return "", fmt.Errorf("%s ID must use %q prefix", prefix, prefix+"_")
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil || parsed.String() != raw {
		return "", fmt.Errorf("%s ID contains an invalid ULID", prefix)
	}
	return raw, nil
}

// DecodeTenantID validates a client-visible Tenant ID and returns the
// canonical ULID used by PostgreSQL repositories. It is exported for local
// operator commands; protocol handlers should continue using authenticated
// scope instead of accepting arbitrary Tenant IDs.
func DecodeTenantID(value string) (string, error) {
	return databaseID(value, idPrefixTenant)
}

// DecodeModelRevisionID validates a client-visible Model Revision ID and
// returns the canonical ULID used by PostgreSQL repositories.
func DecodeModelRevisionID(value string) (string, error) {
	return databaseID(value, idPrefixModelRevision)
}

// DecodeJobID validates a client-visible Job ID and returns the canonical
// ULID used by PostgreSQL repositories.
func DecodeJobID(value string) (string, error) {
	return databaseID(value, idPrefixJob)
}

// EncodeChannelID converts a canonical PostgreSQL ULID into the
// client-visible Channel identity used by operator commands.
func EncodeChannelID(value string) (string, error) {
	return publicID(value, idPrefixChannel)
}

// EncodeCredentialID converts a canonical PostgreSQL ULID into the
// client-visible Credential identity used by operator commands.
func EncodeCredentialID(value string) (string, error) {
	return publicID(value, idPrefixCredential)
}

func publicID(databaseID, prefix string) (string, error) {
	parsed, err := ulid.ParseStrict(databaseID)
	if err != nil || parsed.String() != databaseID {
		return "", fmt.Errorf("database returned an invalid %s ULID", prefix)
	}
	return prefix + "_" + databaseID, nil
}
