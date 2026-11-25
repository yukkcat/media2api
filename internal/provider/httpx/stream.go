package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/yukkcat/media2api/internal/provider"
)

// DoStream parses and delivers each SSE frame while the remote response is
// arriving. Do still retains the bounded response for final durable decoding.
func (client *Client) DoStream(ctx context.Context, request Request, onEvent func(context.Context, provider.StreamEvent) error) (Exchange, error) {
	request.OnEvent = onEvent
	return client.Do(ctx, request)
}

func readStream(ctx context.Context, reader io.Reader, maximum int64, onEvent func(context.Context, provider.StreamEvent) error) ([]byte, error) {
	var body bytes.Buffer
	scanner := bufio.NewScanner(io.TeeReader(io.LimitReader(reader, maximum+1), &body))
	scanner.Buffer(make([]byte, 4096), int(maximum)+1)
	var name string
	var data []string
	flush := func() error {
		if len(data) == 0 {
			name = ""
			return nil
		}
		payload := strings.Join(data, "\n")
		event := provider.StreamEvent{Event: name, Data: json.RawMessage(payload)}
		name, data = "", nil
		if payload == "[DONE]" {
			return nil
		}
		if !json.Valid(event.Data) {
			return fmt.Errorf("invalid provider SSE JSON")
		}
		return onEvent(ctx, event)
	}
	for scanner.Scan() {
		if int64(body.Len()) > maximum {
			return nil, ErrResponseTooLarge
		}
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			name = strings.TrimPrefix(strings.TrimPrefix(line, "event:"), " ")
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if int64(body.Len()) > maximum {
		return nil, ErrResponseTooLarge
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}
