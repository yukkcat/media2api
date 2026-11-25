package custom

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// Request mapping uses bounded ordered loops and concatenation. Optional
// references omit absence only; explicit null, zero and false still reach the validator.
func compileImageRequest(mapping RequestMapping) (*valueNode, error) {
	if len(mapping.ImageContract) == 0 {
		return nil, nil
	}
	node, err := compileValue(mapping.ImageContract)
	if err != nil {
		return nil, err
	}
	var check func(*valueNode, bool) error
	check = func(n *valueNode, inLoop bool) error {
		switch n.kind {
		case valueRef, valueEnum:
			if strings.HasPrefix(n.ref, "input.") {
				return validatePath(strings.TrimPrefix(n.ref, "input."))
			}
			if inLoop {
				if n.ref == "item" {
					return nil
				}
				if strings.HasPrefix(n.ref, "item.") {
					return validatePath(strings.TrimPrefix(n.ref, "item."))
				}
			}
			return fmt.Errorf("image request references require input.* or a scoped item")
		case valueObject:
			for _, child := range n.object {
				if err := check(child, inLoop); err != nil {
					return err
				}
			}
		case valueArray, valueConcat:
			for _, child := range n.array {
				if err := check(child, inLoop); err != nil {
					return err
				}
			}
		case valueForEach:
			if inLoop || n.forEach == nil || !strings.HasPrefix(n.forEach.path, "input.") {
				return fmt.Errorf("image request loops require input.* and cannot nest")
			}
			if err := validatePath(strings.TrimPrefix(n.forEach.path, "input.")); err != nil {
				return err
			}
			return check(n.forEach.item, true)
		case valueMissingOptional:
			if n.optional == nil || (n.optional.kind != valueRef && n.optional.kind != valueEnum) {
				return fmt.Errorf("$omit_if_missing requires a direct reference or enum")
			}
			return check(n.optional, inLoop)
		case valueLiteral:
		default:
			return fmt.Errorf("unsupported image request mapping control")
		}
		return nil
	}
	if err := check(node, false); err != nil {
		return nil, err
	}
	return node, nil
}

func (template *Template) mapImageRequest(body map[string]any, budget *renderBudget) (media.Request, error) {
	value, include, err := template.imageRequest.eval(&renderContext{inbound: body, budget: budget})
	if err != nil {
		return media.Request{}, err
	}
	if !include {
		return media.Request{}, fmt.Errorf("image mapping produced no request")
	}
	value, err = normalizeImageContractValue(value)
	if err != nil {
		return media.Request{}, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return media.Request{}, err
	}
	maxBytes := ic.MaxDocumentBytes
	if budget != nil {
		maxBytes = budget.maxBytes
		if len(raw) > maxBytes {
			return media.Request{}, errRenderBytes
		}
	}
	contract, err := media.DecodeImageRequestBounded(raw, maxBytes)
	if err != nil {
		return media.Request{}, err
	}
	if contract.Kind != string(template.definition.Request.Kind) || contract.Operation != string(template.definition.Request.Operation) {
		return media.Request{}, fmt.Errorf("image contract differs from template kind or operation")
	}
	return media.RequestFromImageContract(contract)
}

func templateImageSemantics(root *valueNode, request media.Request) media.ImageSemantics {
	// A literal auto count does not expose a quantity control. A whole
	// contract/output supplied by reference is bounded by the decoded request.
	output := root.object["output"]
	if output == nil || output.kind != valueObject {
		return request.DownstreamImageSemantics("CUSTOM_CLIENT")
	}
	var s media.ImageSemantics
	if n := output.object["count"]; n != nil {
		s.Count = imageNodeReadsInput(n) && request.ImageContract.Output.Count.Mode != "at_most"
	}
	n := output.object["media_type"]
	if n == nil {
		return s
	}
	if n.optional != nil {
		n = n.optional
	}
	switch n.kind {
	case valueRef:
		s.Formats = media.RasterFormats
	case valueEnum:
		for _, mime := range []string{"image/jpeg", "image/png", "image/webp"} {
			if n.enum.CanProduceString(mime) {
				s.Formats |= media.FormatForMIME(mime)
			}
		}
	}
	return s
}

func imageNodeReadsInput(n *valueNode) bool {
	if n == nil {
		return false
	}
	if strings.HasPrefix(n.ref, "input.") || imageNodeReadsInput(n.optional) {
		return true
	}
	for _, child := range n.object {
		if imageNodeReadsInput(child) {
			return true
		}
	}
	return false
}

// normalizeImageContractValue accepts the compact geometry vocabulary used by
// vendor APIs while keeping the frozen contract itself strict. Templates can
// map aspect_ratio/image_size (or a single size string) directly into the
// output.geometry object; this step expands those aliases before schema and
// semantic validation. It deliberately rejects contradictory declarations so
// a template cannot silently choose one of two caller values.
func normalizeImageContractValue(value any) (any, error) {
	root, ok := value.(map[string]any)
	if !ok {
		return value, nil
	}
	rawOutput, exists := root["output"]
	if !exists {
		return value, nil
	}
	output, ok := rawOutput.(map[string]any)
	if !ok {
		return value, nil // the contract decoder reports the structural error
	}
	rawGeometry, exists := output["geometry"]
	if !exists {
		return value, nil
	}
	geometry, err := normalizeImageGeometry(rawGeometry)
	if err != nil {
		return nil, err
	}
	output["geometry"] = geometry
	return value, nil
}

func normalizeImageGeometry(value any) (map[string]any, error) {
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("image geometry string cannot be blank")
		}
		if strings.Contains(text, ":") {
			return normalizeImageGeometry(map[string]any{"aspect_ratio": text})
		}
		return normalizeImageGeometry(map[string]any{"size": text})
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, nil // preserve the value for the strict contract decoder
	}

	// A JSON object produced by a template is private to this mapping call, so
	// copying it is unnecessary. The decoder below remains the authority for
	// unknown keys and malformed structured fields.
	mode, hasMode := object["mode"]
	modeText, modeIsText := mode.(string)
	if hasMode && modeIsText && strings.EqualFold(strings.TrimSpace(modeText), "auto") && hasGeometryConstraint(object) {
		return nil, fmt.Errorf("image geometry mode auto cannot be combined with geometry constraints")
	}

	if rawAspect, exists := object["aspect_ratio"]; exists {
		if aspect, ok := rawAspect.(string); ok {
			canonical, err := normalizeImageRatio(aspect)
			if err != nil {
				return nil, err
			}
			if err := mergeImageProfile(object, "ratio_label", canonical, "aspect_ratio"); err != nil {
				return nil, err
			}
			object["ratio_label"] = imageGeometryProfile(canonical)
			delete(object, "aspect_ratio")
		}
	}

	resolution, resolutionSet, err := imageGeometryResolution(object)
	if err != nil {
		return nil, err
	}
	if resolutionSet {
		object["resolution"] = imageGeometryProfile(resolution)
		delete(object, "image_size")
	}

	if rawSize, exists := object["size"]; exists {
		size, ok := rawSize.(string)
		if !ok {
			return nil, fmt.Errorf("image geometry size must be a string such as 1536x1024")
		}
		pixels, err := parseImageSize(size)
		if err != nil {
			return nil, err
		}
		approximate, err := ic.ApproximateGeometry(pixels)
		if err != nil {
			return nil, err
		}
		if err := mergeImageApproximation(object, pixels, approximate); err != nil {
			return nil, err
		}
		delete(object, "size")
	}

	if hasShorthandGeometry(object) && (!hasMode || !modeIsText || strings.TrimSpace(modeText) == "") {
		object["mode"] = "constrained"
	}
	return object, nil
}

func hasGeometryConstraint(object map[string]any) bool {
	for _, key := range []string{"size", "pixels", "original_pixels", "aspect_ratio", "ratio_label", "image_size", "resolution"} {
		if _, exists := object[key]; exists {
			return true
		}
	}
	return false
}

func hasShorthandGeometry(object map[string]any) bool {
	for _, key := range []string{"size", "aspect_ratio", "image_size", "resolution", "pixels", "original_pixels", "ratio_label"} {
		if _, exists := object[key]; exists {
			return true
		}
	}
	return false
}

func imageGeometryProfile(value string) map[string]any {
	return map[string]any{
		"profile": ic.GeometryProfileValue(value).Profile,
		"version": ic.GeometryProfileValue(value).Version,
		"value":   value,
	}
}

func normalizeImageRatio(value string) (string, error) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) != 2 {
		return "", fmt.Errorf("image geometry aspect_ratio must use width:height")
	}
	width, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || width <= 0 {
		return "", fmt.Errorf("image geometry aspect_ratio width must be a positive integer")
	}
	height, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || height <= 0 {
		return "", fmt.Errorf("image geometry aspect_ratio height must be a positive integer")
	}
	common := imageGeometryGCD(width, height)
	return fmt.Sprintf("%d:%d", width/common, height/common), nil
}

func imageGeometryGCD(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

func imageGeometryResolution(object map[string]any) (string, bool, error) {
	var values []string
	if raw, exists := object["image_size"]; exists {
		text, ok := raw.(string)
		if !ok {
			return "", false, fmt.Errorf("image geometry image_size must be a string")
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return "", false, fmt.Errorf("image geometry image_size cannot be blank")
		}
		values = append(values, text)
	}
	if raw, exists := object["resolution"]; exists {
		if text, ok := raw.(string); ok {
			text = strings.TrimSpace(text)
			if text == "" {
				return "", false, fmt.Errorf("image geometry resolution cannot be blank")
			}
			values = append(values, text)
		}
	}
	if len(values) == 0 {
		return "", false, nil
	}
	for _, value := range values[1:] {
		if value != values[0] {
			return "", false, fmt.Errorf("image geometry image_size and resolution disagree")
		}
	}
	if raw, exists := object["resolution"]; exists {
		if _, shorthand := raw.(string); !shorthand {
			if err := mergeImageProfile(object, "resolution", values[0], "image_size"); err != nil {
				return "", false, err
			}
		}
	}
	return values[0], true, nil
}

func mergeImageProfile(object map[string]any, key, expected, source string) error {
	raw, exists := object[key]
	if !exists {
		return nil
	}
	profile, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("image geometry %s must be a profile value", key)
	}
	for field := range profile {
		if field != "profile" && field != "version" && field != "value" {
			return fmt.Errorf("image geometry %s contains an unknown field", key)
		}
	}
	value, ok := profile["value"].(string)
	if !ok || strings.TrimSpace(value) != expected {
		return fmt.Errorf("image geometry %s conflicts with %s", key, source)
	}
	return nil
}

func parseImageSize(value string) (ic.Pixels, error) {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "*", "x")
	value = strings.ReplaceAll(value, "X", "x")
	parts := strings.Split(value, "x")
	if len(parts) != 2 {
		return ic.Pixels{}, fmt.Errorf("image geometry size must use widthxheight")
	}
	width, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	if err != nil || width <= 0 {
		return ic.Pixels{}, fmt.Errorf("image geometry size width must be a positive integer")
	}
	height, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil || height <= 0 {
		return ic.Pixels{}, fmt.Errorf("image geometry size height must be a positive integer")
	}
	if width > 2147483647 || height > 2147483647 {
		return ic.Pixels{}, fmt.Errorf("image geometry size dimensions exceed the 32-bit limit")
	}
	return ic.Pixels{Width: width, Height: height}, nil
}

func mergeImageApproximation(object map[string]any, pixels ic.Pixels, approximate *ic.Geometry) error {
	for _, key := range []string{"pixels", "original_pixels"} {
		if raw, exists := object[key]; exists {
			current, err := parseImagePixelsObject(raw, key)
			if err != nil {
				return err
			}
			if current != pixels {
				return fmt.Errorf("image geometry %s conflicts with size", key)
			}
			// size is the source-size shorthand. Normalize an equivalent exact
			// pixels declaration to original_pixels so the IR does not contain
			// mutually exclusive exact and approximate geometry fields.
			delete(object, key)
		}
	}
	if raw, exists := object["aspect_ratio"]; exists {
		if ratio, ok := raw.(map[string]any); ok {
			current, err := parseImageRatioObject(ratio)
			if err != nil {
				return err
			}
			if current.Width*pixels.Height != current.Height*pixels.Width {
				return fmt.Errorf("image geometry aspect_ratio conflicts with size")
			}
			delete(object, "aspect_ratio")
		}
	}
	if err := mergeImageProfile(object, "ratio_label", approximate.RatioLabel.Value, "size"); err != nil {
		return err
	}
	if err := mergeImageProfile(object, "resolution", approximate.Resolution.Value, "size"); err != nil {
		return err
	}
	object["original_pixels"] = map[string]any{"width": pixels.Width, "height": pixels.Height}
	object["ratio_label"] = imageGeometryProfile(approximate.RatioLabel.Value)
	object["resolution"] = imageGeometryProfile(approximate.Resolution.Value)
	if _, exists := object["mode"]; !exists {
		object["mode"] = "constrained"
	}
	return nil
}

func parseImagePixelsObject(value any, path string) (ic.Pixels, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return ic.Pixels{}, fmt.Errorf("image geometry %s must be an object", path)
	}
	for field := range object {
		if field != "width" && field != "height" {
			return ic.Pixels{}, fmt.Errorf("image geometry %s contains an unknown field", path)
		}
	}
	width, err := imageInteger(object["width"])
	if err != nil {
		return ic.Pixels{}, fmt.Errorf("image geometry %s.width is invalid", path)
	}
	height, err := imageInteger(object["height"])
	if err != nil {
		return ic.Pixels{}, fmt.Errorf("image geometry %s.height is invalid", path)
	}
	return ic.Pixels{Width: width, Height: height}, nil
}

func parseImageRatioObject(value map[string]any) (ic.Ratio, error) {
	for field := range value {
		if field != "width" && field != "height" {
			return ic.Ratio{}, fmt.Errorf("image geometry aspect_ratio contains an unknown field")
		}
	}
	width, err := imageInteger(value["width"])
	if err != nil {
		return ic.Ratio{}, fmt.Errorf("image geometry aspect_ratio.width is invalid")
	}
	height, err := imageInteger(value["height"])
	if err != nil {
		return ic.Ratio{}, fmt.Errorf("image geometry aspect_ratio.height is invalid")
	}
	return ic.Ratio{Width: width, Height: height}, nil
}

func imageInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, err
		}
		return parsed, nil
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed < 0 || typed > math.MaxInt64 || typed != math.Trunc(typed) {
			return 0, fmt.Errorf("not an integer")
		}
		return int64(typed), nil
	default:
		return 0, fmt.Errorf("not an integer")
	}
}
