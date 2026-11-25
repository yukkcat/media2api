package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ResponseRules changes HTTP response classification, never payload validation,
// task completion or retry policy. Empty mode keeps the plugin's behavior.
// Values are copied into the attempt snapshot before a request is sent.
type ResponseRules struct {
	Mode         string `json:"mode"`
	SuccessCodes string `json:"success_codes"`
	FailureCodes string `json:"failure_codes"`
}

func ParseStatusCodes(value string) (map[int]bool, error) {
	if len(value) > 1024 {
		return nil, fmt.Errorf("状态码配置过长")
	}
	result := make(map[int]bool)
	if strings.TrimSpace(value) == "" {
		return result, nil
	}
	for _, item := range strings.Split(value, ",") {
		bounds := strings.Split(strings.TrimSpace(item), "-")
		if len(bounds) > 2 {
			return nil, fmt.Errorf("状态码格式应为 200,201 或 200-299")
		}
		start, err := strconv.Atoi(strings.TrimSpace(bounds[0]))
		if err != nil || start < 200 || start > 599 {
			return nil, fmt.Errorf("状态码须在 200–599 之间")
		}
		end := start
		if len(bounds) == 2 {
			end, err = strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err != nil || end < start || end > 599 {
				return nil, fmt.Errorf("状态码范围无效")
			}
		}
		for code := start; code <= end; code++ {
			result[code] = true
		}
	}
	return result, nil
}

func (r ResponseRules) Validate() error {
	if r.Mode == "" || r.Mode == "plugin" {
		if r.SuccessCodes != "" || r.FailureCodes != "" {
			return fmt.Errorf("跟随协议时无需自定义状态码")
		}
		return nil
	}
	if r.Mode != "custom" {
		return fmt.Errorf("响应规则模式无效")
	}
	success, err := ParseStatusCodes(r.SuccessCodes)
	if err != nil {
		return err
	}
	failure, err := ParseStatusCodes(r.FailureCodes)
	if err != nil {
		return err
	}
	if len(success) == 0 || len(failure) == 0 {
		return fmt.Errorf("请填写成功和失败状态码")
	}
	for code := range success {
		if failure[code] {
			return fmt.Errorf("状态码 %d 不能同时属于成功和失败", code)
		}
	}
	return nil
}

// Classify returns an override only for explicitly configured codes. An
// unlisted code retains its plugin classification. HTTP 202 still requires
// the plugin's pending-task handling after a successful classification.
func (r ResponseRules) Classify(code int) (success bool, override bool) {
	if r.Mode != "custom" {
		return false, false
	}
	failure, _ := ParseStatusCodes(r.FailureCodes)
	if failure[code] {
		return false, true
	}
	accepted, _ := ParseStatusCodes(r.SuccessCodes)
	return accepted[code], accepted[code]
}

type responseRulesContextKey struct{}

func WithResponseRules(ctx context.Context, rules ResponseRules) context.Context {
	return context.WithValue(ctx, responseRulesContextKey{}, rules)
}

func ResponseRulesFromContext(ctx context.Context) ResponseRules {
	rules, _ := ctx.Value(responseRulesContextKey{}).(ResponseRules)
	return rules
}
