package geminiin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
)

type liveGeminiResponse struct {
	adapter     *Adapter
	ctx         context.Context
	principal   intake.AuthenticatedClient
	jobID       string
	sse         bool
	reservation *nativebridge.Reservation
}

func (response liveGeminiResponse) VisitGenerateContentResponse(writer http.ResponseWriter) error {
	defer response.reservation.Release()
	writer.Header().Set("X-Media2API-Job-ID", response.jobID)
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("X-Accel-Buffering", "no")
	if response.sse {
		writer.Header().Set("Content-Type", "text/event-stream")
	} else {
		writer.Header().Set("Content-Type", "application/json")
	}
	writer.WriteHeader(http.StatusOK)
	if !response.sse {
		if _, err := writer.Write([]byte("[")); err != nil {
			return err
		}
	}
	flush := func() error {
		err := http.NewResponseController(writer).Flush()
		if errors.Is(err, http.ErrNotSupported) {
			return nil
		}
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	written := 0
	emit := func(data []byte) error {
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err != nil {
			return err
		}
		if response.sse {
			if _, err := fmt.Fprintf(writer, "data: %s\n\n", compact.Bytes()); err != nil {
				return err
			}
		} else {
			if written != 0 {
				if _, err := writer.Write([]byte(",")); err != nil {
					return err
				}
			}
			if _, err := writer.Write(compact.Bytes()); err != nil {
				return err
			}
		}
		written++
		return flush()
	}
	finish := func() error {
		if !response.sse {
			_, err := writer.Write([]byte("]"))
			return err
		}
		return nil
	}
	fail := func(code int, message, status string) error {
		data, _ := json.Marshal(googleError(code, message, status))
		if err := emit(data); err != nil {
			return err
		}
		return finish()
	}
	var delivered [][32]byte
	current, err := response.reservation.WaitStream(response.ctx, response.principal, clientProtocolIdentity(), response.jobID, func(event provider.StreamEvent) error {
		var compact bytes.Buffer
		if err := json.Compact(&compact, event.Data); err != nil {
			return err
		}
		if err := emit(compact.Bytes()); err != nil {
			return err
		}
		delivered = append(delivered, streamChunkDigest(compact.Bytes()))
		return nil
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if errors.Is(err, nativebridge.ErrTimeout) {
			return fail(504, "Native wait timed out; the Job continues. Repeating this request creates a new Job.", "DEADLINE_EXCEEDED")
		}
		return fail(503, "Native response is temporarily unavailable; the accepted Job continues.", "UNAVAILABLE")
	}
	if current.Snapshot.Status != job.StatusSucceeded {
		message := "Media execution did not complete successfully"
		if current.Error != nil && current.Error.Message != "" {
			message = current.Error.Message
		}
		return fail(502, message, "UNAVAILABLE")
	}
	artifacts, err := response.adapter.controller.ListArtifacts(response.reservation.ProjectionContext(response.ctx), response.principal, clientProtocolIdentity(), response.jobID, jobcontrol.ProjectionBase64)
	if err != nil {
		return fail(503, "Completed image projection is temporarily unavailable", "UNAVAILABLE")
	}
	defer artifacts.Release()
	var chunks []json.RawMessage
	if current.Result != nil && current.Result.NativeResponse != nil {
		body, err := restoreNativeResponse(current.Result.NativeResponse, artifacts.Artifacts)
		if err != nil || json.Unmarshal(body, &chunks) != nil {
			return fail(503, "Completed native stream is invalid", "UNAVAILABLE")
		}
	} else {
		body, err := renderContent(current, artifacts.Artifacts)
		if err != nil {
			return fail(503, "Completed image projection is invalid", "UNAVAILABLE")
		}
		encoded, _ := json.Marshal(body)
		chunks = []json.RawMessage{encoded}
	}
	if len(delivered) > len(chunks) {
		return fail(503, "Native stream could not be reconciled with its durable result", "UNAVAILABLE")
	}
	for index, chunk := range chunks {
		if index < len(delivered) {
			var compact bytes.Buffer
			if err := json.Compact(&compact, chunk); err != nil {
				return err
			}
			// The worker publishes a contiguous prefix; stop on corruption or
			// cache loss rather than replaying or silently omitting content.
			if streamChunkDigest(compact.Bytes()) != delivered[index] {
				return fail(503, "Native stream could not be reconciled with its durable result", "UNAVAILABLE")
			}
			continue
		}
		if err := emit(chunk); err != nil {
			return err
		}
	}
	return finish()
}

func streamChunkDigest(data []byte) [32]byte {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	_ = decoder.Decode(&value)
	canonical, _ := json.Marshal(normalizeStreamNumbers(value))
	return sha256.Sum256(canonical)
}

// PostgreSQL JSONB may rewrite 1e-3 as 0.001. Compare the exact numeric value
// without a float64 round trip when reconciling a live chunk with storage.
func normalizeStreamNumbers(value any) any {
	switch node := value.(type) {
	case []any:
		for index, child := range node {
			node[index] = normalizeStreamNumbers(child)
		}
	case map[string]any:
		for key, child := range node {
			node[key] = normalizeStreamNumbers(child)
		}
	case json.Number:
		text := strings.ToLower(node.String())
		sign := ""
		if strings.HasPrefix(text, "-") {
			sign, text = "-", text[1:]
		}
		mantissa, exponentText, _ := strings.Cut(text, "e")
		exponent := new(big.Int)
		if exponentText != "" {
			if _, ok := exponent.SetString(exponentText, 10); !ok {
				return node
			}
		}
		whole, fraction, _ := strings.Cut(mantissa, ".")
		digits := strings.TrimLeft(whole+fraction, "0")
		if digits == "" {
			return json.Number("0")
		}
		coefficient := strings.TrimRight(digits, "0")
		exponent.Add(exponent, big.NewInt(int64(len(digits)-len(coefficient)-len(fraction))))
		return json.Number(sign + coefficient + "e" + exponent.String())
	}
	return value
}
