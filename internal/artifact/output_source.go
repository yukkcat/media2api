package artifact

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// UnresolvedImageMediaType reserves a provider output before its remote bytes
// can be read. Only verified staging evidence may replace it with a real MIME.
const UnresolvedImageMediaType = "image/unknown"

type openedOutputSource struct {
	body      io.ReadCloser
	owned     bool
	mediaType string
	verify    func() error
}

// openSource keeps the HTTP response evidence with its body. Provider adapters
// describe the source; only this pipeline downloads and verifies image bytes.
func (processor *Processor) openSource(ctx context.Context, kind media.Kind, source provider.OutputSource) (openedOutputSource, error) {
	if source.Kind == provider.OutputSourceInline {
		declared, err := outputDeclaration(kind, source.MediaType)
		return openedOutputSource{body: source.Inline, mediaType: declared}, err
	}
	if source.Kind != provider.OutputSourceRemoteURL {
		return openedOutputSource{}, fmt.Errorf("unsupported provider output source %q", source.Kind)
	}
	if processor.remote == nil {
		return openedOutputSource{}, ErrRemoteSourceUnsupported
	}
	remote, err := processor.remote.Open(ctx, source.URL)
	if err != nil {
		return openedOutputSource{}, fmt.Errorf("fetch provider output URL: %w", err)
	}
	if remote.Body == nil {
		return openedOutputSource{}, artifactfetch.ErrEmptyResponse
	}
	fail := func(cause error) (openedOutputSource, error) {
		return openedOutputSource{}, errors.Join(cause, remote.Body.Close())
	}
	boundedBody, err := remote.BoundedBody(processor.config.MaxObjectBytes)
	if err != nil {
		return fail(err)
	}
	var body io.ReadCloser = boundedBody
	declared, err := outputDeclaration(kind, source.MediaType)
	if err != nil {
		return fail(err)
	}
	responseMIME, err := outputDeclaration(kind, remote.MediaType)
	if err != nil {
		return fail(err)
	}
	if declared != "" && responseMIME != "" && declared != responseMIME {
		return fail(fmt.Errorf("provider output media type %q does not match response %q", declared, responseMIME))
	}
	if responseMIME != "" {
		declared = responseMIME
	}
	if kind == media.KindImage {
		// Check transport declarations before a staging object can become
		// recoverable. Otherwise a crash between Put and validation would lose
		// the HTTP MIME when the provider supplied an unresolved declaration.
		buffered := bufio.NewReaderSize(body, outputSniffPrefix)
		header, peekErr := buffered.Peek(outputSniffPrefix)
		if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, bufio.ErrBufferFull) {
			return fail(fmt.Errorf("read remote image header: %w", peekErr))
		}
		detected, err := DetectOutputImageMediaType(header)
		if err != nil {
			return fail(fmt.Errorf("detect remote image media type: %w", err))
		}
		if declared != "" && declared != detected {
			return fail(fmt.Errorf("declared media type %q does not match detected %q", declared, detected))
		}
		declared = detected
		body = &bufferedOutputBody{Reader: buffered, Closer: boundedBody}
	}
	return openedOutputSource{
		body: body, owned: true, mediaType: declared,
		verify: boundedBody.VerifyComplete,
	}, nil
}

type bufferedOutputBody struct {
	io.Reader
	io.Closer
}

func outputDeclaration(kind media.Kind, value string) (string, error) {
	if value == "" || kind == media.KindImage && value == UnresolvedImageMediaType {
		return "", nil
	}
	if kind == media.KindImage {
		return CanonicalOutputImageMediaType(value)
	}
	return value, nil
}
