package artifact

import (
	"context"
	"errors"
)

// Only failures confined to one image permit processing later images. Database
// and coordination failures must stop the pass before another state change.
type outputProcessingError struct{ cause error }

func (err *outputProcessingError) Error() string { return err.cause.Error() }
func (err *outputProcessingError) Unwrap() error { return err.cause }

func canContinueOutputs(err error) bool {
	var failure *outputProcessingError
	return errors.As(err, &failure) && !errors.Is(err, context.Canceled)
}
