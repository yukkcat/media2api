package intake

import (
	"errors"
	"fmt"
	"time"
)

type FaultKind string

const (
	FaultBadRequest    FaultKind = "BAD_REQUEST"
	FaultUnauthorized  FaultKind = "UNAUTHORIZED"
	FaultConflict      FaultKind = "CONFLICT"
	FaultUnprocessable FaultKind = "UNPROCESSABLE"
	FaultRateLimited   FaultKind = "RATE_LIMITED"
	FaultUnavailable   FaultKind = "UNAVAILABLE"
)

type Fault struct {
	Kind       FaultKind
	Code       string
	Message    string
	Param      string
	RetryAfter time.Duration
	Cause      error
}

func (f *Fault) Error() string {
	if f == nil {
		return "<nil>"
	}
	if f.Param != "" {
		return fmt.Sprintf("%s: %s (%s)", f.Code, f.Message, f.Param)
	}
	return fmt.Sprintf("%s: %s", f.Code, f.Message)
}

func (f *Fault) Unwrap() error {
	if f == nil {
		return nil
	}
	return f.Cause
}

func NewFault(kind FaultKind, code, message, param string) *Fault {
	return &Fault{Kind: kind, Code: code, Message: message, Param: param}
}

func FaultFrom(err error) (*Fault, bool) {
	var fault *Fault
	return fault, errors.As(err, &fault)
}
