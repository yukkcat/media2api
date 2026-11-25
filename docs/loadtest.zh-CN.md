# 集成测试与负载测试

本页列出仓库提供的测试入口。涉及图片任务的命令会向目标服务创建任务；执行前确认
API 地址、接入 Key、模型路由和目标渠道均属于测试环境。

## Go 测试

运行单元和包测试：

```sh
go test ./...
```

需要 PostgreSQL 与 Redis 的集成测试：

```sh
make integration
```

集成测试读取 `MEDIA2API_TEST_DATABASE_URL` 和 `MEDIA2API_TEST_REDIS_URL`。没有这两个
服务地址时，数据库集成测试会跳过。Compose 依赖服务的启动方式见[本地开发](local-development.zh-CN.md)。

## 隔离图片验收

Linux 和 CI 可以使用自动化 Compose 启动器：

```sh
bash scripts/acceptance-compose.sh
```

该脚本创建隔离 Compose 项目和 Fake Provider，执行后清理容器、网络与数据卷。需要保留
环境排查时设置 `MEDIA2API_ACCEPTANCE_KEEP_COMPOSE=1`，只应在可丢弃的环境中使用。

已有隔离 Compose 环境也可以单独运行验收客户端。先设置测试 Client Key：

```sh
export MEDIA2API_ACCEPTANCE_TOKEN='<test-client-key>'
go run ./cmd/media2api-acceptance --requests 20 --concurrency 5 --report json
```

该工具默认向 `http://127.0.0.1:8080/v1/jobs` 提交请求，并读取 Fake Provider 的统计。
使用 `--url`、`--provider-stats-url`、`--body-file` 可覆盖默认目标和请求体。

## HTTP 负载客户端

`media2api-loadtest` 对已启动的 HTTP 服务发送有界并发请求。请求体可选，指定后每个
请求会提交一份独立任务：

```sh
export MEDIA2API_LOADTEST_TOKEN='<test-client-key>'
go run ./cmd/media2api-loadtest \
  --url http://127.0.0.1:8080/v1/jobs \
  --body-file docs/examples/loadtest-job.json \
  --requests 100 \
  --concurrency 20 \
  --report json
```

工具支持 `--method`、`--auth-header`、重复的 `--header`、`--timeout`、
`--max-response-bytes` 及 `--report text|json`。输出包含完成数、状态码、延迟分位数、
请求速率和最多五条错误摘要。它只控制客户端并发，不证明 Provider 同时执行数量；
需要评估上游执行并发时，同时观察 Fake Provider 或目标渠道的实际统计。

`make loadtest LOADTEST_ARGS="--body-file docs/examples/loadtest-job.json --requests 100 --concurrency 20"`
是相同工具的 Make 入口。负载客户端不会启动服务、准备数据库或选择渠道。
