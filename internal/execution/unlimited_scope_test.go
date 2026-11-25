package execution

import (
	"testing"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestPlansOnlyLimitChannelAndKeepModelCounters(t *testing.T) {
	for _, plan := range []Plan{validSubmitPlan(), validPollPlan()} {
		for _, limit := range []int{0, 17} {
			plan.Attempt.Route.MaxChannelRemoteOperations = limit
			request, err := plan.permitRequest()
			if err != nil {
				t.Fatal(err)
			}
			if len(request.Permits) != 3 {
				t.Fatalf("unexpected permits: %+v", request)
			}
			for _, permit := range request.Permits {
				switch permit.Scope {
				case scheduling.PermitScopeChannel:
					if permit.ScopeID != plan.Attempt.Route.ChannelID || permit.Limit != limit {
						t.Fatalf("channel permit: %+v", permit)
					}
				case scheduling.PermitScopePublicModel, scheduling.PermitScopeChannelModel:
					if permit.Limit != 0 {
						t.Fatalf("statistics must not limit work: %+v", permit)
					}
				default:
					t.Fatalf("unexpected capacity scope: %+v", permit)
				}
			}
		}
		plan.Attempt.Route.MaxChannelRemoteOperations = -1
		if _, err := plan.permitRequest(); err == nil {
			t.Fatal("negative channel limit accepted")
		}
	}
}
