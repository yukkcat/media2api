package controlplane

import (
	"bytes"
	"encoding/json"
	"regexp"
	"unicode/utf8"

	"github.com/yukkcat/media2api/sdk/imagecontract"
)

const maxUsageContractBody = 65536

var (
	usageEncodedBytes = regexp.MustCompile(`[A-Za-z0-9+/]{128,}={0,2}`)
	usageContractURL  = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"']+`)
)

// The typed projection only admits core image fields. Extension values and
// opaque provider references are deliberately hidden: their schemas can carry
// native payloads, credentials or signed URLs under arbitrary field names.
// Reading the persisted contract must never re-run a codec or infer a result.
func projectUsageContract(raw []byte, result bool) *UsageContractDocument {
	if len(raw) == 0 || len(raw) > imagecontract.MaxDocumentBytes {
		return nil
	}
	var projected any
	if result {
		var contract imagecontract.Result
		if json.Unmarshal(raw, &contract) != nil || contract.Kind != "image" || contract.SchemaVersion != imagecontract.ResultVersion {
			return nil
		}
		projected = contract
	} else {
		var contract imagecontract.Request
		if json.Unmarshal(raw, &contract) != nil || contract.Kind != "image" || contract.SchemaVersion != imagecontract.RequestVersion {
			return nil
		}
		projected = contract
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		return nil
	}
	var document any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if decoder.Decode(&document) != nil {
		return nil
	}
	body, err := json.MarshalIndent(redactUsageContract(document), "", "  ")
	if err != nil {
		return nil
	}
	truncated := len(body) > maxUsageContractBody
	if truncated {
		body = body[:maxUsageContractBody-len("\n…")]
		for !utf8.Valid(body) {
			body = body[:len(body)-1]
		}
		body = append(body, "\n…"...)
	}
	return &UsageContractDocument{Body: string(body), Truncated: truncated}
}

func redactUsageContract(value any) any {
	switch item := value.(type) {
	case []any:
		for index := range item {
			item[index] = redactUsageContract(item[index])
		}
	case map[string]any:
		// All extension payloads are opaque. Keep their namespace/version so
		// operators can see which extension participated in the real request.
		_, extension := item["namespace"]
		for key, child := range item {
			if (extension && key == "value") || key == "reference" || key == "scope_id" {
				item[key] = "[redacted]"
				continue
			}
			item[key] = redactUsageContract(child)
		}
	case string:
		redacted := usageContractURL.ReplaceAllString(safeUsageText(item, imagecontract.MaxDocumentBytes), "[redacted]")
		return usageEncodedBytes.ReplaceAllString(redacted, "[redacted]")
	}
	return value
}
