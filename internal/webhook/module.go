package webhook

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	maxModuleErrorMessage = maxErrorMessageBytes
)

type Config struct {
	Owner            string
	BatchSize        int
	Concurrency      int
	Lease            time.Duration
	OperationTimeout time.Duration
	HTTPTimeout      time.Duration
	PollInterval     time.Duration
	MinimumBackoff   time.Duration
	MaximumBackoff   time.Duration
	MaxAttempts      int
	MaxResponseBytes int64
	RequireHTTPS     bool
}

type Module struct {
	config     Config
	repository Repository
	secrets    SecretResolver
	sender     Sender
	logger     *slog.Logger
}

func NewModule(config Config, repository Repository, secrets SecretResolver, sender Sender, logger *slog.Logger) (*Module, error) {
	if repository == nil || secrets == nil || sender == nil {
		return nil, fmt.Errorf("Webhook Repository, Secret Resolver, and Sender are required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{config: config, repository: repository, secrets: secrets, sender: sender, logger: logger}, nil
}

func (config Config) Validate() error {
	if err := ValidateOwner(config.Owner); err != nil {
		return err
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return fmt.Errorf("webhook batch size must be between 1 and 1000")
	}
	if config.Concurrency < 1 || config.Concurrency > config.BatchSize {
		return fmt.Errorf("webhook concurrency must be between 1 and the batch size")
	}
	if config.Lease < time.Millisecond || config.OperationTimeout < time.Millisecond || config.OperationTimeout >= config.Lease {
		return fmt.Errorf("webhook lease and operation timeout are invalid")
	}
	waves := (config.BatchSize + config.Concurrency - 1) / config.Concurrency
	// A claim is followed by one secret lookup, one bounded HTTP attempt, and
	// one bounded state transition per worker wave. Leave one operation window
	// for each phase plus slack for scheduling before the lease expires.
	if config.OperationTimeout >= config.Lease/time.Duration(1+3*waves) {
		return fmt.Errorf("webhook lease must cover claim, network, and state operations for every concurrent batch wave")
	}
	if config.HTTPTimeout < time.Millisecond || config.HTTPTimeout > config.OperationTimeout {
		return fmt.Errorf("webhook HTTP timeout must be positive and no longer than the operation timeout")
	}
	if config.PollInterval < time.Millisecond {
		return fmt.Errorf("webhook poll interval must be at least one millisecond")
	}
	if config.MinimumBackoff < time.Millisecond || config.MaximumBackoff < config.MinimumBackoff {
		return fmt.Errorf("webhook retry backoff bounds are invalid")
	}
	if config.MaxAttempts < 1 || config.MaxAttempts > 100000 {
		return fmt.Errorf("webhook maximum attempts must be between 1 and 100000")
	}
	if config.MaxResponseBytes < 1 || config.MaxResponseBytes > 64<<20 {
		return fmt.Errorf("webhook maximum response bytes must be between 1 and 67108864")
	}
	return nil
}

func (module *Module) Run(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("Webhook context is required")
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			stats, err := module.RunOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				module.logger.Error("Webhook delivery cycle failed", "error", err)
			} else if stats.Claimed != 0 || stats.DeadLettered != 0 {
				module.logger.Debug("Webhook delivery cycle completed", "claimed", stats.Claimed,
					"delivered", stats.Delivered, "retried", stats.Retried, "dead_lettered", stats.DeadLettered)
			}
			delay := module.config.PollInterval
			if err == nil && stats.Claimed == module.config.BatchSize {
				delay = 0
			}
			timer.Reset(delay)
		}
	}
}

func (module *Module) RunOnce(ctx context.Context) (Stats, error) {
	if ctx == nil {
		return Stats{}, fmt.Errorf("Webhook context is required")
	}
	if err := ctx.Err(); err != nil {
		return Stats{}, err
	}
	stats := Stats{}
	maintenanceContext, maintenanceCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	_, maintenanceErr := module.repository.DeadLetterExhausted(maintenanceContext, module.config.MaxAttempts)
	maintenanceCancel()
	if maintenanceErr != nil && ctx.Err() == nil {
		return stats, fmt.Errorf("dead-letter exhausted Webhook deliveries: %w", maintenanceErr)
	}
	claimContext, claimCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	claims, claimErr := module.repository.Claim(claimContext, ClaimRequest{
		Owner: module.config.Owner, BatchSize: module.config.BatchSize,
		Lease: module.config.Lease, MaxAttempts: module.config.MaxAttempts,
	})
	claimCancel()
	if claimErr != nil {
		return stats, fmt.Errorf("claim Webhook deliveries: %w", claimErr)
	}
	stats.Claimed = len(claims)
	if len(claims) == 0 {
		return stats, nil
	}

	jobs := make(chan Delivery)
	workers := module.config.Concurrency
	if workers > len(claims) {
		workers = len(claims)
	}
	var group sync.WaitGroup
	var resultMu sync.Mutex
	var operationErrors []error
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for delivery := range jobs {
				delivered, retried, deadLettered, processErr := module.process(ctx, delivery)
				resultMu.Lock()
				if delivered {
					stats.Delivered++
				}
				if retried {
					stats.Retried++
				}
				if deadLettered {
					stats.DeadLettered++
				}
				if processErr != nil {
					operationErrors = append(operationErrors, processErr)
				}
				resultMu.Unlock()
			}
		}()
	}
	for _, delivery := range claims {
		select {
		case jobs <- delivery:
		case <-ctx.Done():
			close(jobs)
			group.Wait()
			return stats, errors.Join(ctx.Err(), errors.Join(operationErrors...))
		}
	}
	close(jobs)
	group.Wait()
	return stats, errors.Join(operationErrors...)
}

func (module *Module) process(ctx context.Context, delivery Delivery) (bool, bool, bool, error) {
	if err := delivery.Validate(); err != nil {
		return false, false, false, fmt.Errorf("invalid claimed Webhook delivery %s: %w", delivery.ID, err)
	}
	if delivery.Status != StatusDelivering || delivery.LeaseOwner != module.config.Owner || delivery.LeaseExpiresAt.IsZero() {
		return false, false, false, fmt.Errorf("claimed Webhook delivery %s has an unexpected lease", delivery.ID)
	}
	if ctx.Err() != nil {
		return false, false, false, ctx.Err()
	}

	secretContext, secretCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	secret, secretErr := module.secrets.Resolve(secretContext, delivery.SecretRef)
	secretCancel()
	if secretErr == nil && len(secret) == 0 {
		secretErr = ErrSecretUnavailable
	}
	if secretErr != nil {
		if ctx.Err() != nil {
			return false, false, false, ctx.Err()
		}
		// A missing secret is usually an operator rollout race. Keep it
		// retryable, but never send an unsigned request.
		return module.recordFailure(ctx, delivery, "signing_secret_unavailable", secretErr.Error(), 0, true)
	}

	sendContext, sendCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	result, sendErr := module.sender.Send(sendContext, delivery, secret)
	sendCancel()
	if sendErr == nil && result.HTTPStatus >= 200 && result.HTTPStatus <= 299 {
		completeContext, completeCancel := module.persistenceContext(ctx)
		err := module.repository.MarkDelivered(completeContext, CompleteRequest{
			TenantID: delivery.TenantID, ID: delivery.ID, Owner: module.config.Owner, HTTPStatus: result.HTTPStatus,
		})
		completeCancel()
		if err != nil {
			return false, false, false, fmt.Errorf("mark Webhook delivery %s delivered: %w", delivery.ID, err)
		}
		return true, false, false, nil
	}
	if ctx.Err() != nil {
		return false, false, false, ctx.Err()
	}

	code, message, httpStatus, retryable := classifyFailure(sendErr, result)
	return module.recordFailure(ctx, delivery, code, message, httpStatus, retryable)
}

func (module *Module) recordFailure(ctx context.Context, delivery Delivery, code, cause string, httpStatus int, retryable bool) (bool, bool, bool, error) {
	if code == "" {
		code = "webhook_delivery_failed"
	}
	if len(code) > maxErrorCodeBytes {
		code = code[:maxErrorCodeBytes]
	}
	message := ""
	if cause != "" {
		message = truncateError(cause)
	}
	if message == "" {
		message = code
	}
	if retryable && delivery.AttemptCount < module.config.MaxAttempts {
		retryContext, retryCancel := module.persistenceContext(ctx)
		err := module.repository.Retry(retryContext, RetryRequest{
			TenantID: delivery.TenantID, ID: delivery.ID, Owner: module.config.Owner,
			ErrorCode: code, ErrorMessage: message, RetryAfter: module.retryBackoff(delivery.ID, delivery.AttemptCount),
			HTTPStatus: httpStatus,
		})
		retryCancel()
		if err != nil {
			return false, false, false, fmt.Errorf("schedule Webhook delivery %s retry: %w", delivery.ID, err)
		}
		return false, true, false, nil
	}
	deadLetterContext, deadLetterCancel := module.persistenceContext(ctx)
	err := module.repository.DeadLetter(deadLetterContext, DeadLetterRequest{
		TenantID: delivery.TenantID, ID: delivery.ID, Owner: module.config.Owner,
		ErrorCode: code, ErrorMessage: message, HTTPStatus: httpStatus,
	})
	deadLetterCancel()
	if err != nil {
		return false, false, false, fmt.Errorf("dead-letter Webhook delivery %s: %w", delivery.ID, err)
	}
	return false, false, true, nil
}

func (module *Module) persistenceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() != nil {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
}

func classifyFailure(sendErr error, result SendResult) (code, message string, httpStatus int, retryable bool) {
	httpStatus = result.HTTPStatus
	if sendErr != nil {
		switch {
		case errors.Is(sendErr, ErrTargetRejected):
			return "target_rejected", sendErr.Error(), httpStatus, false
		case errors.Is(sendErr, ErrSecretUnavailable):
			return "signing_secret_unavailable", sendErr.Error(), httpStatus, true
		case errors.Is(sendErr, context.Canceled):
			return "webhook_request_canceled", sendErr.Error(), httpStatus, true
		case errors.Is(sendErr, context.DeadlineExceeded):
			return "webhook_request_timeout", sendErr.Error(), httpStatus, true
		default:
			return "webhook_request_failed", sendErr.Error(), httpStatus, true
		}
	}
	if result.HTTPStatus >= 200 && result.HTTPStatus <= 299 {
		return "webhook_response_read_failed", "webhook response could not be read completely", httpStatus, true
	}
	if result.HTTPStatus == httpStatusTooManyRequests || result.HTTPStatus == 408 || result.HTTPStatus == 425 || result.HTTPStatus >= 500 {
		return fmt.Sprintf("webhook_http_%d", result.HTTPStatus), httpFailureMessage(result), httpStatus, true
	}
	if result.HTTPStatus >= 400 && result.HTTPStatus <= 499 {
		return fmt.Sprintf("webhook_http_%d", result.HTTPStatus), httpFailureMessage(result), httpStatus, false
	}
	return fmt.Sprintf("webhook_http_%d", result.HTTPStatus), httpFailureMessage(result), httpStatus, false
}

const httpStatusTooManyRequests = 429

func httpFailureMessage(result SendResult) string {
	message := fmt.Sprintf("webhook endpoint returned HTTP %d", result.HTTPStatus)
	if strings.TrimSpace(result.ResponseBody) != "" {
		message += ": " + strings.TrimSpace(result.ResponseBody)
	}
	if result.ResponseTooLarge {
		message += " (response body truncated)"
	}
	return truncateError(message)
}

func (module *Module) retryBackoff(deliveryID string, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := module.config.MinimumBackoff
	for count := 1; count < attempt && delay < module.config.MaximumBackoff; count++ {
		if delay > module.config.MaximumBackoff/2 {
			delay = module.config.MaximumBackoff
			break
		}
		delay *= 2
	}
	if delay > module.config.MaximumBackoff {
		delay = module.config.MaximumBackoff
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(deliveryID))
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) * percent / 100)
	if jittered < time.Millisecond {
		jittered = time.Millisecond
	}
	if jittered > module.config.MaximumBackoff {
		return module.config.MaximumBackoff
	}
	return jittered
}

func truncateError(message string) string {
	message = strings.TrimSpace(message)
	if len(message) > maxModuleErrorMessage {
		return message[:maxModuleErrorMessage]
	}
	return message
}
