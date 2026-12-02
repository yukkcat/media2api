package artifactfetch

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestResultBoundedBodyValidatesResponseEvidence(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		content     []byte
		length      int64
		maxBytes    int64
		wantErr     error
		wantContent []byte
	}{
		{name: "exact length", content: []byte("image"), length: 5, maxBytes: 8, wantContent: []byte("image")},
		{name: "unknown length", content: []byte("image"), length: -1, maxBytes: 8, wantContent: []byte("image")},
		{name: "short body", content: []byte("img"), length: 5, maxBytes: 8, wantErr: ErrContentLength},
		{name: "long body", content: []byte("image!"), length: 5, maxBytes: 8, wantErr: ErrContentLength},
		{name: "unknown body over limit", content: []byte("image!"), length: -1, maxBytes: 5, wantErr: ErrResponseTooLarge},
		{name: "unknown empty body", content: nil, length: -1, maxBytes: 8, wantErr: ErrEmptyResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := (Result{
				Body:          io.NopCloser(bytes.NewReader(test.content)),
				ContentLength: test.length,
			}).BoundedBody(test.maxBytes)
			if err != nil {
				t.Fatalf("BoundedBody() error = %v", err)
			}
			got, readErr := io.ReadAll(body)
			closeErr := body.Close()
			if test.wantErr != nil {
				if !errors.Is(readErr, test.wantErr) {
					t.Fatalf("ReadAll() error = %v, want %v", readErr, test.wantErr)
				}
				if readErr == nil && !bytes.Equal(got, test.wantContent) {
					t.Fatalf("ReadAll() bytes = %q, want %q", got, test.wantContent)
				}
			} else if readErr != nil || closeErr != nil || !bytes.Equal(got, test.wantContent) {
				t.Fatalf("ReadAll() = %q, read error = %v, close error = %v", got, readErr, closeErr)
			}
			if test.wantErr != nil {
				if !errors.Is(body.(*boundedResultBody).terminal, test.wantErr) {
					t.Fatalf("terminal error = %v, want %v", body.(*boundedResultBody).terminal, test.wantErr)
				}
				if _, stickyErr := body.Read(make([]byte, 1)); !errors.Is(stickyErr, test.wantErr) {
					t.Fatalf("subsequent Read() error = %v, want sticky %v", stickyErr, test.wantErr)
				}
			}
		})
	}
}

func TestResultBoundedBodyRejectsInvalidLengthsBeforeReading(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name     string
		length   int64
		maxBytes int64
		wantErr  error
	}{
		{name: "less than unknown sentinel", length: -2, maxBytes: 8, wantErr: ErrContentLength},
		{name: "empty", length: 0, maxBytes: 8, wantErr: ErrEmptyResponse},
		{name: "larger than byte limit", length: 9, maxBytes: 8, wantErr: ErrResponseTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &closeTrackingReader{Reader: bytes.NewReader([]byte("image"))}
			_, err := (Result{Body: body, ContentLength: test.length}).BoundedBody(test.maxBytes)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("BoundedBody() error = %v, want %v", err, test.wantErr)
			}
			if body.closed {
				t.Fatal("BoundedBody() closed the body after upfront validation failed")
			}
			if err := body.Close(); err != nil || !body.closed {
				t.Fatalf("caller could not close rejected result body: closed=%v error=%v", body.closed, err)
			}
		})
	}

	if _, err := (Result{Body: io.NopCloser(bytes.NewReader(nil)), ContentLength: -1}).BoundedBody(0); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("zero byte limit error = %v, want %v", err, ErrInvalidConfiguration)
	}
	if _, err := (Result{ContentLength: -1}).BoundedBody(8); !errors.Is(err, ErrEmptyResponse) {
		t.Fatalf("nil body error = %v, want %v", err, ErrEmptyResponse)
	}
}

type closeTrackingReader struct {
	*bytes.Reader
	closed bool
}

func (reader *closeTrackingReader) Close() error {
	reader.closed = true
	return nil
}
