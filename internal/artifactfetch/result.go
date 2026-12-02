package artifactfetch

import (
	"io"
)

// BoundedReadCloser exposes whether a consumer drained the response through
// EOF and whether its declared length and byte limit were satisfied.
type BoundedReadCloser interface {
	io.ReadCloser
	VerifyComplete() error
}

// BoundedBody returns a stream that enforces the response's declared length
// and the caller's byte limit. The caller still owns and must close Body,
// including when validation fails before a stream is returned.
func (result Result) BoundedBody(maxBytes int64) (BoundedReadCloser, error) {
	if maxBytes < 1 {
		return nil, ErrInvalidConfiguration
	}
	if result.Body == nil {
		return nil, ErrEmptyResponse
	}
	if result.ContentLength < -1 {
		return nil, ErrContentLength
	}
	if result.ContentLength == 0 {
		return nil, ErrEmptyResponse
	}
	if result.ContentLength > maxBytes {
		return nil, ErrResponseTooLarge
	}
	return &boundedResultBody{
		ReadCloser: result.Body,
		expected:   result.ContentLength,
		maxBytes:   maxBytes,
	}, nil
}

type boundedResultBody struct {
	io.ReadCloser
	expected int64
	maxBytes int64
	read     int64
	finished bool
	terminal error
}

// VerifyComplete fails if the body was not fully consumed or if reading it
// terminated with invalid response evidence.
func (body *boundedResultBody) VerifyComplete() error {
	if body == nil || !body.finished {
		return ErrContentLength
	}
	return body.terminal
}

func (body *boundedResultBody) Read(buffer []byte) (int, error) {
	if body == nil || body.ReadCloser == nil {
		return 0, ErrEmptyResponse
	}
	if body.finished {
		if body.terminal != nil {
			return 0, body.terminal
		}
		return 0, io.EOF
	}
	if len(buffer) == 0 {
		return 0, nil
	}

	remaining := body.maxBytes - body.read
	if body.expected >= 0 && body.expected-body.read < remaining {
		remaining = body.expected - body.read
	}
	if remaining < 0 {
		if body.expected >= 0 && body.read > body.expected {
			return 0, body.finish(ErrContentLength)
		}
		return 0, body.finish(ErrResponseTooLarge)
	}
	if int64(len(buffer)) > remaining {
		// The one-byte probe distinguishes an exact-limit EOF from an
		// overlong response. Compute it only when slicing is necessary, so a
		// MaxInt64 limit cannot overflow.
		buffer = buffer[:remaining+1]
	}
	count, err := body.ReadCloser.Read(buffer)
	if count < 0 || count > len(buffer) {
		return 0, body.finish(ErrContentLength)
	}
	if int64(count) > remaining {
		allowed := int(remaining)
		body.read += int64(allowed)
		if body.expected >= 0 && body.read >= body.expected {
			return allowed, body.finish(ErrContentLength)
		}
		return allowed, body.finish(ErrResponseTooLarge)
	}
	body.read += int64(count)
	if err == nil {
		return count, nil
	}
	if err == io.EOF {
		if body.expected >= 0 && body.read != body.expected {
			return count, body.finish(ErrContentLength)
		}
		if body.read == 0 {
			return count, body.finish(ErrEmptyResponse)
		}
		return count, body.finish(nil)
	}
	return count, body.finish(err)
}

func (body *boundedResultBody) finish(err error) error {
	body.finished = true
	body.terminal = err
	if err != nil {
		return err
	}
	return io.EOF
}
