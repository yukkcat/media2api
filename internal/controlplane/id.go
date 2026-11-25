package controlplane

import (
	"fmt"
	"strings"

	"github.com/oklog/ulid/v2"
)

type IDKind string

const (
	IDTenant        IDKind = "ten"
	IDClientKey     IDKind = "ck"
	IDPublicModel   IDKind = "pm"
	IDModelRevision IDKind = "mr"
	IDChannel       IDKind = "chn"
	IDCredential    IDKind = "cred"
	IDJob           IDKind = "job"
	IDRequest       IDKind = "req"
	IDAttempt       IDKind = "att"
	IDArtifact      IDKind = "art"
)

func DecodeID(value string, kind IDKind) (string, error) {
	if err := kind.validate(); err != nil {
		return "", err
	}
	raw, found := strings.CutPrefix(value, string(kind)+"_")
	if !found {
		return "", fmt.Errorf("%s ID must use %q prefix", kind, string(kind)+"_")
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil || parsed.String() != raw {
		return "", fmt.Errorf("%s ID contains an invalid ULID", kind)
	}
	return raw, nil
}

func EncodeID(raw string, kind IDKind) (string, error) {
	if err := kind.validate(); err != nil {
		return "", err
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil || parsed.String() != raw {
		return "", fmt.Errorf("stored %s ID is not a canonical ULID", kind)
	}
	return string(kind) + "_" + raw, nil
}

func (kind IDKind) validate() error {
	switch kind {
	case IDTenant, IDClientKey, IDPublicModel, IDModelRevision, IDChannel, IDCredential, IDJob, IDRequest, IDAttempt, IDArtifact:
		return nil
	default:
		return fmt.Errorf("unknown public ID kind %q", kind)
	}
}
