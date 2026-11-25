package artifactcleanup

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
)

const (
	defaultCleanupDiscoveryGrace = 10 * time.Minute
	maxCleanupErrorMessage       = 2048
)

type Config struct {
	Owner            string
	StoreName        string
	BatchSize        int
	Concurrency      int
	Lease            time.Duration
	OperationTimeout time.Duration
	PollInterval     time.Duration
	MinimumBackoff   time.Duration
	MaximumBackoff   time.Duration
	DiscoveryGrace   time.Duration
}

func (config Config) withDefaults() Config {
	if config.DiscoveryGrace == 0 {
		config.DiscoveryGrace = defaultCleanupDiscoveryGrace
	}
	return config
}

func (config Config) Validate() error {
	if err := validateOwner(config.Owner); err != nil {
		return err
	}
	if strings.TrimSpace(config.StoreName) == "" || len(config.StoreName) > 128 {
		return fmt.Errorf("cleanup store name must contain between 1 and 128 bytes")
	}
	if config.BatchSize < 1 || config.BatchSize > 1000 {
		return fmt.Errorf("cleanup batch size must be between 1 and 1000")
	}
	if config.Concurrency < 1 || config.Concurrency > config.BatchSize {
		return fmt.Errorf("cleanup concurrency must be between 1 and the batch size")
	}
	if config.Lease < time.Millisecond || config.OperationTimeout < time.Millisecond || config.OperationTimeout >= config.Lease {
		return fmt.Errorf("cleanup lease and operation timeout are invalid")
	}
	waves := (config.BatchSize + config.Concurrency - 1) / config.Concurrency
	// Each claimed task has three sequential bounded operations: the durable
	// preparation check, the object-store delete, and durable completion. The
	// lease must remain valid for the claim itself plus every possible wave of
	// those operations; otherwise a later wave can outlive the owner and be
	// recovered by another cleanup worker while the original worker is still
	// deleting.
	if config.OperationTimeout >= config.Lease/time.Duration(1+3*waves) {
		return fmt.Errorf("cleanup lease must cover the claim and three bounded operations for every batch wave")
	}
	if config.PollInterval < time.Millisecond {
		return fmt.Errorf("cleanup poll interval must be at least one millisecond")
	}
	if config.MinimumBackoff < time.Millisecond || config.MaximumBackoff < config.MinimumBackoff {
		return fmt.Errorf("cleanup retry backoff bounds are invalid")
	}
	if config.DiscoveryGrace < 0 {
		return fmt.Errorf("cleanup discovery grace cannot be negative")
	}
	return nil
}

type Module struct {
	config     Config
	repository Repository
	store      artifact.ObjectStore
	ids        idgen.Generator
	clock      clock.Clock
	logger     *slog.Logger
}

func NewModule(
	config Config,
	repository Repository,
	store artifact.ObjectStore,
	ids idgen.Generator,
	source clock.Clock,
	logger *slog.Logger,
) (*Module, error) {
	config = config.withDefaults()
	if repository == nil || store == nil || ids == nil || source == nil {
		return nil, fmt.Errorf("Artifact Cleanup Repository, Object Store, ID generator, and clock are required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{config: config, repository: repository, store: store, ids: ids, clock: source, logger: logger}, nil
}

func (module *Module) Run(ctx context.Context) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			stats, err := module.RunOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				module.logger.Error("Artifact cleanup cycle failed", "store", module.config.StoreName, "error", err)
			} else if stats.Claimed != 0 || stats.Enqueued != 0 {
				module.logger.Debug("Artifact cleanup cycle completed", "store", module.config.StoreName,
					"discovered", stats.Discovered, "enqueued", stats.Enqueued, "claimed", stats.Claimed,
					"completed", stats.Completed, "retried", stats.Retried)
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
		return Stats{}, fmt.Errorf("Artifact Cleanup context is required")
	}
	if err := ctx.Err(); err != nil {
		return Stats{}, err
	}
	if catalog, ok := module.store.(artifact.StoreCatalog); ok {
		var stats Stats
		var failures []error
		for _, name := range catalog.StoreNames() {
			store, err := catalog.ResolveStore(ctx, name)
			if err != nil {
				failures = append(failures, fmt.Errorf("resolve cleanup store %s: %w", name, err))
				continue
			}
			clone := *module
			clone.store, clone.config.StoreName = store, name
			result, err := clone.runStoreOnce(ctx)
			stats.Discovered += result.Discovered
			stats.Enqueued += result.Enqueued
			stats.Claimed += result.Claimed
			stats.Completed += result.Completed
			stats.Retried += result.Retried
			if err != nil {
				failures = append(failures, fmt.Errorf("cleanup store %s: %w", name, err))
			}
		}
		return stats, errors.Join(failures...)
	}
	return module.runStoreOnce(ctx)
}

func (module *Module) runStoreOnce(ctx context.Context) (Stats, error) {
	now := module.clock.Now().UTC()
	stats, discoveryErr := module.discoverAndEnqueue(ctx, now)

	claimContext, claimCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	claims, claimErr := module.repository.Claim(claimContext, ClaimRequest{
		Owner: module.config.Owner, Store: module.config.StoreName, BatchSize: module.config.BatchSize,
		Lease: module.config.Lease,
	})
	claimCancel()
	if claimErr != nil {
		return stats, errors.Join(discoveryErr, fmt.Errorf("claim Artifact cleanup tasks: %w", claimErr))
	}
	stats.Claimed = len(claims)
	if len(claims) == 0 {
		return stats, discoveryErr
	}

	jobs := make(chan Task)
	var group sync.WaitGroup
	var resultMu sync.Mutex
	var operationErrors []error
	workers := minInt(module.config.Concurrency, len(claims))
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for task := range jobs {
				completed, retried, err := module.processTask(ctx, task)
				resultMu.Lock()
				if completed {
					stats.Completed++
				}
				if retried {
					stats.Retried++
				}
				if err != nil {
					operationErrors = append(operationErrors, err)
				}
				resultMu.Unlock()
			}
		}()
	}
	for _, task := range claims {
		select {
		case jobs <- task:
		case <-ctx.Done():
			close(jobs)
			group.Wait()
			return stats, errors.Join(discoveryErr, ctx.Err(), errors.Join(operationErrors...))
		}
	}
	close(jobs)
	group.Wait()
	return stats, errors.Join(discoveryErr, errors.Join(operationErrors...))
}

func (module *Module) discoverAndEnqueue(ctx context.Context, now time.Time) (Stats, error) {
	cutoff := now.Add(-module.config.DiscoveryGrace)
	request := DiscoverRequest{EligibleBefore: cutoff, Limit: module.config.BatchSize}
	discoverContext, discoverCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	durable, durableErr := module.repository.Discover(discoverContext, request)
	discoverCancel()

	storeContext, storeCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	listed, listedErr := module.discoverStore(storeContext, request)
	storeCancel()

	candidates := make([]Candidate, 0, len(durable)+len(listed))
	seen := make(map[string]struct{}, len(durable)+len(listed))
	appendCandidate := func(candidate Candidate) error {
		if err := candidate.Validate(); err != nil {
			return err
		}
		// A deployment may run one cleanup loop per configured Object Store.
		// Never enqueue a durable candidate owned by a different loop.
		if candidate.Store != module.config.StoreName {
			return nil
		}
		identity := candidateIdentity(candidate)
		if _, exists := seen[identity]; exists {
			return nil
		}
		seen[identity] = struct{}{}
		candidates = append(candidates, candidate)
		return nil
	}
	var validationErrors []error
	for _, candidate := range durable {
		if err := appendCandidate(candidate); err != nil {
			validationErrors = append(validationErrors, fmt.Errorf("validate durable cleanup candidate: %w", err))
		}
	}
	for _, candidate := range listed {
		if err := appendCandidate(candidate); err != nil {
			validationErrors = append(validationErrors, fmt.Errorf("validate listed cleanup candidate: %w", err))
		}
	}
	stats := Stats{Discovered: len(candidates)}
	if len(candidates) == 0 {
		return stats, errors.Join(durableErr, listedErr, errors.Join(validationErrors...))
	}
	tasks := make([]Task, 0, len(candidates))
	for _, candidate := range candidates {
		task, err := module.newTask(candidate, now)
		if err != nil {
			validationErrors = append(validationErrors, fmt.Errorf("create Artifact cleanup task: %w", err))
			continue
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		return stats, errors.Join(durableErr, listedErr, errors.Join(validationErrors...))
	}
	enqueueContext, enqueueCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	enqueueErr := module.repository.Enqueue(enqueueContext, tasks)
	enqueueCancel()
	if enqueueErr == nil {
		stats.Enqueued = len(tasks)
	}
	return stats, errors.Join(durableErr, listedErr, errors.Join(validationErrors...), enqueueErr)
}

func (module *Module) discoverStore(ctx context.Context, request DiscoverRequest) ([]Candidate, error) {
	objectLister, hasObjects := module.store.(artifact.ObjectLister)
	multipartLister, hasMultipart := module.store.(artifact.MultipartLister)
	if !hasObjects && !hasMultipart {
		return nil, nil
	}
	prefixes := []string{"staging/", "tenants/"}
	candidates := make([]Candidate, 0)
	seenObjects := make(map[string]struct{})
	var discoveryErrors []error
	if hasObjects {
		for _, prefix := range prefixes {
			objects, err := objectLister.List(ctx, prefix, request.Limit)
			if err != nil {
				if !errors.Is(err, artifact.ErrObjectListingUnavailable) {
					discoveryErrors = append(discoveryErrors, fmt.Errorf("list cleanup objects under %q: %w", prefix, err))
				}
				continue
			}
			for _, object := range objects {
				if err := object.Validate(); err != nil {
					continue
				}
				if _, exists := seenObjects[object.Key]; exists {
					continue
				}
				seenObjects[object.Key] = struct{}{}
				if object.LastModified.IsZero() || object.LastModified.After(request.EligibleBefore) {
					continue
				}
				candidate, ok := parseStagingKey(object.Key, ObjectKindStaging, "orphan_staging_object", object.LastModified)
				if ok {
					candidate.Store = module.config.StoreName
					if candidate.TenantID, ok = normalizeDiscoveredTenantID(candidate.TenantID); !ok {
						continue
					}
					candidates = append(candidates, candidate)
				}
			}
		}
	}
	if hasMultipart {
		seenUploads := make(map[string]struct{})
		for _, prefix := range prefixes {
			uploads, err := multipartLister.ListIncompleteUploads(ctx, prefix, request.Limit)
			if err != nil {
				if !errors.Is(err, artifact.ErrMultipartListingUnavailable) {
					discoveryErrors = append(discoveryErrors, fmt.Errorf("list cleanup multipart uploads under %q: %w", prefix, err))
				}
				continue
			}
			for _, upload := range uploads {
				if err := upload.Validate(); err != nil {
					continue
				}
				identity := upload.Key + "\x00" + upload.UploadID
				if _, exists := seenUploads[identity]; exists {
					continue
				}
				seenUploads[identity] = struct{}{}
				if upload.InitiatedAt.IsZero() || upload.InitiatedAt.After(request.EligibleBefore) {
					continue
				}
				candidate, ok := parseStagingKey(upload.Key, ObjectKindMultipart, "orphan_multipart_upload", upload.InitiatedAt)
				if ok {
					candidate.Store = module.config.StoreName
					if candidate.TenantID, ok = normalizeDiscoveredTenantID(candidate.TenantID); !ok {
						continue
					}
					candidate.UploadID = upload.UploadID
					candidates = append(candidates, candidate)
				}
			}
		}
	}
	return candidates, errors.Join(discoveryErrors...)
}

func (module *Module) newTask(candidate Candidate, now time.Time) (Task, error) {
	value, err := module.ids.New("cln")
	if err != nil {
		return Task{}, fmt.Errorf("generate cleanup task identity: %w", err)
	}
	raw, found := strings.CutPrefix(value, "cln_")
	if !found {
		return Task{}, fmt.Errorf("ID generator returned an invalid cleanup task identity")
	}
	parsed, err := ulid.ParseStrict(raw)
	if err != nil || parsed.String() != raw {
		return Task{}, fmt.Errorf("ID generator returned an invalid cleanup task identity")
	}
	task := Task{
		ID: raw, TenantID: candidate.TenantID, Store: candidate.Store,
		ObjectKey: candidate.ObjectKey, ObjectKind: candidate.ObjectKind,
		UploadID: candidate.UploadID, ArtifactID: candidate.ArtifactID,
		Reason: candidate.Reason, Status: TaskStatusPending, NextAttemptAt: now,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := task.Validate(); err != nil {
		return Task{}, err
	}
	return task, nil
}

func (module *Module) processTask(ctx context.Context, task Task) (bool, bool, error) {
	if err := task.Validate(); err != nil {
		return false, false, fmt.Errorf("invalid claimed Artifact cleanup task: %w", err)
	}
	if task.Status != TaskStatusDeleting || task.LeaseOwner != module.config.Owner {
		return false, false, fmt.Errorf("claimed Artifact cleanup task %s has an unexpected lease", task.ID)
	}
	if task.Store != module.config.StoreName {
		return module.retryTask(ctx, task, "cleanup_store_mismatch", errors.New("cleanup task belongs to another Object Store"))
	}
	prepareContext, prepareCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	prepareErr := module.repository.Prepare(prepareContext, task)
	prepareCancel()
	if prepareErr != nil {
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		if errors.Is(prepareErr, ErrLeaseLost) {
			return false, false, fmt.Errorf("prepare Artifact cleanup task %s: %w", task.ID, prepareErr)
		}
		if errors.Is(prepareErr, ErrNotEligible) {
			return module.deferTask(ctx, task, cleanupErrorCode(prepareErr))
		}
		return module.retryTask(ctx, task, cleanupErrorCode(prepareErr), prepareErr)
	}
	operationContext, operationCancel := context.WithTimeout(ctx, module.config.OperationTimeout)
	var operationErr error
	switch task.ObjectKind {
	case ObjectKindArtifact, ObjectKindStaging:
		operationErr = module.store.Delete(operationContext, task.ObjectKey)
	case ObjectKindMultipart:
		aborter, ok := module.store.(artifact.MultipartAborter)
		if !ok {
			operationErr = artifact.ErrMultipartAbortUnavailable
		} else {
			operationErr = aborter.AbortMultipart(operationContext, task.ObjectKey, task.UploadID)
		}
	default:
		operationErr = fmt.Errorf("unsupported cleanup object kind %q", task.ObjectKind)
	}
	operationCancel()
	if isMissingObject(operationErr) {
		operationErr = nil
	}
	if operationErr != nil {
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		return module.retryTask(ctx, task, cleanupErrorCode(operationErr), operationErr)
	}
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	completeContext, completeCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
	completeErr := module.repository.Complete(completeContext, task)
	completeCancel()
	if completeErr != nil {
		if errors.Is(completeErr, ErrNotEligible) {
			return module.deferTask(ctx, task, cleanupErrorCode(completeErr))
		}
		return false, false, fmt.Errorf("complete Artifact cleanup task %s: %w", task.ID, completeErr)
	}
	return true, false, nil
}

func (module *Module) deferTask(ctx context.Context, task Task, code string) (bool, bool, error) {
	if ctx.Err() != nil {
		return false, false, ctx.Err()
	}
	retryAfter := module.retryBackoff(task.ID, task.AttemptCount)
	deferContext, deferCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
	deferErr := module.repository.Defer(deferContext, DeferRequest{
		ID: task.ID, Owner: module.config.Owner, RetryAfter: retryAfter,
	})
	deferCancel()
	if deferErr != nil {
		return false, false, fmt.Errorf("defer Artifact cleanup task %s after %s: %w", task.ID, code, deferErr)
	}
	module.logger.Debug("Artifact cleanup operation deferred", "task_id", task.ID, "error_code", code)
	return false, true, nil
}

func (module *Module) retryTask(ctx context.Context, task Task, code string, cause error) (bool, bool, error) {
	if ctx.Err() != nil {
		return false, false, ctx.Err()
	}
	retryAfter := module.retryBackoff(task.ID, task.AttemptCount)
	message := "Artifact cleanup operation failed"
	if cause != nil {
		message = truncateError(cause.Error())
	}
	retryContext, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), module.config.OperationTimeout)
	retryErr := module.repository.Retry(retryContext, RetryRequest{
		ID: task.ID, Owner: module.config.Owner, ErrorCode: code, ErrorMessage: message,
		RetryAfter: retryAfter,
	})
	retryCancel()
	if retryErr != nil {
		return false, false, errors.Join(fmt.Errorf("retry Artifact cleanup task %s after %s: %w", task.ID, code, cause), retryErr)
	}
	module.logger.Warn("Artifact cleanup operation deferred", "task_id", task.ID, "error_code", code)
	return false, true, nil
}

func (module *Module) retryBackoff(taskID string, attempt int) time.Duration {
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
	_, _ = hash.Write([]byte(taskID))
	percent := int64(80 + hash.Sum32()%41)
	jittered := time.Duration(int64(delay) * percent / 100)
	if jittered > module.config.MaximumBackoff {
		return module.config.MaximumBackoff
	}
	return jittered
}

func parseStagingKey(key, objectKind, reason string, observedAt time.Time) (Candidate, bool) {
	if err := artifact.ValidateObjectKey(key); err != nil {
		return Candidate{}, false
	}
	parts := strings.Split(key, "/")
	valid := func(value string) bool {
		return value != "" && value != "." && value != ".." &&
			!strings.ContainsAny(value, "\\\x00\r\n")
	}
	var tenant string
	switch {
	case len(parts) == 4 && parts[0] == "tenants" && parts[2] == "input-staging":
		if valid(parts[1]) && valid(parts[3]) {
			tenant = parts[1]
		}
	case len(parts) == 5 && parts[0] == "tenants" && parts[2] == "input-preparation-staging":
		if valid(parts[1]) && valid(parts[3]) && valid(parts[4]) {
			tenant = parts[1]
		}
	case len(parts) == 10 && parts[0] == "staging" && parts[1] == "provider-completions" &&
		parts[2] == "tenants" && parts[4] == "jobs" && parts[6] == "attempts" && parts[8] == "outputs":
		position, err := strconv.Atoi(parts[9])
		if valid(parts[3]) && valid(parts[5]) && valid(parts[7]) && err == nil && position >= 0 && position <= 9999 && len(parts[9]) == 4 {
			tenant = parts[3]
		}
	}
	if tenant == "" {
		return Candidate{}, false
	}
	return Candidate{TenantID: tenant, Store: "", ObjectKey: key, ObjectKind: objectKind, Reason: reason, ObservedAt: observedAt}, true
}

// normalizeDiscoveredTenantID converts the public tenant form used by input
// object keys (ten_<ULID>) to the unprefixed ULID stored in PostgreSQL. Provider
// completion keys already use the unprefixed form. Unknown formats are ignored
// rather than allowing an object listing to manufacture a database reference.
func normalizeDiscoveredTenantID(value string) (string, bool) {
	if value == "" || strings.TrimSpace(value) != value {
		return "", false
	}
	if raw, found := strings.CutPrefix(value, "ten_"); found {
		value = raw
	}
	parsed, err := ulid.ParseStrict(value)
	if err != nil || parsed.String() != value {
		return "", false
	}
	return value, true
}

func candidateIdentity(candidate Candidate) string {
	return candidate.TenantID + "\x00" + candidate.Store + "\x00" + candidate.ObjectKind + "\x00" + candidate.ObjectKey + "\x00" + candidate.UploadID
}

func cleanupErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrNotEligible):
		return "cleanup_not_eligible"
	case errors.Is(err, ErrLeaseLost):
		return "cleanup_lease_lost"
	case errors.Is(err, context.DeadlineExceeded):
		return "cleanup_operation_timeout"
	case errors.Is(err, artifact.ErrMultipartAbortUnavailable):
		return "multipart_abort_unavailable"
	case errors.Is(err, artifact.ErrObjectListingUnavailable), errors.Is(err, artifact.ErrMultipartListingUnavailable):
		return "object_store_capability_unavailable"
	default:
		return "object_delete_failed"
	}
}

func isMissingObject(err error) bool {
	return errors.Is(err, artifact.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist)
}

func truncateError(message string) string {
	message = strings.TrimSpace(message)
	if len(message) > maxCleanupErrorMessage {
		return message[:maxCleanupErrorMessage]
	}
	return message
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

var _ = defaultCleanupDiscoveryGrace
