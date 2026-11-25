package jsonimage

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func (v Vendor) normalizeImageAPIResponse(raw []byte) ([]byte, error) {
	root, err := object(raw, "image response")
	if err != nil {
		return nil, err
	}
	var data []map[string]json.RawMessage
	switch v {
	case Zhipu:
		if status := optionString(root["task_status"]); status != "" {
			if status != "SUCCESS" {
				return nil, fmt.Errorf("Zhipu image task is not complete")
			}
			root["data"] = root["image_result"]
		}
		for _, key := range []string{"task_status", "image_result", "id", "request_id"} {
			delete(root, key)
		}
		return json.Marshal(root)
	case Flux:
		if optionString(root["status"]) != "Ready" {
			return nil, fmt.Errorf("FLUX image is not ready")
		}
		result, err := object(root["result"], "result")
		if err != nil {
			return nil, err
		}
		item := map[string]json.RawMessage{"url": result["sample"]}
		if seed, ok := result["seed"]; ok {
			item["seed"] = seed
		}
		data = append(data, item)
		delete(result, "sample")
		root["result"] = rawValue(result)
		for _, key := range []string{"id", "polling_url", "preview", "details"} {
			delete(root, key)
		}
	case Stability:
		finishReason := optionString(root["finish_reason"])
		if finishReason != "SUCCESS" && finishReason != "CONTENT_FILTERED" {
			return nil, fmt.Errorf("Stability image did not complete")
		}
		data = append(data, map[string]json.RawMessage{"b64_json": root["image"]})
		delete(root, "image")
	case MiniMax:
		base, err := object(root["base_resp"], "base_resp")
		if err != nil || string(base["status_code"]) != "0" {
			return nil, fmt.Errorf("MiniMax rejected image generation")
		}
		result, err := object(root["data"], "data")
		if err != nil {
			return nil, err
		}
		for _, field := range []string{"image_base64", "image_urls"} {
			target := "b64_json"
			if field == "image_urls" {
				target = "url"
			}
			var values []string
			if raw, ok := result[field]; ok && json.Unmarshal(raw, &values) != nil {
				return nil, fmt.Errorf("invalid MiniMax image list")
			}
			for _, value := range values {
				data = append(data, map[string]json.RawMessage{target: rawValue(value)})
			}
			if len(data) > 0 {
				break
			} // One delivery representation, never duplicate images.
		}
	case Hunyuan:
		response, err := object(root["Response"], "Response")
		if err != nil || hasError(response["Error"]) || optionString(response["JobStatusCode"]) != "5" || optionString(response["JobErrorCode"]) != "" {
			return nil, fmt.Errorf("Hunyuan image task did not complete")
		}
		var urls, details, prompts []string
		if json.Unmarshal(response["ResultImage"], &urls) != nil {
			return nil, fmt.Errorf("invalid Hunyuan image list")
		}
		_ = json.Unmarshal(response["ResultDetails"], &details)
		_ = json.Unmarshal(response["RevisedPrompt"], &prompts)
		for i, url := range urls {
			if i < len(details) && details[i] != "Success" {
				return nil, fmt.Errorf("Hunyuan returned a failed image")
			}
			item := map[string]json.RawMessage{"url": rawValue(url)}
			if i < len(prompts) {
				item["revised_prompt"] = rawValue(prompts[i])
			}
			data = append(data, item)
		}
		for _, key := range []string{"ResultImage", "ResultDetails", "RevisedPrompt", "JobId", "JobStatusCode", "JobStatusMsg", "JobErrorCode", "JobErrorMsg"} {
			delete(response, key)
		}
		root = response
	}
	root["data"] = rawValue(data)
	return json.Marshal(root)
}

func (v Vendor) nativeImageAPIResponse(fields map[string]json.RawMessage, data []map[string]json.RawMessage) map[string]json.RawMessage {
	switch v {
	case Zhipu:
		return fields
	case Flux:
		for _, key := range []string{"id", "polling_url", "preview", "details"} {
			delete(fields, key)
		}
		result, _ := object(fields["result"], "result")
		if result == nil {
			result = map[string]json.RawMessage{}
		}
		delete(result, "sample")
		if len(data) > 0 {
			result["sample"] = data[0]["url"]
			if seed, ok := data[0]["seed"]; ok {
				result["seed"] = seed
			}
		}
		fields["result"], fields["status"] = rawValue(result), rawValue("Ready")
	case Stability:
		delete(fields, "image")
		if len(data) > 0 {
			fields["image"] = data[0]["b64_json"]
		}
		// CONTENT_FILTERED is a successful delivery with a provider-applied
		// moderation result. Keep the supplier's terminal reason on a same-
		// protocol response instead of rewriting it to SUCCESS.
		if reason := optionString(fields["finish_reason"]); reason == "" {
			fields["finish_reason"] = rawValue("SUCCESS")
		}
	case MiniMax:
		var urls, encoded []string
		for _, item := range data {
			if url := optionString(item["url"]); url != "" {
				urls = append(urls, url)
			}
			if value := optionString(item["b64_json"]); value != "" {
				encoded = append(encoded, value)
			}
		}
		result := map[string]any{}
		if len(urls) > 0 {
			result["image_urls"] = urls
		}
		if len(encoded) > 0 {
			result["image_base64"] = encoded
		}
		fields["data"] = rawValue(result)
		fields["base_resp"] = rawValue(map[string]any{"status_code": 0, "status_msg": "success"})
		if _, ok := fields["metadata"]; !ok {
			fields["metadata"] = rawValue(map[string]int{"success_count": len(data), "failed_count": 0})
		}
		delete(fields, "created")
		return fields
	case Hunyuan:
		for _, key := range []string{"JobId", "Error", "JobErrorCode", "JobErrorMsg", "ResultImage", "ResultDetails", "RevisedPrompt"} {
			delete(fields, key)
		}
		var urls, prompts, details []string
		for _, item := range data {
			urls = append(urls, optionString(item["url"]))
			prompts = append(prompts, optionString(item["revised_prompt"]))
			details = append(details, "Success")
		}
		delete(fields, "data")
		delete(fields, "created")
		fields["JobStatusCode"], fields["JobStatusMsg"] = rawValue("5"), rawValue("处理完成")
		fields["ResultImage"], fields["ResultDetails"], fields["RevisedPrompt"] = rawValue(urls), rawValue(details), rawValue(prompts)
		return map[string]json.RawMessage{"Response": rawValue(fields)}
	}
	delete(fields, "created")
	delete(fields, "data")
	return fields
}

const stabilityContentFilteredWarning = "provider.finish_reason=CONTENT_FILTERED: Stability returned an image filtered by content moderation"

// stabilityContentModerationFailure distinguishes a documented content
// moderation rejection from an authentication failure. A 403 without this
// response name remains an authentication error, as before.
func stabilityContentModerationFailure(x httpx.Exchange) *provider.Failure {
	if x.StatusCode != http.StatusForbidden || !stabilityContentModerationResponse(x.Body) {
		return nil
	}
	return x.DecorateFailure(&provider.Failure{
		Class:      provider.FailureInvalidRequest,
		Code:       "stability_content_moderation",
		Message:    "Stability rejected the image for content moderation",
		Retry:      provider.RetryNone,
		Liability:  provider.LiabilityNone,
		Stage:      x.Stage,
		ExchangeID: x.RequestID,
	})
}

func stabilityContentModerationResponse(body []byte) bool {
	var envelope struct {
		Name  string `json:"name"`
		Error *struct {
			Name string `json:"name"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(envelope.Name), "content_moderation") ||
		envelope.Error != nil && strings.EqualFold(strings.TrimSpace(envelope.Error.Name), "content_moderation")
}

// Only documented definitive rejections are safe to classify as not accepted.
// Unknown/server failures remain ambiguous to avoid duplicate paid generations.
func miniMaxRejection(x httpx.Exchange) *provider.Failure {
	var envelope struct {
		Base struct {
			Code int `json:"status_code"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(x.Body, &envelope) != nil {
		return nil
	}
	class, retry := provider.FailureInvalidRequest, provider.RetryNone
	switch envelope.Base.Code {
	case 1002:
		class, retry = provider.FailureRateLimited, provider.RetryNewAttemptAny
	case 1004, 2049:
		class = provider.FailureAuthentication
	case 1008:
		class = provider.FailureProvider
	case 1026, 2013:
	default:
		return nil
	}
	return x.DecorateFailure(&provider.Failure{Class: class, Code: "minimax_request_rejected", Message: "MiniMax rejected image generation", Retry: retry, RetryAfter: x.RetryAfter, Liability: provider.LiabilityNone, Stage: x.Stage, ExchangeID: x.RequestID})
}
