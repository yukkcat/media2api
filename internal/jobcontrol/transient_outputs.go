package jobcontrol

import (
	"context"
	"strings"

	"github.com/yukkcat/media2api/internal/provider"
)

type transientOutputContextKey struct{}
type transientOutputErrorContextKey struct{}

func WithTransientOutputError(ctx context.Context, err error) context.Context {
	return context.WithValue(ctx, transientOutputErrorContextKey{}, err)
}

// WithTransientOutputs associates live, request-local output events with the
// subsequent URL projection. They are never persisted by Job Control.
func WithTransientOutputs(ctx context.Context, events []provider.TransientOutputEvent) context.Context {
	return context.WithValue(ctx, transientOutputContextKey{}, append([]provider.TransientOutputEvent(nil), events...))
}

func injectTransientOutputs(ctx context.Context, tenantID, jobID string, artifacts []Artifact) error {
	collectionErr, _ := ctx.Value(transientOutputErrorContextKey{}).(error)
	events, _ := ctx.Value(transientOutputContextKey{}).([]provider.TransientOutputEvent)
	tenantID = strings.TrimPrefix(tenantID, "ten_")
	jobID = strings.TrimPrefix(jobID, "job_")
	for i := range artifacts {
		a := &artifacts[i]
		if !a.External || a.URL != "" {
			continue
		}
		// A later publication failure may have moved the complete batch to
		// managed storage. Only source-free direct outputs still depend on
		// this request's transient collection; stored artifacts remain usable.
		if collectionErr != nil {
			return collectionErr
		}
		var matched *provider.TransientOutputDescriptor
		ambiguous := false
		for j := range events {
			e := &events[j]
			if strings.TrimPrefix(e.TenantID, "ten_") != tenantID || strings.TrimPrefix(e.JobID, "job_") != jobID ||
				e.Output.ID != strings.TrimPrefix(a.ID, "art_") || e.Output.MediaType != a.MediaType || e.Output.Validate() != nil {
				continue
			}
			if matched != nil && *matched != e.Output {
				ambiguous = true
				break
			}
			matched = &e.Output
		}
		if matched != nil && !ambiguous {
			a.URL = matched.URL
			a.transientBase64 = matched.Base64
		}
	}
	return nil
}
