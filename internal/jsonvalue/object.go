package jsonvalue

import "encoding/json"

// Object preserves each JSON value exactly until a protocol Adapter decides
// how to interpret it. This avoids float64 precision loss in custom options.
type Object map[string]json.RawMessage
