package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"
)

type discoveryResolverFunc func(context.Context, ModelDiscoveryRequest) (ModelDiscoveryTarget, error)

func (f discoveryResolverFunc) ResolveModelDiscovery(ctx context.Context, r ModelDiscoveryRequest) (ModelDiscoveryTarget, error) {
	return f(ctx, r)
}

type discovererFunc func(context.Context, ModelDiscoveryTarget) (ModelDiscoveryResult, error)

func (f discovererFunc) DiscoverModels(ctx context.Context, r ModelDiscoveryTarget) (ModelDiscoveryResult, error) {
	return f(ctx, r)
}

func TestModelDiscoveryUsesOnlyResolvedSavedConfiguration(t *testing.T) {
	request := ModelDiscoveryRequest{TenantID: "tenant", ChannelID: "channel", CredentialID: "credential"}
	manager, _ := NewModelDiscoveryManager(discoveryResolverFunc(func(ctx context.Context, r ModelDiscoveryRequest) (ModelDiscoveryTarget, error) {
		if r != request {
			t.Fatalf("resolver received %+v", r)
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > ModelDiscoveryTimeout {
			t.Fatal("missing total discovery deadline")
		}
		return ModelDiscoveryTarget{Protocol: "OPENAI", BaseURL: "https://saved.example/v1", APIKey: "saved-secret"}, nil
	}), discovererFunc(func(ctx context.Context, target ModelDiscoveryTarget) (ModelDiscoveryResult, error) {
		if target.BaseURL != "https://saved.example/v1" || target.APIKey != "saved-secret" {
			t.Fatal("saved target changed")
		}
		return ModelDiscoveryResult{Models: []DiscoveredModel{{ID: "image-model"}}}, nil
	}))
	result, err := manager.DiscoverModels(context.Background(), request)
	if err != nil || result.Protocol != "OPENAI" || result.CredentialID != "credential" || result.FetchedAt.IsZero() || len(result.Models) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestModelDiscoveryRejectsBeforeNetwork(t *testing.T) {
	for _, resolverErr := range []error{ErrCredentialNotFound, ErrModelDiscoveryDisabled, ErrModelDiscoveryUnavailable} {
		manager, _ := NewModelDiscoveryManager(discoveryResolverFunc(func(context.Context, ModelDiscoveryRequest) (ModelDiscoveryTarget, error) {
			return ModelDiscoveryTarget{}, resolverErr
		}), discovererFunc(func(context.Context, ModelDiscoveryTarget) (ModelDiscoveryResult, error) {
			t.Fatal("network should not run")
			return ModelDiscoveryResult{}, nil
		}))
		_, err := manager.DiscoverModels(context.Background(), ModelDiscoveryRequest{TenantID: "tenant", ChannelID: "channel", CredentialID: "credential"})
		if !errors.Is(err, resolverErr) {
			t.Fatalf("got %v want %v", err, resolverErr)
		}
	}
}
