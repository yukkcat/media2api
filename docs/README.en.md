# Documentation Index

The root [README](../README.en.md) explains the project, supported protocols,
and quick start. Some product and operations documents are Chinese-only.

## Get Started

- [Local development (Chinese)](local-development.zh-CN.md): development setup and troubleshooting.
- [Deployment (Chinese)](deployment.md): Compose installation and lifecycle.
- [Test run (Chinese)](test-run.zh-CN.md): client keys, protocols, models, and channels.
- [Plugin sources](plugin-sources.md): remote protocol packages and synchronization.

## Protocols and APIs

- [Protocol composition](protocols.md): Client, Provider, routing, and job boundaries.
- [Protocol translation](protocol-translation.md): requests, the image contract, providers, and responses.
- [Compatibility reference (Chinese)](protocol-compatibility.zh-CN.md): supported operations and limits.
- [Plugin catalog](plugins.md): bundled protocols, package versions, and executor constraints.
- [Plugin documentation contract](plugin-documentation-work-contract.md): plugin metadata and rendering rules.
- [Plugin SDK](sdk.md): declarative plugins, trusted executors, and SDK boundaries.
- [API contracts](api/): OpenAPI contracts for platform images, OpenAI, Gemini, and Operator APIs.

## Architecture and Development

- [Architecture](architecture.md): runtime roles, domain boundaries, and image job lifecycle.
- [Execution lifecycle](execution.md): jobs, attempts, provider execution, and artifact delivery.
- [Scheduling](scheduling.md): queues, leases, retries, and concurrency control.
- [Intake and input preparation](intake.md): request admission, key policies, and artifact input.
- [Conformance tests](conformance.md): Client/Provider compositions and contract coverage.
- [Load testing (Chinese)](loadtest.zh-CN.md): load-test tools and operation.
- [Channel model workflow (Chinese)](channel-model-workflow.zh-CN.md): model mapping and routing.
- [Frontend architecture (Chinese)](frontend-architecture.zh-CN.md): console components and data boundaries.
- [Frontend design system (Chinese)](frontend-design-system.zh-CN.md): tokens, components, and styling.
- [Frontend development](../frontend/README.md): development, tests, and build commands.

Historical design notes, reviews, and one-off acceptance reports are not part of
the versioned documentation set. Any local archive is ignored by Git.
