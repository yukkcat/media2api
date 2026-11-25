# External Echo Client Example

This is a small caller-facing Client Protocol written outside the Media2API
`internal/` tree. It imports only the public `sdk/media`, `sdk/plugin`, and
`sdk/plugin/conformance` packages.

The JSON request is intentionally tiny and maps to the image Canonical Request.
The response renderer emits artifact identities only; the host remains the
authority for URLs, Base64 projections, authentication, Job creation, and
response limits.

Run it from this directory:

```shell
go test ./...
```
