# Media2API Architecture

Media2API is a self-hosted image protocol gateway. Client and provider adapters
translate their native formats through a shared image contract and durable job
execution path. The system does not own end-user accounts, balances, or billing.

## Boundaries

- PostgreSQL stores configuration, accepted Jobs and Attempts, execution events,
  and artifact metadata.
- Valkey/Redis coordinates scheduling and leases and holds rebuildable runtime
  projections.
- The selected local or cloud object store holds image bytes.
- Client adapters own caller authentication, request decoding, and native
  response projection.
- Provider adapters own supplier-specific request encoding, execution, and
  response decoding.
- The shared image contract carries protocol-independent requests and results
  between adapters.

## Request Flow

```text
Client request
  -> authenticate and decode with the Client adapter
  -> normalize and admit an ImageRequest
  -> resolve the active Model Revision and route candidates
  -> freeze a Channel, credential, provider adapter, and template snapshot
  -> schedule an Attempt under the Channel concurrency policy
  -> execute through the Provider adapter
  -> persist or reference output images according to the storage policy
  -> project the result through the original Client adapter
```

Each accepted generation request creates a new Job. The active Model Revision
controls routing for new requests; an accepted Attempt retains its selected
configuration while it runs or recovers. Route priority orders candidates and
weight selects among candidates at the same priority. Channel concurrency is
the configurable limit shared by routes through that Channel.

## Runtime Areas

The API handles public image requests and Operator requests. Scheduler and
Worker roles dispatch and execute durable work. Reconciliation repairs or
resumes work from PostgreSQL facts, while Valkey/Redis provides coordination
state that can be rebuilt. The Operator control plane manages configuration and
does not execute provider image requests.

Image bytes are stored only when required by the response protocol, a requested
transformation, or the configured save policy. Protocol adapters decide which
response formats they can express; storage behavior is described in
[protocol translation](protocol-translation.md).

## References

- [Protocol composition](protocols.md)
- [Protocol translation](protocol-translation.md)
- [Intake](intake.md)
- [Execution lifecycle](execution.md)
- [Scheduling](scheduling.md)
- [Public API contracts](api/)
