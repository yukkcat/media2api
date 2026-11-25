package redis

import (
	"context"
	"testing"
	"time"
)

func TestOpenClientRejectsInvalidConfigurationBeforeConnecting(t *testing.T) {
	t.Parallel()
	valid := ClientConfig{PoolSize: 4, MinIdleConns: 1, ConnectTimeout: time.Second, OperationTimeout: time.Second}
	tests := []struct {
		url    string
		config ClientConfig
	}{
		{url: "", config: valid},
		{url: "://", config: valid},
		{url: "redis://127.0.0.1:6379", config: ClientConfig{}},
		{url: "redis://127.0.0.1:6379", config: ClientConfig{PoolSize: 1, MinIdleConns: 2, ConnectTimeout: time.Second, OperationTimeout: time.Second}},
	}
	for index, test := range tests {
		if _, err := OpenClient(context.Background(), test.url, test.config); err == nil {
			t.Errorf("case %d: OpenClient() unexpectedly succeeded", index)
		}
	}
}
