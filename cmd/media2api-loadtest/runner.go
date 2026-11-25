package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxErrorSamples = 5

type requestResult struct {
	StatusCode   int
	Latency      time.Duration
	ResponseSize int64
	Err          string
}

type loadtestSummary struct {
	Planned       int
	Completed     int
	Succeeded     int
	Failed        int
	Elapsed       time.Duration
	Latencies     []time.Duration
	StatusCounts  map[int]int
	ErrorSamples  []string
	ResponseBytes int64
}

type reportDocument struct {
	PlannedRequests     int            `json:"planned_requests"`
	CompletedRequests   int            `json:"completed_requests"`
	SucceededRequests   int            `json:"succeeded_requests"`
	FailedRequests      int            `json:"failed_requests"`
	ElapsedMilliseconds int64          `json:"elapsed_ms"`
	RequestsPerSecond   float64        `json:"requests_per_second"`
	StatusCounts        map[string]int `json:"status_counts"`
	Latency             latencyReport  `json:"latency_ms"`
	ResponseBytes       int64          `json:"response_bytes"`
	ErrorSamples        []string       `json:"error_samples,omitempty"`
}

type latencyReport struct {
	Min  float64 `json:"min"`
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	Max  float64 `json:"max"`
}

func readBodyFile(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxLoadtestBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}
	if int64(len(body)) > maxLoadtestBodyBytes {
		return nil, fmt.Errorf("%q exceeds %d bytes", path, maxLoadtestBodyBytes)
	}
	return body, nil
}

func runLoadTest(parent context.Context, config loadtestConfig, body []byte) loadtestSummary {
	concurrency := config.Concurrency
	if concurrency > config.Requests {
		concurrency = config.Requests
	}
	transport := &http.Transport{
		MaxIdleConns:          concurrency * 2,
		MaxIdleConnsPerHost:   concurrency,
		MaxConnsPerHost:       concurrency,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: config.Timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	client := &http.Client{Transport: transport}
	defer transport.CloseIdleConnections()

	jobs := make(chan struct{})
	results := make(chan requestResult, concurrency)
	var workers sync.WaitGroup
	workers.Add(concurrency)
	startedAt := time.Now()
	for range concurrency {
		go func() {
			defer workers.Done()
			for range jobs {
				results <- executeRequest(parent, client, config, body)
			}
		}()
	}
	go func() {
		defer close(jobs)
		for index := 0; index < config.Requests; index++ {
			select {
			case jobs <- struct{}{}:
			case <-parent.Done():
				return
			}
		}
	}()
	go func() {
		workers.Wait()
		close(results)
	}()

	summary := loadtestSummary{
		Planned:      config.Requests,
		StatusCounts: make(map[int]int),
		ErrorSamples: make([]string, 0, maxErrorSamples),
	}
	for result := range results {
		summary.Completed++
		summary.Latencies = append(summary.Latencies, result.Latency)
		summary.ResponseBytes += result.ResponseSize
		if result.StatusCode != 0 {
			summary.StatusCounts[result.StatusCode]++
		}
		if result.Err == "" && result.StatusCode >= http.StatusOK && result.StatusCode < http.StatusMultipleChoices {
			summary.Succeeded++
			continue
		}
		summary.Failed++
		if len(summary.ErrorSamples) < maxErrorSamples {
			if result.Err != "" {
				summary.ErrorSamples = append(summary.ErrorSamples, result.Err)
			} else {
				summary.ErrorSamples = append(summary.ErrorSamples, fmt.Sprintf("HTTP %d", result.StatusCode))
			}
		}
	}
	summary.Elapsed = time.Since(startedAt)
	return summary
}

func executeRequest(parent context.Context, client *http.Client, config loadtestConfig, body []byte) requestResult {
	requestContext, cancel := context.WithTimeout(parent, config.Timeout)
	defer cancel()
	startedAt := time.Now()
	request, err := http.NewRequestWithContext(requestContext, config.Method, config.URL, bytes.NewReader(body))
	if err != nil {
		return requestResult{Latency: time.Since(startedAt), Err: truncateError(err.Error())}
	}
	request.Header = cloneHeader(config.Headers)
	if config.ContentType != "" && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", config.ContentType)
	}
	if config.Token != "" && request.Header.Get(config.AuthHeader) == "" {
		token := config.Token
		if strings.EqualFold(config.AuthHeader, "Authorization") {
			token = "Bearer " + token
		}
		request.Header.Set(config.AuthHeader, token)
	}
	response, err := client.Do(request)
	if err != nil {
		return requestResult{Latency: time.Since(startedAt), Err: truncateError(err.Error())}
	}
	defer func() { _ = response.Body.Close() }()
	responseSize, readErr := consumeResponse(response.Body, config.MaxResponseBody)
	result := requestResult{
		StatusCode:   response.StatusCode,
		Latency:      time.Since(startedAt),
		ResponseSize: responseSize,
	}
	if readErr != nil {
		result.Err = truncateError(readErr.Error())
	}
	return result
}

func consumeResponse(body io.Reader, limit int64) (int64, error) {
	read, err := io.Copy(io.Discard, io.LimitReader(body, limit+1))
	if read > limit {
		return limit, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return read, err
}

func cloneHeader(source http.Header) http.Header {
	clone := make(http.Header, len(source))
	for name, values := range source {
		for _, value := range values {
			clone.Add(name, value)
		}
	}
	return clone
}

func truncateError(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 {
		return value[:256] + "..."
	}
	return value
}

func makeReport(config loadtestConfig, summary loadtestSummary) reportDocument {
	latency := calculateLatency(summary.Latencies)
	statusCounts := make(map[string]int, len(summary.StatusCounts))
	for status, count := range summary.StatusCounts {
		statusCounts[fmt.Sprintf("%d", status)] = count
	}
	perSecond := 0.0
	if summary.Elapsed > 0 {
		perSecond = float64(summary.Completed) / summary.Elapsed.Seconds()
	}
	return reportDocument{
		PlannedRequests:     summary.Planned,
		CompletedRequests:   summary.Completed,
		SucceededRequests:   summary.Succeeded,
		FailedRequests:      summary.Failed,
		ElapsedMilliseconds: summary.Elapsed.Milliseconds(),
		RequestsPerSecond:   perSecond,
		StatusCounts:        statusCounts,
		Latency:             latency,
		ResponseBytes:       summary.ResponseBytes,
		ErrorSamples:        append([]string(nil), summary.ErrorSamples...),
	}
}

func calculateLatency(values []time.Duration) latencyReport {
	if len(values) == 0 {
		return latencyReport{}
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(left, right int) bool { return sorted[left] < sorted[right] })
	var total time.Duration
	for _, value := range sorted {
		total += value
	}
	percentile := func(percent int) float64 {
		index := (len(sorted) - 1) * percent / 100
		return float64(sorted[index]) / float64(time.Millisecond)
	}
	return latencyReport{
		Min:  float64(sorted[0]) / float64(time.Millisecond),
		Mean: float64(total) / float64(len(sorted)) / float64(time.Millisecond),
		P50:  percentile(50),
		P95:  percentile(95),
		P99:  percentile(99),
		Max:  float64(sorted[len(sorted)-1]) / float64(time.Millisecond),
	}
}

func writeReport(writer io.Writer, config loadtestConfig, summary loadtestSummary) error {
	report := makeReport(config, summary)
	if config.Report == "json" {
		return json.NewEncoder(writer).Encode(report)
	}
	_, err := fmt.Fprintf(writer,
		"requests planned=%d completed=%d succeeded=%d failed=%d elapsed=%dms throughput=%.2f req/s\n"+
			"latency ms min=%.2f mean=%.2f p50=%.2f p95=%.2f p99=%.2f max=%.2f\n"+
			"status_counts=%s response_bytes=%d\n",
		report.PlannedRequests, report.CompletedRequests, report.SucceededRequests, report.FailedRequests,
		report.ElapsedMilliseconds, report.RequestsPerSecond,
		report.Latency.Min, report.Latency.Mean, report.Latency.P50, report.Latency.P95, report.Latency.P99, report.Latency.Max,
		formatStatusCounts(report.StatusCounts), report.ResponseBytes,
	)
	if err != nil {
		return err
	}
	for _, sample := range report.ErrorSamples {
		if _, err := fmt.Fprintf(writer, "error=%s\n", sample); err != nil {
			return err
		}
	}
	return nil
}

func formatStatusCounts(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}
