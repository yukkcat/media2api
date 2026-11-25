# External Echo Provider Example

This is a deliberately small provider written outside the Media2API `internal/`
tree. It imports only the public `sdk/media`, `sdk/plugin`, and
`sdk/plugin/conformance` packages.

The example is deterministic and does not make network calls. It supports two
modes:

- `completed`: `SubmitWithHost` writes deterministic PNG bytes through the
  host and completes immediately;
- `accepted`: `SubmitWithHost` returns a remote operation, then
  `PollWithHost` writes the PNG bytes and completes it.

The provider also implements the stream-only `Submit`/`Poll`/`Reconcile`
compatibility methods. Those methods are useful for older SDK hosts and return
bounded output streams directly; a Media2API trusted Provider Bridge always
prefers the `*WithHost` methods, so Artifact IDs, URLs, object keys, and
durable metadata remain host-owned. `ReconcileWithHost` follows the same rule
and requires a previously observed remote operation.

The test host in `provider_test.go` is intentionally tiny: it copies each
source into a new reader and counts writes. A production host would stage the
bytes through the Artifact Transfer processor and object store. The example
never receives PostgreSQL, Valkey, credential, URL, or storage handles.

It is a compile and contract example, not a production provider or an
installation mechanism. The host still owns credentials, routing, retries,
Artifacts, and billing.

Run it from this directory:

```shell
go test ./...
```
