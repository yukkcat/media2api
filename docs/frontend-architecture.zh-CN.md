# Media2API 前端架构

管理控制台使用 React、TypeScript、Vite、React Router 和 TanStack Query。它通过
Operator API 读取和修改管理配置；生产环境由 Go 应用提供构建后的静态资源。
前端不单独拥有业务数据库或执行上游图片任务的权限。

## 目录职责

- `frontend/src/app/`：应用壳层、路由、会话和主题。
- `frontend/src/features/`：按渠道、模型、插件、媒体和系统设置等工作流组织页面。
- `frontend/src/shared/`：API 传输、通用状态、可复用控件和基础组件。
- `frontend/src/styles/`：主题令牌、全局样式和应用壳层样式。
- `frontend/scripts/`：API 类型生成及本地验证工具。

Feature 页面组合共享 API 和 UI 能力，不直接依赖其他 Feature 的实现细节。管理请求、
错误呈现和写入保护通过共享模块维护，避免各页面建立不同的网络或状态策略。

## 数据与 API

Operator API 类型以 [`docs/api/operator.yaml`](api/operator.yaml) 为契约源。进入
`frontend/` 后运行 `pnpm generate` 更新生成代码，并用 `pnpm check:generated` 检查一致性。
图片调用仍通过公开 Client API；管理令牌和 Client Key 属于不同的认证边界。

开发服务代理和测试命令见[前端开发指南](../frontend/README.md)及[本地开发](local-development.zh-CN.md)。
