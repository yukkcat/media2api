package redis

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type ClientConfig struct {
	PoolSize         int
	MinIdleConns     int
	ConnectTimeout   time.Duration
	OperationTimeout time.Duration
}

func OpenClient(ctx context.Context, redisURL string, config ClientConfig) (*goredis.Client, error) {
	if redisURL == "" {
		return nil, fmt.Errorf("REDIS_URL is required")
	}
	if config.PoolSize < 1 {
		return nil, fmt.Errorf("Redis pool size must be positive")
	}
	if config.MinIdleConns < 0 || config.MinIdleConns > config.PoolSize {
		return nil, fmt.Errorf("Redis minimum idle connections must be between zero and the pool size")
	}
	if config.ConnectTimeout <= 0 || config.OperationTimeout <= 0 {
		return nil, fmt.Errorf("Redis timeouts must be positive")
	}
	options, err := goredis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("REDIS_URL is invalid")
	}
	options.ClientName = "media2api-scheduler"
	options.MaxRetries = 1
	options.DialTimeout = config.ConnectTimeout
	options.ReadTimeout = config.OperationTimeout
	options.WriteTimeout = config.OperationTimeout
	options.ContextTimeoutEnabled = true
	options.PoolSize = config.PoolSize
	options.MaxActiveConns = config.PoolSize
	options.MaxConcurrentDials = config.PoolSize
	options.MinIdleConns = config.MinIdleConns
	options.MaxIdleConns = config.PoolSize
	options.PoolTimeout = config.OperationTimeout
	options.ConnMaxIdleTime = 5 * time.Minute
	options.ConnMaxLifetime = 30 * time.Minute
	options.PipelineReadBufferSize = 64 * 1024
	options.PipelineWriteBufferSize = 64 * 1024
	options.PipelinePoolSize = min(config.PoolSize, 4)
	client := goredis.NewClient(options)
	connectCtx, cancel := context.WithTimeout(ctx, config.ConnectTimeout)
	defer cancel()
	if err := client.Ping(connectCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect Redis: %w", err)
	}
	return client, nil
}
