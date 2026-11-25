# Image Protocol Conformance

Conformance tests check that Client and Provider adapters compose through the
shared image contract, durable Job lifecycle, artifact processing, and native
response projection. They use deterministic local HTTP providers; passing them
does not establish availability or behavior for a paid supplier account.

## Coverage

The Go suite covers OpenAI Images, Gemini `generateContent`, Unified Async, and
bounded custom JSON clients with built-in Provider adapters. Related integration
tests cover image edits, template mappings, storage, route snapshots, and job
recovery. The PostgreSQL composition cases live under
`internal/platform/postgres/`; adapter-specific request and response tests live
with their protocol packages.

The suite checks request normalization, provider-native encoding, capability
handling, error mapping, image persistence, and client-native result rendering.
It does not claim conformance for video, arbitrary executable plugins, or
provider operations that are not implemented by the selected adapter.

## Running Checks

Run the Go unit and package tests with:

```sh
go test ./...
```

Database-backed tests require the PostgreSQL and Redis test services configured
for the repository. See [load-test and integration setup](loadtest.zh-CN.md) for
the supported environment variables and Compose topology. The frontend API
contract and browser checks are listed in the [frontend development guide](../frontend/README.md).
