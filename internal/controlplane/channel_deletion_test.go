package controlplane

import (
	"context"
	"errors"
	"testing"
)

type deletionStoreStub struct {
	providerConfigStoreStub
	request ChannelDeletion
	calls   int
}

func (s *deletionStoreStub) DeleteManagedChannel(_ context.Context, r ChannelDeletion) error {
	s.calls++
	s.request = r
	return nil
}

func TestDeleteChannelValidatesAndDecodesScope(t *testing.T) {
	s := &deletionStoreStub{}
	m := &ProviderConfigManager{store: s}
	r := ChannelDeletion{TenantID: "ten_" + testProviderConfigTenantRaw, ChannelID: "chn_" + testProviderConfigChannelRaw, ExpectedVersion: 7}
	for _, bad := range []ChannelDeletion{{TenantID: "bad", ChannelID: r.ChannelID, ExpectedVersion: 7}, {TenantID: r.TenantID, ChannelID: "bad", ExpectedVersion: 7}, {TenantID: r.TenantID, ChannelID: r.ChannelID}} {
		if err := m.DeleteManagedChannel(context.Background(), bad); !errors.Is(err, ErrInvalidArgument) || s.calls != 0 {
			t.Fatalf("invalid request: %v calls=%d", err, s.calls)
		}
	}
	if err := m.DeleteManagedChannel(context.Background(), r); err != nil || s.request.TenantID != testProviderConfigTenantRaw || s.request.ChannelID != testProviderConfigChannelRaw || s.request.ExpectedVersion != 7 {
		t.Fatalf("delete: %v %+v", err, s.request)
	}
}
