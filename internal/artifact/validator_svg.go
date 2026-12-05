package artifact

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// SVGMediaType is the canonical MIME type for verified vector image outputs.
	// Input reference image validation remains raster-only via CanonicalImageMediaType.
	SVGMediaType = "image/svg+xml"

	// SVGContentSecurityPolicy isolates SVG documents when opened directly in a browser.
	SVGContentSecurityPolicy = "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox"

	maxSVGBytes       int64 = 8 << 20
	defaultSVGDim           = 1024
	outputSniffPrefix       = 512
)

// CanonicalOutputImageMediaType normalizes supported output image MIME types,
// including raster formats (PNG, JPEG, GIF, WebP) and vector SVG (image/svg+xml).
func CanonicalOutputImageMediaType(value string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(value))
	if err != nil {
		return "", fmt.Errorf("parse image media type: %w", err)
	}
	if strings.EqualFold(mediaType, SVGMediaType) {
		return SVGMediaType, nil
	}
	return CanonicalImageMediaType(value)
}

// DetectOutputImageMediaType sniffs a byte prefix for raster image headers or
// a well-formed UTF-8 <svg> root prefix.
func DetectOutputImageMediaType(prefix []byte) (string, error) {
	if detected, err := CanonicalImageMediaType(http.DetectContentType(prefix)); err == nil {
		return detected, nil
	}
	if looksLikeSVGPrefix(prefix) {
		return SVGMediaType, nil
	}
	return "", fmt.Errorf("image media type %q is not supported", http.DetectContentType(prefix))
}

func looksLikeSVGPrefix(prefix []byte) bool {
	if len(prefix) == 0 || bytes.IndexByte(prefix, 0) >= 0 {
		return false
	}
	trimmed := trimIncompleteUTF8Suffix(prefix)
	if len(trimmed) == 0 || !utf8.Valid(trimmed) {
		return false
	}
	text := string(trimmed)
	text = strings.TrimPrefix(text, "\uFEFF")
	for {
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		switch {
		case strings.HasPrefix(text, "<?xml"):
			end := strings.Index(text, "?>")
			if end < 0 {
				return false
			}
			text = text[end+2:]
		case strings.HasPrefix(text, "<!--"):
			end := strings.Index(text, "-->")
			if end < 0 {
				return false
			}
			text = text[end+3:]
		default:
			if len(text) < 4 || !strings.EqualFold(text[:4], "<svg") {
				return false
			}
			if len(text) == 4 {
				return true
			}
			next := text[4]
			return next == '>' || next == '/' || next == ' ' || next == '\t' || next == '\r' || next == '\n'
		}
	}
}

func trimIncompleteUTF8Suffix(data []byte) []byte {
	for i := 0; i < utf8.UTFMax && len(data) > 0; i++ {
		r, size := utf8.DecodeLastRune(data)
		if r != utf8.RuneError || size != 1 {
			return data
		}
		// Check whether the trailing bytes could be a truncated multi-byte sequence.
		if data[len(data)-1] < 0x80 {
			return data
		}
		data = data[:len(data)-1]
	}
	return data
}

func (validator *ImageValidator) validateSVG(ctx context.Context, reader io.Reader, sizeBytes int64) (VerifiedMetadata, error) {
	limit := maxSVGBytes
	if sizeBytes > 0 && sizeBytes < limit {
		limit = sizeBytes
	}
	if sizeBytes > maxSVGBytes {
		return VerifiedMetadata{}, fmt.Errorf("SVG output exceeds %d byte policy limit", maxSVGBytes)
	}
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return VerifiedMetadata{}, fmt.Errorf("read SVG document: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return VerifiedMetadata{}, err
	}
	if len(data) == 0 {
		return VerifiedMetadata{}, errors.New("SVG document is empty")
	}
	if int64(len(data)) > maxSVGBytes {
		return VerifiedMetadata{}, fmt.Errorf("SVG output exceeds %d byte policy limit", maxSVGBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return VerifiedMetadata{}, errors.New("SVG document must be valid UTF-8 without NUL bytes")
	}
	clean := bytes.TrimPrefix(data, []byte("\uFEFF"))
	decoder := xml.NewDecoder(bytes.NewReader(clean))
	decoder.Strict = true

	depth := 0
	seenRoot := false
	rootClosed := false
	width, height := 0, 0

	for {
		if err := ctx.Err(); err != nil {
			return VerifiedMetadata{}, err
		}
		token, tokenErr := decoder.Token()
		if errors.Is(tokenErr, io.EOF) {
			break
		}
		if tokenErr != nil {
			return VerifiedMetadata{}, fmt.Errorf("decode image metadata: invalid SVG XML: %w", tokenErr)
		}
		switch element := token.(type) {
		case xml.Directive:
			return VerifiedMetadata{}, errors.New("SVG directives such as DOCTYPE and ENTITY are forbidden")
		case xml.ProcInst:
			if !strings.EqualFold(element.Target, "xml") {
				return VerifiedMetadata{}, fmt.Errorf("SVG processing instruction %q is forbidden", element.Target)
			}
		case xml.StartElement:
			if rootClosed {
				return VerifiedMetadata{}, errors.New("SVG document contains multiple root elements")
			}
			local := strings.ToLower(strings.TrimSpace(element.Name.Local))
			if depth == 0 {
				if local != "svg" {
					return VerifiedMetadata{}, fmt.Errorf("SVG root element must be <svg>, got <%s>", element.Name.Local)
				}
				if element.Name.Space != "" && element.Name.Space != "http://www.w3.org/2000/svg" {
					return VerifiedMetadata{}, fmt.Errorf("SVG root namespace %q is invalid", element.Name.Space)
				}
				seenRoot = true
				width, height = extractSVGDimensions(element.Attr)
			}
			if forbiddenSVGElement(local) {
				return VerifiedMetadata{}, fmt.Errorf("SVG element <%s> is forbidden by security policy", element.Name.Local)
			}
			if err := validateSVGAttributes(element.Attr); err != nil {
				return VerifiedMetadata{}, err
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 && seenRoot {
				rootClosed = true
			}
		case xml.CharData:
			if (!seenRoot || rootClosed) && len(bytes.TrimSpace(element)) > 0 {
				return VerifiedMetadata{}, errors.New("SVG document contains text outside root <svg>")
			}
		}
	}
	if !seenRoot || !rootClosed || depth != 0 {
		return VerifiedMetadata{}, errors.New("decode image metadata: incomplete SVG document")
	}
	if width < 1 || height < 1 {
		width, height = defaultSVGDim, defaultSVGDim
	}
	if width > validator.maxDimension || height > validator.maxDimension || int64(width)*int64(height) > validator.maxPixels {
		return VerifiedMetadata{}, fmt.Errorf("image dimensions %dx%d exceed policy", width, height)
	}
	return VerifiedMetadata{MediaType: SVGMediaType, Width: width, Height: height}, nil
}

func forbiddenSVGElement(local string) bool {
	switch local {
	case "script", "foreignobject", "iframe", "frame", "frameset", "object", "embed", "applet", "audio", "video", "portal", "meta", "link", "base":
		return true
	default:
		return false
	}
}

func validateSVGAttributes(attrs []xml.Attr) error {
	for _, attr := range attrs {
		local := strings.ToLower(strings.TrimSpace(attr.Name.Local))
		if strings.HasPrefix(local, "on") {
			return fmt.Errorf("SVG event handler attribute %q is forbidden", attr.Name.Local)
		}
		value := strings.TrimSpace(attr.Value)
		switch local {
		case "href", "src", "action", "formaction", "xlink:href":
			if err := validateSVGReferenceValue(attr.Name.Local, value); err != nil {
				return err
			}
		case "style":
			if err := validateSVGStyleValue(value); err != nil {
				return err
			}
		default:
			if strings.Contains(strings.ToLower(value), "javascript:") || strings.Contains(strings.ToLower(value), "vbscript:") {
				return fmt.Errorf("SVG attribute %q contains a forbidden script URI", attr.Name.Local)
			}
			if strings.Contains(strings.ToLower(value), "url(") {
				if err := validateSVGStyleValue(value); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateSVGReferenceValue(attrName, value string) error {
	if value == "" || strings.HasPrefix(value, "#") {
		return nil
	}
	lower := strings.ToLower(stripASCIICntrlAndSpaces(value))
	if strings.HasPrefix(lower, "data:image/png;base64,") ||
		strings.HasPrefix(lower, "data:image/jpeg;base64,") ||
		strings.HasPrefix(lower, "data:image/webp;base64,") ||
		strings.HasPrefix(lower, "data:image/gif;base64,") {
		return nil
	}
	return fmt.Errorf("SVG attribute %q contains forbidden external or non-raster URI", attrName)
}

func validateSVGStyleValue(style string) error {
	lower := strings.ToLower(stripASCIICntrlAndSpaces(style))
	if strings.Contains(lower, "javascript:") || strings.Contains(lower, "vbscript:") || strings.Contains(lower, "@import") || strings.Contains(lower, "expression(") {
		return errors.New("SVG style contains forbidden script or import directive")
	}
	remaining := lower
	for {
		idx := strings.Index(remaining, "url(")
		if idx < 0 {
			return nil
		}
		remaining = remaining[idx+4:]
		end := strings.IndexByte(remaining, ')')
		if end < 0 {
			return errors.New("SVG style contains unclosed url() reference")
		}
		target := strings.Trim(remaining[:end], `"'`)
		if target != "" && !strings.HasPrefix(target, "#") {
			return errors.New("SVG style url() may only reference local #fragment identifiers")
		}
		remaining = remaining[end+1:]
	}
}

func stripASCIICntrlAndSpaces(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		if r <= 0x20 || r == 0x7f {
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func extractSVGDimensions(attrs []xml.Attr) (int, int) {
	var rawWidth, rawHeight, rawViewBox string
	for _, attr := range attrs {
		if attr.Name.Space != "" && attr.Name.Space != "http://www.w3.org/2000/svg" {
			continue
		}
		switch attr.Name.Local {
		case "width":
			rawWidth = attr.Value
		case "height":
			rawHeight = attr.Value
		case "viewBox":
			rawViewBox = attr.Value
		}
	}
	w, wOK := parseSVGLength(rawWidth)
	h, hOK := parseSVGLength(rawHeight)
	if wOK && hOK {
		return w, h
	}
	vw, vh, vbOK := parseSVGViewBox(rawViewBox)
	if vbOK {
		if !wOK {
			w = vw
		}
		if !hOK {
			h = vh
		}
		return w, h
	}
	return defaultSVGDim, defaultSVGDim
}

func parseSVGLength(raw string) (int, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	scale := 1.0
	for _, unit := range []struct {
		suffix string
		factor float64
	}{
		{"px", 1.0},
		{"pt", 96.0 / 72.0},
		{"pc", 16.0},
		{"in", 96.0},
		{"cm", 96.0 / 2.54},
		{"mm", 96.0 / 25.4},
	} {
		if strings.HasSuffix(s, unit.suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, unit.suffix))
			scale = unit.factor
			break
		}
	}
	val, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, false
	}
	pixels := math.Round(val * scale)
	if pixels < 1 || pixels > 1e8 {
		return 0, false
	}
	return int(pixels), true
}

func parseSVGViewBox(raw string) (int, int, bool) {
	replaced := strings.ReplaceAll(raw, ",", " ")
	fields := strings.Fields(replaced)
	if len(fields) != 4 {
		return 0, 0, false
	}
	wVal, errW := strconv.ParseFloat(fields[2], 64)
	hVal, errH := strconv.ParseFloat(fields[3], 64)
	if errW != nil || errH != nil || math.IsNaN(wVal) || math.IsNaN(hVal) || math.IsInf(wVal, 0) || math.IsInf(hVal, 0) || wVal <= 0 || hVal <= 0 {
		return 0, 0, false
	}
	w := int(math.Round(wVal))
	h := int(math.Round(hVal))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w > 1e8 || h > 1e8 {
		return 0, 0, false
	}
	return w, h, true
}
