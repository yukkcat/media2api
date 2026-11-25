// Package requestjson shares raw JSON contract validation with offline previews.
package requestjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/getkin/kin-openapi/openapi3"
)

// Validate checks the original JSON against the same generated schema used by
// HTTP admission, before Go pointer fields can turn explicit null into omission.
func Validate(raw []byte, schema *openapi3.Schema) error {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	return schema.VisitJSON(value)
}
