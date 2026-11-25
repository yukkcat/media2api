package custom

import (
	"encoding/json"
	"errors"
)

const maxBoundedRenderSteps = 8192

var (
	errRenderWork  = errors.New("template evaluation exceeds its work budget")
	errRenderBytes = errors.New("template evaluation exceeds its JSON byte budget")
)

// One shared budget follows recursive evaluation. Charging leaves and container
// overhead limits expansion before the final JSON serialization, including
// repeated references and nested output loops. Discarded optional values also
// consume work and bytes because they were evaluated.
type renderBudget struct {
	steps    int
	bytes    int
	maxBytes int
}

func newRenderBudget(maxBytes int) (*renderBudget, error) {
	if maxBytes <= 0 {
		return nil, errors.New("template JSON byte budget must be positive")
	}
	return &renderBudget{steps: maxBoundedRenderSteps, bytes: maxBytes, maxBytes: maxBytes}, nil
}

func (b *renderBudget) step() error {
	if b == nil {
		return nil
	}
	if b.steps == 0 {
		return errRenderWork
	}
	b.steps--
	return nil
}

func (b *renderBudget) consume(count int) error {
	if count > b.bytes {
		return errRenderBytes
	}
	b.bytes -= count
	return nil
}

func (b *renderBudget) account(kind valueKind, value any) error {
	if b == nil {
		return nil
	}
	switch kind {
	case valueOptional:
		return nil // the child already accounts for this value
	case valueObject:
		object := value.(map[string]any)
		size := 2 // braces
		if len(object) > 1 {
			size += len(object) - 1
		}
		for key := range object {
			encoded, err := json.Marshal(key)
			if err != nil {
				return err
			}
			size += len(encoded) + 1 // field name and colon
		}
		return b.consume(size)
	case valueArray, valueForEach, valueConcat:
		array := value.([]any)
		size := 2 // brackets
		if len(array) > 1 {
			size += len(array) - 1
		}
		return b.consume(size)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return b.consume(len(encoded))
	}
}
