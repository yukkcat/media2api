package artifact

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"os"

	"github.com/HugoSmits86/nativewebp"

	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func outputMediaType(plan execution.Plan, original string) string {
	if plan.Job.Request.Kind == media.KindImage {
		if target := plan.Attempt.Route.ProcessingPolicy.Media.OutputMIME(); target != "" {
			return target
		}
	}
	return original
}

// openProcessedSource runs only while consuming the original completion. The
// handoff already names the final MIME; subsequent recovery reads staging and
// never reopens a provider stream or repeats this encoding step.
func (processor *Processor) openProcessedSource(ctx context.Context, plan execution.Plan, source provider.OutputSource) (io.ReadCloser, bool, error) {
	reader, owned, err := processor.openSource(ctx, plan, source)
	if err != nil {
		return nil, false, err
	}
	target := outputMediaType(plan, "")
	if target == "" {
		return reader, owned, nil
	}
	processed, err := processor.encodeImage(ctx, reader, source.MediaType, target)
	if owned {
		err = errors.Join(err, reader.Close())
	}
	if err != nil {
		if processed != nil {
			_ = processed.Close()
		}
		return nil, false, err
	}
	return processed, true, nil
}

func (processor *Processor) encodeImage(ctx context.Context, source io.Reader, declaredMIME, targetMIME string) (_ io.ReadCloser, err error) {
	input, err := newTemporaryImage()
	if err != nil {
		return nil, err
	}
	keepInput := false
	defer func() {
		if !keepInput {
			err = errors.Join(err, input.Close())
		}
	}()
	bounded := newIntegrityReader(ctx, source, processor.config.MaxObjectBytes)
	if _, err = io.Copy(input, bounded); err != nil {
		return nil, err
	}
	if bounded.size > processor.config.MaxObjectBytes {
		return nil, ErrObjectTooLarge
	}
	if _, err = input.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	metadata, err := processor.validator.Validate(ctx, media.KindImage, declaredMIME, input, bounded.size)
	if err != nil {
		return nil, fmt.Errorf("validate image before encoding: %w", err)
	}
	if err = metadata.Validate(media.KindImage); err != nil {
		return nil, err
	}
	if _, err = input.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if metadata.MediaType == targetMIME {
		keepInput = true
		return input, nil
	}
	decoded, _, err := image.Decode(newIntegrityReader(ctx, input, processor.config.MaxObjectBytes))
	if err != nil {
		return nil, fmt.Errorf("decode image for encoding: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if bounds := decoded.Bounds(); bounds.Dx() != metadata.Width || bounds.Dy() != metadata.Height {
		return nil, fmt.Errorf("decoded image dimensions changed after validation")
	}
	output, err := newTemporaryImage()
	if err != nil {
		return nil, err
	}
	keepOutput := false
	defer func() {
		if !keepOutput {
			err = errors.Join(err, output.Close())
		}
	}()
	writer := &imageEncodingWriter{ctx: ctx, writer: output, remaining: processor.config.MaxObjectBytes}
	switch targetMIME {
	case "image/png":
		encoder := png.Encoder{CompressionLevel: png.BestSpeed}
		err = encoder.Encode(writer, decoded)
	case "image/jpeg":
		// JPEG cannot represent alpha. Composite against white explicitly.
		opaque := image.NewRGBA(decoded.Bounds())
		draw.Draw(opaque, opaque.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), decoded, decoded.Bounds().Min, draw.Over)
		err = jpeg.Encode(writer, opaque, &jpeg.Options{Quality: 95})
	case "image/webp":
		err = nativewebp.Encode(writer, decoded, &nativewebp.Options{CompressionLevel: nativewebp.BestSpeed})
	default:
		err = fmt.Errorf("unsupported output image encoding %q", targetMIME)
	}
	if err != nil {
		return nil, fmt.Errorf("encode image: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if _, err = output.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	keepOutput = true
	return output, nil
}

type temporaryImage struct{ *os.File }

func newTemporaryImage() (*temporaryImage, error) {
	file, err := os.CreateTemp("", "media2api-image-*")
	if err != nil {
		return nil, err
	}
	return &temporaryImage{File: file}, nil
}

func (file *temporaryImage) Close() error {
	return errors.Join(file.File.Close(), os.Remove(file.Name()))
}

type imageEncodingWriter struct {
	ctx       context.Context
	writer    io.Writer
	remaining int64
}

func (writer *imageEncodingWriter) Write(data []byte) (int, error) {
	if err := writer.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(data)) > writer.remaining {
		return 0, ErrObjectTooLarge
	}
	count, err := writer.writer.Write(data)
	writer.remaining -= int64(count)
	return count, err
}
