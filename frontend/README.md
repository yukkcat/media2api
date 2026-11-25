# Media2API Frontend

The Operator console is a React, TypeScript, and Vite application. It uses the
Operator API and is served by the Go application in production.

## Development

Use Node.js 22 and pnpm 10.13.1:

```sh
pnpm install --frozen-lockfile
pnpm dev --port 5174
```

Vite binds to `127.0.0.1`. The local backend and API proxy configuration are
documented in [local development](../docs/local-development.zh-CN.md).

## Checks

```sh
pnpm check:generated
pnpm typecheck
pnpm lint
pnpm test
pnpm build
pnpm test:browser
pnpm test:image-e2e
```

Operator API types are generated from [`docs/api/operator.yaml`](../docs/api/operator.yaml)
with `pnpm generate`; do not maintain a separate hand-written API schema.
`pnpm build` writes `dist/`, which Docker packages into the Go application.

## Source Layout

- `src/app/`: application shell, session, navigation, and theme.
- `src/features/`: operator workflows grouped by product area.
- `src/shared/`: reusable API, state, and UI components.
- `scripts/`: API generation and local verification utilities.

See [frontend architecture](../docs/frontend-architecture.zh-CN.md) and
[frontend design system](../docs/frontend-design-system.zh-CN.md) for current
implementation boundaries.
