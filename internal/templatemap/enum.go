// Package templatemap contains data-only controls shared by image templates.
package templatemap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Enum is immutable after compilation. Cases are literal JSON, never expressions.
type Enum struct {
	ref   string
	raw   json.RawMessage
	cases map[string]json.RawMessage
}

func (e *Enum) Ref() string { return e.ref }

// CanProduceString reports whether a declared case maps to this literal.
func (e *Enum) CanProduceString(value string) bool {
	for _, raw := range e.cases {
		var s string
		if json.Unmarshal(raw, &s) == nil && s == value {
			return true
		}
	}
	return false
}
func (e *Enum) MarshalJSON() ([]byte, error) { return append([]byte(nil), e.raw...), nil }

// CompileEnum charges all case literals against the containing template's budget.
func CompileEnum(value any, depth int, nodes *int) (*Enum, error) {
	d, ok := value.(map[string]any)
	if !ok || len(d) != 2 {
		return nil, fmt.Errorf("$enum requires exactly ref and cases")
	}
	ref, ok := d["ref"].(string)
	if !ok || ref == "" || len(ref) > 512 || strings.ContainsAny(ref, " \t\r\n") {
		return nil, fmt.Errorf("$enum ref is invalid")
	}
	cases, ok := d["cases"].([]any)
	if !ok || len(cases) == 0 || len(cases) > 64 {
		return nil, fmt.Errorf("$enum requires 1 to 64 cases")
	}
	e := &Enum{ref: ref, cases: map[string]json.RawMessage{}}
	for _, entry := range cases {
		c, ok := entry.(map[string]any)
		if !ok || len(c) != 2 {
			return nil, fmt.Errorf("$enum case requires exactly from and to")
		}
		from, hasFrom := c["from"]
		to, hasTo := c["to"]
		if !hasFrom || !hasTo {
			return nil, fmt.Errorf("$enum case requires from and to")
		}
		for _, literal := range []any{from, to} {
			if err := checkLiteral(literal, depth+2, nodes); err != nil {
				return nil, err
			}
		}
		key, err := jsonKey(from)
		if err != nil {
			return nil, err
		}
		if _, found := e.cases[key]; found {
			return nil, fmt.Errorf("$enum has duplicate from values")
		}
		e.cases[key], err = json.Marshal(to)
		if err != nil {
			return nil, err
		}
	}
	e.raw, _ = json.Marshal(d)
	return e, nil
}

func checkLiteral(v any, depth int, nodes *int) error {
	*nodes++
	if depth > 16 || *nodes > 512 {
		return fmt.Errorf("$enum exceeds template depth or node limit")
	}
	switch v := v.(type) {
	case map[string]any:
		if len(v) > 256 {
			return fmt.Errorf("$enum object is too large")
		}
		for _, child := range v {
			if err := checkLiteral(child, depth+1, nodes); err != nil {
				return err
			}
		}
	case []any:
		if len(v) > 64 {
			return fmt.Errorf("$enum array is too large")
		}
		for _, child := range v {
			if err := checkLiteral(child, depth+1, nodes); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Enum) Apply(value any) (any, error) {
	key, err := jsonKey(value)
	if err != nil {
		return nil, err
	}
	raw, found := e.cases[key]
	if !found {
		return nil, fmt.Errorf("$enum has no case for %s (value and profile/version must match)", e.ref)
	}
	return decode(raw)
}

func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func jsonKey(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	v, err = decode(raw)
	if err != nil {
		return "", err
	}
	v, err = normalize(v)
	if err != nil {
		return "", err
	}
	raw, err = json.Marshal(v)
	return string(raw), err
}

// Normalize decimal tokens without float64 or allocating exponent-sized numbers.
func normalize(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		s := string(x)
		sign := ""
		if strings.HasPrefix(s, "-") {
			sign, s = "-", s[1:]
		}
		mantissa, exponent, _ := strings.Cut(strings.ToLower(s), "e")
		exp := 0
		if exponent != "" {
			var err error
			exp, err = strconv.Atoi(exponent)
			if err != nil || exp < -10000 || exp > 10000 {
				return nil, fmt.Errorf("$enum number exponent is out of range")
			}
		}
		if i := strings.IndexByte(mantissa, '.'); i >= 0 {
			exp -= len(mantissa) - i - 1
			mantissa = mantissa[:i] + mantissa[i+1:]
		}
		mantissa = strings.TrimLeft(mantissa, "0")
		if mantissa == "" {
			return json.Number("0"), nil
		}
		trimmed := strings.TrimRight(mantissa, "0")
		exp += len(mantissa) - len(trimmed)
		return json.Number(sign + trimmed + "e" + strconv.Itoa(exp)), nil
	case map[string]any:
		for k, child := range x {
			n, err := normalize(child)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
	case []any:
		for i, child := range x {
			n, err := normalize(child)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
	}
	return v, nil
}
