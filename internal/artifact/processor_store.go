package artifact

import (
	"context"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/execution"
)

func (processor *Processor) withOutputStore(ctx context.Context, plan execution.Plan) (*Processor, error) {
	policy := plan.Attempt.Route.ProcessingPolicy.Media
	if err := policy.ValidateResolved(); err != nil {
		return nil, fmt.Errorf("media policy is not resolved: %w", err)
	}
	name := processor.config.StoreName
	switch policy.OutputStorage() {
	case "LOCAL":
		name = "local"
	case "S3":
		name = "profile:" + policy.StorageProfileID
	}
	selector, ok := processor.store.(StoreSelector)
	if !ok {
		return processor.withRecordedStore(ctx, name)
	}
	timeout := time.Duration(policy.UploadTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	store, err := selector.SelectStore(ctx, name, StoreOptions{
		UploadTimeout: timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("select output Object Store: %w", err)
	}
	clone := *processor
	clone.store, clone.config.StoreName = store, name
	// Leave a separate budget for durable evidence after upload completes.
	clone.config.PersistenceTimeout = max(clone.config.PersistenceTimeout, 2*timeout)
	return &clone, nil
}

func (processor *Processor) withRecordedStore(ctx context.Context, name string) (*Processor, error) {
	if name == processor.config.StoreName {
		return processor, nil
	}
	store, err := ResolveObjectStore(ctx, processor.store, processor.config.StoreName, name)
	if err != nil {
		return nil, err
	}
	staging, ok := store.(StagingStore)
	if !ok {
		return nil, fmt.Errorf("Object Store %q cannot publish staged outputs", name)
	}
	clone := *processor
	clone.store, clone.config.StoreName = staging, name
	return &clone, nil
}
