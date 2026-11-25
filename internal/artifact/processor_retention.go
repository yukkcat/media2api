package artifact

import (
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/execution"
)

func outputExpiry(plan execution.Plan, now time.Time) (time.Time, error) {
	frozen := plan.Attempt.Route.ProcessingPolicy.Media
	if err := frozen.ValidateResolved(); err != nil {
		return time.Time{}, fmt.Errorf("media retention policy is not resolved: %w", err)
	}
	if *frozen.OutputRetentionHours == 0 {
		return time.Time{}, nil
	}
	return now.Add(time.Duration(*frozen.OutputRetentionHours) * time.Hour).UTC(), nil
}
