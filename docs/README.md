# 文档索引

根目录 [README](../README.md) 介绍项目定位、支持协议和快速启动。
[English index](README.en.md) | 简体中文。

## 开始使用

- [本地开发](local-development.zh-CN.md)：开发环境、角色启动和排障。
- [部署](deployment.md)：Docker Compose 安装、升级、启停和日志。
- [测试运行](test-run.zh-CN.md)：API Key、调用格式、模型和渠道。
- [插件源](plugin-sources.md)：远程协议资料、版本包和同步流程。

## 协议与 API

- [协议组合](protocols.md)：Client、Provider、路由和任务之间的关系。
- [协议转换](protocol-translation.md)：请求、中间态、上游执行和结果返回。
- [协议兼容性](protocol-compatibility.zh-CN.md)：当前支持的入口、字段和能力边界。
- [插件目录](plugins.md)：内置协议、插件版本和执行器约束。
- [插件文档契约](plugin-documentation-work-contract.md)：插件资料字段和渲染约定。
- [插件与 SDK](sdk.md)：声明式插件、可信执行器和 SDK 边界。
- [API 契约](api/)：OpenAPI、平台图片、OpenAI、Gemini 和 Operator 契约。

## 架构与开发

- [架构总览](architecture.md)：运行角色、领域边界和图片任务生命周期。
- [执行生命周期](execution.md)：任务、Attempt、Provider 执行和结果交付。
- [调度](scheduling.md)：队列、租约、重试和并发控制。
- [接单与输入准备](intake.md)：请求受理、Key 策略和 Artifact 输入。
- [一致性测试](conformance.md)：Client/Provider 组合和契约覆盖。
- [负载测试](loadtest.zh-CN.md)：图片任务负载测试工具和运行方法。
- [渠道模型流程](channel-model-workflow.zh-CN.md)：模型映射和路由配置。
- [前端架构](frontend-architecture.zh-CN.md)：控制台组件和数据边界。
- [前端设计系统](frontend-design-system.zh-CN.md)：视觉令牌、组件和样式约定。
- [前端开发](../frontend/README.md)：开发、测试和构建命令。

历史设计、审查和一次性验收文档不属于当前仓库索引；本地归档不纳入版本控制。
