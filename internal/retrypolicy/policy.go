package retrypolicy

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	DefaultStatusCodes = "100-199,300-399,401-407,409-499,500-503,505-523,525-599"
	DefaultMaxRetries  = 2
	MaxRetries         = 100
	MaxStatusCodeText  = 512
)

type Policy struct {
	Enabled     bool   `json:"enabled"`
	StatusCodes string `json:"status_codes"`
	MaxRetries  int    `json:"max_retries"`
}

func Default() Policy {
	return Policy{Enabled: true, StatusCodes: DefaultStatusCodes, MaxRetries: DefaultMaxRetries}
}

func (policy Policy) Validate() error {
	if policy.MaxRetries < 0 || policy.MaxRetries > MaxRetries {
		return fmt.Errorf("max_retries must be between 0 and %d", MaxRetries)
	}
	return ValidateStatusCodes(policy.StatusCodes)
}

func (policy Policy) Matches(status int) bool {
	if !policy.Enabled || status < 100 || status > 599 || strings.TrimSpace(policy.StatusCodes) == "" {
		return false
	}
	return MatchesStatusCodes(policy.StatusCodes, status)
}

type statusCodeRange struct {
	start int
	end   int
}

func ValidateStatusCodes(expression string) error {
	if len(expression) > MaxStatusCodeText {
		return fmt.Errorf("status code expression is too long")
	}
	if strings.TrimSpace(expression) == "" {
		return nil
	}
	_, err := parseStatusCodes(expression)
	return err
}

func MatchesStatusCodes(expression string, status int) bool {
	if status < 100 || status > 599 || strings.TrimSpace(expression) == "" {
		return false
	}
	ranges, err := parseStatusCodes(expression)
	if err != nil {
		return false
	}
	for _, codeRange := range ranges {
		if status >= codeRange.start && status <= codeRange.end {
			return true
		}
	}
	return false
}

func parseStatusCodes(expression string) ([]statusCodeRange, error) {
	parts := strings.Split(expression, ",")
	ranges := make([]statusCodeRange, 0, len(parts))
	for _, part := range parts {
		bounds := strings.Split(strings.TrimSpace(part), "-")
		if len(bounds) > 2 || strings.TrimSpace(bounds[0]) == "" {
			return nil, fmt.Errorf("invalid status code expression")
		}
		start, err := strconv.Atoi(strings.TrimSpace(bounds[0]))
		if err != nil || start < 100 || start > 599 {
			return nil, fmt.Errorf("status codes must be between 100 and 599")
		}
		end := start
		if len(bounds) == 2 {
			end, err = strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err != nil || end < start || end > 599 {
				return nil, fmt.Errorf("invalid status code range")
			}
		}
		ranges = append(ranges, statusCodeRange{start: start, end: end})
	}
	return ranges, nil
}
