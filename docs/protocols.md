# Protocol Composition

> **Current-runtime notice (2026-11-16):** Protocol composition remains current,
> but finance and admission details later in this document are historical.
> There is no pricing, balance, billing, Provider Spend/Cost, or per-Key/model
> concurrency policy. Channel-wide concurrency is the only configurable work
> limit (`0` = unlimited). See the root [README](../README.md) for current scope.

Media2API composes caller-facing Client Protocols with independently selected
upstream Provider Protocols. It does not implement one converter for every
client/provider pair.

## Product scope

Media2API is an operator-managed image protocol gateway. It owns caller keys,
model aliases, routing, durable execution, provider credentials, Artifacts, and
non-monetary usage evidence. It does not own end-user registration, login,
balance, pricing, or charging.

OpenAI, Gemini, Unified Async, and bounded custom formats are protocol choices.
They do not create separate execution kernels.

The executable kernel is image-only. Although `video` is present in selected
API schemas and the canonical media-kind enum, this is a reserved contract
value, not a supported runtime capability. Intake rejects a video Job with
`422 unsupported_media_kind` before Model Revision resolution or durable
acceptance. A Model Revision or custom Provider Template
that declares video cannot enable the missing Host execution stages.

## Image protocol implementation (2026-09-24)

The OpenAI and Gemini names identify bounded image compatibility profiles in
this repository, not full implementations of either vendor API. Client and
Provider coverage are independent: accepting a field from a caller does not
prove that every upstream model can encode or honor it. The executable encoder,
capability planner, configured model, and upstream behavior all matter.

Keep four dimensions separate: Client versus Provider direction; image versus
future media kinds; vendor-shaped compatibility versus relay/platform
extensions; and built-in, declarative, trusted code, or future installable
delivery. A built-in Media2API implementation is not vendor certification.

The existing Provider revisions mix synchronous vendor-shaped image requests
with relay task acknowledgements (`id`/`task_id`/`status`), Poll, and optional
Cancel. The default `/images/tasks/{id}` and `/v1beta/tasks/{id}` paths are
Media2API relay assumptions, not documented here as official vendor endpoints.
Gemini also accepts additional image response envelopes and snake_case aliases.
Unified Async Jobs, URL input preparation, Artifact Ingress and Media2API Job
headers are platform contracts. Each Client submission creates a new Job;
clients do not supply an idempotency key to control acceptance or replay.

The source-backed field matrix and native envelope behavior are in
[协议实现范围](protocol-compatibility.zh-CN.md). Development-stage built-in
implementations are extended without migrating configured Channels or rewriting
frozen Jobs/Attempts. Distinct relay presentation remains follow-up work.

OpenAI now supports PNG/JPEG/WebP editing, JSON image URL/file references,
input_fidelity, moderation, variations and native SSE. Gemini supports native
conversation/configuration fields, fileData, imageSize and both synchronous and
streaming responses. Native response metadata survives completion recovery and
replay. Results that need bytes, including Base64 and final SSE images, use
verified Artifacts. With on-demand storage, an eligible non-streaming client
requesting URL delivery can instead receive the provider's original HTTP(S)
image URL without a byte download; that link expires on the provider's terms.
Inline bytes delivered as a platform URL still require a stored Artifact.
A bounded Redis progress cache relays provisional events independently of the
durable outcome.

## Composition model

```text
caller HTTP request
    -> Client Protocol Adapter: decode
    -> Canonical Request
    -> Public Model and immutable Model Revision
    -> bounded Model Revision Route Candidates
    -> strict Route Candidate priority tiers + deterministic weighted order
    -> credential-free Provider Capability Planner for each Channel
       -> UNSUPPORTED: skip Channel and retain exclusion evidence
       -> LOSSLESS: resolve the Channel's one current Credential
       -> freeze Channel and Credential together as one Route Snapshot
    -> all candidates unsupported: durable local rejection and canonical client error
    -> Provider Protocol Adapter: submit / poll / cancel
    -> Canonical Result and Artifacts
    -> Client Protocol Adapter: render result or error
    -> caller HTTP response, Job query, or webhook
```

With `N` Client Protocol Adapters and `M` Provider Protocol Adapters, the system
implements `N + M` protocol integrations, not `N * M` pairwise converters. The
first OpenAI-client-to-Gemini-provider tracer proves the composition seam; it
must not introduce an `OpenAIToGemini` Module.

## Module interfaces

| Module | Interface | Implementation hidden behind the seam |
| --- | --- | --- |
| Client Protocol | Decode a request into a Canonical Request; render a Job, Canonical Result, or canonical error | OpenAI/Gemini field names, native error envelopes, synchronous wait contract, async links |
| Image Kernel | Accept and advance one durable Canonical Request | Job identity, Attempt state, scheduling, recovery, Artifact ownership |
| Routing | Freeze one compatible Route Snapshot | Public Model mapping, bounded Route Candidate priority/weight/capability selection, then resolve the selected Channel's current Credential |
| Provider Protocol | Submit, poll, and cancel from one immutable execution snapshot; return classified outcomes | Provider payloads, authentication, remote task identity, response parsing |
| Artifact Ingress | Reserve, stream, validate, and publish caller input bytes as a stable Artifact ID | Raw/Base64 upload sessions, checksum, image metadata, expiry, replay |
| Input Preparation | Materialize remote URL descriptors before provider execution | HTTPS fetch policy, SSRF controls, staging, validation, retry, Job readiness |
| Artifact Projection | Render verified output as metadata, a platform URL, or bounded Base64; return an approved external URL only for eligible URL delivery | Object keys, storage Adapter, byte budgets, expiry |

Protocol Adapters do not own Job retry, scheduling, concurrency, storage,
usage recording, or route selection. Those behaviors remain behind the kernel
Modules so every protocol receives the same execution guarantees.

## Built-in Adapters and custom templates

OpenAI, Gemini, and Unified Async are built-in profiles backed by code Adapters.
Their implemented subsets have explicit multipart, Base64, error, status-code,
and lifecycle behavior; vendor-wide conformance is not implied.

The current Client Protocol identities are:

| Client Protocol | `client_adapter_revision` | `client_template_revision` |
| --- | --- | --- |
| OpenAI Images | `openai-images-client/v1` | empty |
| Gemini generateContent | `gemini-generate-content-client/v1` | empty |
| Unified Async | `unified-async/v1` | empty |
| Custom Client JSON | `custom-client-json/v1` | exact configured revision |

Intake freezes the complete tuple on every Job. Job query, Artifact Projection,
and cancellation require that exact identity as well as the
owning Tenant and Client Key. Another built-in protocol, another Adapter
revision, or another custom Template revision receives `job_not_found` and
cannot change the Job or its execution record. Retiring a
custom Template stops new Intake but keeps its exact revision available to
render historical Jobs. A retired custom route rejects every new authenticated
`POST` with `template_not_found` before model resolution, Job, or Outbox
creation. Existing Jobs remain available only through their query routes.

The current built-in Provider Protocol Adapter revisions are:

| Provider Protocol | `adapter_revision` | `template_revision` |
| --- | --- | --- |
| Fake test Adapter | `fake/v1` | empty |
| OpenAI Images | `openai-images-v1` | empty |
| Gemini generateContent | `gemini-native/v1` | empty |
| Trusted process-local Provider | `plugin/<id>/<version>` (reserved shape) | empty |

These values are exact immutable identities, not compatibility labels. The
same process catalog supplies both Route Candidate capability planning and
Provider Executor selection. Unknown revisions never fall back to a
protocol-wide implementation. Built-in code Adapters reject a non-empty
`template_revision`; declarative custom Provider Protocols use `custom-json/v1`
plus an exact, immutable Protocol Template revision. A trusted process-local
Provider is the other explicit `CUSTOM` form: `NewTrustedRevision` supplies
(or validates) the reserved `plugin/<id>/<version>` adapter identity and leaves
`template_revision` empty. It is registered at process startup, not installed
through this API or a database row.

The bounded declarative Provider Template Engine is implemented as
`custom-json/v1`. Migration `000021` stores each normalized definition and its
SHA-256 checksum. Every Worker and Operator replica starts with, then
periodically atomically refreshes, one complete catalog containing published
and retired revisions. A failed or malformed refresh retains the previous
complete catalog. A retired revision remains available for Poll, Cancel, and
Reconciliation of existing frozen Attempts; PostgreSQL route filtering and a
pre-insert row lock prevent it from becoming the Route Snapshot of a new
Attempt. The transactional control-plane store and the bounded Operator HTTP
lifecycle are implemented. This Provider Template capability does not itself
add a custom downstream Client Protocol HTTP surface.

Publication is intentionally not instantaneous across Worker replicas. If
PostgreSQL exposes a published custom Route Candidate before one Worker has
loaded its Provider Template revision, Routing reports
`PROVIDER_TEMPLATE_UNAVAILABLE` and returns a temporary unavailable result. It
does not look up or decrypt a Credential, submit upstream, or turn that rollout
gap into a permanent capability rejection. The safe operational order is:
publish the Provider Template, confirm a successful refresh on every Worker,
then enable a Route Candidate that references the revision.

The Client Protocol Template HTTP runtime is mounted at
`/v1/custom/{template_revision}/jobs` with `POST` create, `GET` query, and
`POST .../cancel` operations. It supports both `async` and bounded `sync`
presentation modes and uses the same Intake, Job Control, Native Bridge, and
Artifact Projection seams as the built-in adapters. The API role loads
published and retired Client Template revisions from the independent
PostgreSQL catalog at startup; therefore an unknown revision still fails closed
with `template_not_found`. Retired revisions remain readable for existing Jobs
but cannot accept new Jobs. The
transactional publication store is implemented,
and every API replica periodically compiles a complete replacement catalog
under a bounded timeout before atomically publishing it. Refresh failures keep
the last valid snapshot, and no Client Protocol request queries PostgreSQL.
The isolated Operator HTTP adapter now exposes authenticated, bounded draft
creation, optimistic draft replacement, publication, and retirement. Those
writes affect only the Client Template PostgreSQL catalog; API replicas adopt a
published or retired revision only after a successful off-request-path refresh.
The transition is therefore eventually visible. After the next catalog load
succeeds, a replica can continue serving its previous complete snapshot for at
most the configured refresh interval plus one refresh timeout. A failed,
timed-out, or malformed refresh deliberately preserves that old snapshot, so
there is no fixed propagation upper bound while the catalog cannot be loaded.
Operators must wait for a successful refresh on every API replica, or use a
controlled replica rollout, before assuming a publish or retire has reached
every replica.
This runtime catalog is deliberately separate from the Provider Template
catalog: Client Templates define a caller contract and live in API replicas;
Provider Templates define an upstream contract and live in Worker and Operator
replicas.

### Template management

#### Client Template management

The lifecycle contract is defined in `docs/api/operator.yaml`:

```text
POST /operator/v1/client-protocol-templates/drafts
PUT  /operator/v1/client-protocol-templates/{revision}/draft
POST /operator/v1/client-protocol-templates/{revision}/publish
POST /operator/v1/client-protocol-templates/{revision}/retire
```

Create and update bodies contain one complete declarative `definition`, an
`actor`, and an optional `reason`; update additionally requires the last
observed positive `expected_version`. Publish and retire require `actor` and
optionally `reason`. The Operator listener uses its own bearer token and bounded
admission gate. Catalog reads and route simulation remain read-only. These
Client Template lifecycle commands do not grant Intake or Provider execution
authority; other catalog resources, when enabled, use their own bounded command
contracts.

#### Provider Template management

The Provider lifecycle uses the same separately authenticated Operator listener
but an independent store, catalog, audit trail, and runtime refresh loop:

```text
POST /operator/v1/provider-protocol-templates/drafts
PUT  /operator/v1/provider-protocol-templates/{revision}/draft
POST /operator/v1/provider-protocol-templates/{revision}/publish
POST /operator/v1/provider-protocol-templates/{revision}/retire
```

The HTTP revision format is
`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`. Create/update validates one complete
bounded Provider Template definition; update requires the last observed
positive `expected_version`; publish and retirement record the required
operator `actor` and optional `reason`. The Provider Template lifecycle
commands themselves never grant Channel, Credential, Route Candidate, Client
Key, or provider-operation authority; those resources have separate bounded
creation contracts.

After publication, an operator must observe one successful Provider Template
Catalog refresh on every Worker before configuring or enabling a Route
Candidate that references the revision. Before that refresh, the old catalog
stays intact and a Worker reports temporary template unavailability without
reading credentials or contacting a Provider. Retirement is different: the
database immediately excludes the revision from new Route Candidate selection,
and Attempt preparation locks and revalidates it immediately before insertion.
This closes a concurrent route-selection/retirement window. The next catalog
refresh still retains the retired revision so existing frozen Attempts can
complete their provider lifecycle.

The Artifact Ingress surface is a shared kernel capability rather than a
pair-specific protocol. `POST /v1/artifacts/ingress` creates a Client-Key-scoped
session; `PUT .../content` streams raw or Base64 bytes through one staging,
checksum, and image-validation path. Unified Async inline `b64_json` delegates to
the same session. Unified Async can reuse
an existing `artifact_id`; OpenAI multipart edits and Gemini `inlineData` use
the shared ingress internally but expose no `artifact_id` request field.
A custom Client can map Artifact references only within its template contract.
URL sources become durable preparation descriptors. Job
acceptance writes a `PREPARING_INPUTS` Job and `PREPARE_INPUTS` scheduling
intent without performing network I/O. The Worker materializes each URL into
the same private Input Artifact model and publishes `EXECUTE` only after every
input is available. Unified Async URL inputs, OpenAI JSON edit `image_url`
references (including masks), and ordinary HTTPS Gemini `fileData.fileUri`
references use this seam. Provider-scoped OpenAI `file_id` and Google Files
references retain their native protocol and credential boundaries. New Adapters
and custom templates must use the preparation seam rather than fetch inside
request decoding.

A custom Client Protocol Template contains bounded declarative mappings from
caller JSON into a Canonical Request and from accepted, pending, succeeded,
failed, and canceled Job phases into caller JSON. It selects `async` or bounded
`sync` presentation and one Artifact Projection; it does not describe an
upstream task lifecycle.

A custom Provider Protocol Template uses one immutable revision containing
bounded declarative mappings for:

- request fields and constant headers;
- successful synchronous results;
- submit acknowledgements and remote operation identity;
- poll, cancel, and terminal status classification;
- canonical errors and retry hints.

Protocol Templates cannot execute scripts, read local files, access arbitrary
network destinations, reveal credentials, or bypass size and timeout limits.
Multipart bodies, nonstandard signing, streaming binary formats, and complex
callbacks require a code Adapter at the same seam.

## Async is an independent dimension

A Client Protocol controls how the caller observes completion:

- Unified Async returns a durable Job immediately and supports query, cancel,
  and durable signed webhook delivery when a callback is configured. A callback
  must include both `url` and a constrained `secret_ref`; unsigned delivery is
  rejected at Intake.
- OpenAI and Gemini native surfaces create the same Job, wait for a bounded
  interval, then render their native response.
- A native bridge timeout never cancels the Job.

A Provider Protocol independently controls how upstream work completes:

- a synchronous upstream can complete an async client Job immediately;
- a task-based upstream can return a Remote Operation for later Poll;
- a custom asynchronous Provider Template must define submit, poll, cancel, and
  status evidence.

The UI may present async as a selectable built-in protocol profile, but the
runtime treats its durable lifecycle as more than a JSON field mapping.

## Capability and loss policy

The Canonical Request is deliberately image-specific. V1 covers generation,
edit, variation, and upscale with prompt, negative prompt, input Artifact,
mask, output count, dimensions, aspect ratio, quality, and allow-listed provider
options.

Do not remove the Intake media-kind gate as part of configuring a video
Provider. Enabling video requires a versioned canonical video contract,
validated video input/output transfer and metadata probing, an explicit
scheduling/capacity policy, and caller response/rendering support. Until that
vertical path is complete, all new video submissions fail before Model
Revision lookup or Provider I/O.

An Adapter must never silently discard a meaningful requested capability. Each
Provider Adapter publishes an executable Provider Capability Profile for its
actual request encoder. During `Prepare`, a pure `CapabilityPlanner` evaluates
that profile for each bounded Channel Route Candidate before Credential
selection and Route Snapshot freeze. Its `CapabilitySnapshot` contains no
Credential identity, Attempt identity, or secret material, and it performs no
provider HTTP, Input Artifact read, remote-permit acquisition, or other
external I/O. The selected Provider Adapter repeats the same `PlanSubmission`
check defensively after the snapshot is frozen, so a caller cannot bypass the
loss policy by invoking the provider seam directly.
Provider-option names are evaluated deterministically and only allow-listed,
typed values can reach the encoder.

V1 uses a strict Loss Policy with exactly two decisions:

1. `LOSSLESS`: every requested field can be represented by the selected
   Provider Adapter, so execution may continue;
2. `UNSUPPORTED`: the first deterministic field issue is persisted with code
   `unsupported_provider_capability`, and no provider Submit is authorized.

Configured fallback and warning decisions are deliberately not available in
V1. A future fallback must be part of an immutable Model/Template revision and
must persist a warning in the Canonical Result; changing the default to best
effort inside an Adapter is forbidden.

An unsupported decision is local planning evidence, not a Provider Outcome.
It takes the dedicated durable path below without entering `SUBMITTING` or
`SUBMIT_RETRY_WAIT`:

```text
Attempt CREATED -> REJECTED
Job RUNNING -> FINALIZING -> FAILED
Execution usage -> recorded as a local rejection
```

The rejection is committed atomically with Attempt/Job events and a FINALIZE
Outbox item. Unified Async exposes the stable code and canonical field in Job
query results; OpenAI native renders HTTP `400` with `param`, and Gemini native
renders HTTP `400 INVALID_ARGUMENT`. The same frozen Route cannot repair this
request, so the kernel never retries it.

Provider-specific response fields are either normalized into the Canonical
Result, retained as redacted evidence, or deliberately omitted by a documented
projection. They never leak private provider task IDs through native client
responses.

## Routing model

```text
Client Key
    -> allowed Public Model
    -> immutable Model Revision
    -> bounded Model Revision Route Candidates
    -> strict priority tiers + deterministic weighted order
    -> compatible Channel (Provider Protocol + base URL)
    -> one current Channel Credential
    -> upstream model ID
```

A Route Candidate belongs to one Model Revision and one Channel. It stores route
priority/weight, compatibility, Adapter revision, Protocol Template revision,
and upstream model ID. It does not bind a separate Key or concurrency limit. A
Channel owns one current Credential and an endpoint-wide concurrency limit.
The immutable Attempt ID seeds the deterministic Route Candidate order, so
replicas do not coordinate through a random query or mutable counter. One
Attempt always freezes the selected Channel, Credential, upstream model, and
revisions before Submit. A bounded health/Cooldown snapshot and exact `Retry-After` deadline are
already used as routing hints; they cannot reroute an existing Attempt. A
permit-availability diagnostic hint remains future work, and final permit
acquisition is still authoritative.

Client Keys authenticate callers and constrain model access. They are not
end-user accounts. A Client Key has no price, balance, backlog, or concurrency
setting; execution capacity is controlled by the selected Channel's total
concurrency limit. Usage facts are recorded for operational reporting only.

## Capability matrix

The matrix records executable behavior, not intended marketing compatibility.

| Client surface | Fake provider | OpenAI provider | Gemini provider | Custom provider |
| --- | --- | --- | --- | --- |
| Unified Async | Implemented | Verified composition tracer | Verified composition tracer | Provider Template runtime; composition coverage pending |
| OpenAI native | Implemented Adapter; HTTP tested | Verified route tracer | Verified composition tracer | Provider Template runtime; composition coverage pending |
| Gemini native | Implemented Adapter; HTTP tested | Verified composition tracer | Verified composition tracer | Provider Template runtime; composition coverage pending |
| Custom Client Protocol template | Runtime and catalog implemented | Verified composition tracer | Verified composition tracer | Composition coverage pending |
| Custom synchronous Client Protocol template | Runtime and catalog implemented | Verified composition tracer | Verified composition tracer | Composition coverage pending |

The OpenAI and Gemini Provider Adapters currently support bounded Submit,
classified synchronous completion, remote-operation detection, Poll, and
optional Cancel. These Provider lifecycle paths include relay extensions;
their existence is not evidence that an official image endpoint exposes a task
API. Full crash reconciliation and provider conformance remain production
gates. Unified Async, OpenAI Images generation/editing/variations, and Gemini
generateContent/streamGenerateContent are implemented Client Protocol Adapters.
Every accepted Client POST creates a new durable Job. `Idempotency-Key` is not
used to look up, replay, or reject a generation request, including when the
same value is sent with a changed body. Native synchronous responses wait
without a waiter-count ceiling; the configured
wait timeout or caller disconnect never cancels the Job or releases Provider
Spend. Gemini preserves model-role
history, interleaved text/images, imageSize and native response semantics. Only
the simple representable subset can cross to another provider protocol; native
fields never disappear during routing. See the linked field matrix. Unified
Async inline Base64 input is accepted only within the configured decoded-byte
and process in-flight budgets. Fetchable HTTPS URL inputs from Unified Async,
OpenAI JSON edits, and Gemini `fileData` enter the durable `PREPARING_INPUTS`
path and do not become `QUEUED` until every input is fetched, validated, and
published as an Input Artifact.

## Verified built-in composition tracers

The first end-to-end composition tracer is verified in hosted PostgreSQL CI:

```text
POST /v1/images/generations using OpenAI JSON
    -> OpenAI Client Protocol Adapter
    -> Canonical Request
    -> first compatible Gemini Route Snapshot from the bounded candidate set
    -> existing Gemini Provider Protocol Adapter
    -> Canonical Result and verified Artifact
    -> OpenAI response renderer (`url` or `b64_json`)
```

The same PostgreSQL composition harness proves that the unchanged OpenAI Client
Protocol Adapter selects the OpenAI Provider Adapter when only the
database-backed Channel, Credential, model, and Route configuration changes.
It also drives Gemini JSON through the Gemini Client Protocol Adapter and
selects either the OpenAI or Gemini Provider Adapter with the same database-only
route change. Finally, it drives Unified Async creation through both Provider
Adapters, verifies the immediate durable `202`, queries the succeeded Job, and
downloads the verified Artifact through the bounded Base64 projection. It also
drives a bounded custom synchronous Client Template through both Provider
Adapters. No pairwise converter is involved.

Each PostgreSQL tracer sends native JSON through a real HTTP Client Adapter,
authenticates one Client Key, persists the Canonical Request and execution
identity, freezes a database-backed Route and encrypted Credential, calls the
selected protocol-native mock through the production Provider Adapter,
validates and stores its PNG as an Artifact, finalizes the execution result,
and verifies the client-native Base64 response. The tests intentionally drive the
durable execution actions directly; Scheduler, Redis projection, leases, and
Worker dispatch have their own integration suites and do not own protocol
conversion.

The full requirement-to-test mapping and runnable commands are published in
[conformance.md](conformance.md).
