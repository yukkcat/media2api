# Durable Execution and Artifact Completion

> This document preserves earlier execution design details. Settlement,
> Provider Spend/Cost, and per-Key/model permit references are historical and do
> not describe the current runtime. Finalization records task/result state and
> usage only; Channel-wide concurrency is the configurable work limit (`0` = unlimited).
> Current routing and scheduling behavior is described in [scheduling.md](scheduling.md).

This document describes the implemented Phase 1B Execution Module slice. It
covers durable Attempt preparation, immutable provider routing, Provider Health
Snapshot capture, Channel permit ordering, one provider Submit exchange, Poll,
remote Cancel, durable Artifact Completion, and idempotent finalization. The
bounded Worker loop and
OpenAI/Gemini outbound image adapters are wired and exercise these seams at
runtime. The Provider Resolver activates an adapter only when an encrypted
current Key is available. New Submit additionally requires an active Channel
with a configured current Key; existing Poll, Cancel, and Reconciliation may
use the exact frozen Key identity after the Channel changes. Unusable or missing
identity/secret material delays the Attempt with a safe unavailable outcome. Provider Evidence
Reconciliation for `SUBMITTING` and `AMBIGUOUS` Attempts is wired through the
same immutable Route. Repeated unknown evidence uses bounded deterministic
backoff within a 30-minute confirmation deadline. Unknown results without a
lookup path wait until that deadline, then fail delivery without resubmitting.
Historical `REVIEW_REQUIRED` execution records are resumed by migration 81; the
local CLI remains available for legacy parked records. The
OpenAI Images and Gemini inbound protocols now present this same durable
execution through one separately bounded synchronous bridge. Settlement Repair
is wired as a separate bounded recovery slice for `FINALIZING` Jobs whose
`EXECUTE` Outbox was lost or left stuck. It never calls a Provider, creates a
new Attempt, or charges again. Artifact retention and state-aware staging/
multipart cleanup are also wired as a separate bounded Reconciliation slice;
orphan adoption before `BeginCompletionHandoff` and production fault validation
remain follow-up work. Terminal remote-permit Reconciliation is also wired as a
separate bounded cleanup slice. Submit outcomes also append immutable Provider
Health Observations in the same PostgreSQL transaction; a Scheduler projects
them to Redis/Valkey for new-Attempt cooldown decisions.

## Authority and ordering

PostgreSQL is the only authority for whether an Attempt may call a provider.
An action lease only owns local work, and Redis permits only bound remote
capacity. Neither can authorize spend without the PostgreSQL compare-and-swap.

```text
reserve Work Item + action lease
  -> Prepare in PostgreSQL
     -> reject stale work, consume terminal work, or plan a new Attempt
     -> capture the bounded Provider Health Snapshot outside the Job lock
     -> load a bounded set of active Channel Route Candidates
      -> skip cooling Route Candidates and their Channel current-Key identities from that Snapshot
     -> deterministically order strict priority tiers by configured weight
     -> run the credential-free Capability Planner for each Channel
        -> skip UNSUPPORTED Channels and retain exclusion evidence
         -> on the first LOSSLESS candidate, resolve that Channel's current Key
        -> if all inspected Channels are unsupported, persist a local rejection
      -> freeze the selected Route Candidate, Channel, current Key, limits, adapter/template
        revisions, upstream model, and provider idempotency key in the Attempt
     -> QUEUED Job becomes RUNNING
     -> append Job event + Attempt event + Outbox
  -> resolve the frozen Provider Adapter for SUBMIT
  -> evaluate its pure Provider Capability Profile
     -> if UNSUPPORTED, atomically move CREATED -> REJECTED and
        RUNNING -> FINALIZING, append events + Outbox, and skip permits/Submit
     -> if LOSSLESS, continue
  -> generate Submit-authorization event identities
   -> atomically acquire Tenant + Client Key + Public Model + Channel permits
      for the Attempt ID
  -> AuthorizeSubmit in PostgreSQL
     -> recheck Job and Attempt status/version and cancellation
     -> CREATED or SUBMIT_RETRY_WAIT becomes SUBMITTING
   -> idempotently reacquire the same bounded permits as an epoch fence
  -> perform exactly one provider Submit exchange
   -> validate the closed provider outcome
   -> append a Provider Health Observation in the same PostgreSQL outcome transaction
   -> if ACCEPTED, commit the Remote Operation and schedule Poll
   -> if COMPLETED, run Artifact Completion
      -> atomically persist a Completion Handoff with deterministic staging
         keys, stable output Artifact IDs, and transition Attempt to
         COMPLETION_PENDING and Job to STORING_ARTIFACTS
      -> stream each transient output into its reserved private staging key
      -> verify bytes, MIME, checksum, size, and image dimensions in one
         bounded pass, then record that output's evidence in the Handoff
      -> execute TRANSFER from PostgreSQL + Object Store evidence only
     -> atomically publish each staging key to its immutable Artifact key
     -> transition every Artifact to AVAILABLE with a versioned event
     -> atomically persist the provider-independent Result, mark the Attempt
        SUCCEEDED, move the Job to FINALIZING, and append events + Outbox
  -> release permits only when that durable outcome proves it is safe
  -> Worker may then acknowledge or delay the action lease
  -> for a terminal Attempt, run FINALIZE as another bounded action
     -> lock Job, Attempt, Provider Spend Reservation, and Client Key Budget
     -> optionally lock Hold and Credit Account for Standalone Billing
     -> resolve known, zero, or unknown Provider Cost from durable evidence
     -> atomically record Provider Cost, resolved Provider Spend, terminal Job,
        events, and optional customer Settlement
```

All identities needed before Submit authorization are generated before permit
acquisition. Failure to generate them therefore cannot strand newly acquired
capacity. Once permits have been acquired, an authorization conflict or any
database uncertainty retains them: another Worker may have won the durable CAS.

After authorization, Submit repeats the same atomic Permit acquisition before
the provider exchange. In an unchanged epoch this observes the existing
Attempt membership. If Redis was lost or a rebuild started between admission
and authorization, the second check fails closed or joins the rebuilt
membership before any upstream request. A failed second check leaves the
durable `SUBMITTING` Attempt for reconciliation and never retries Submit as if
the provider outcome were known.

The PostgreSQL integration test
`TestPostgresProviderAcceptanceCommitSurvivesWorkerRestart` exercises the
narrower committed-acceptance window: the database transaction records the
remote operation, the caller then receives an injected Worker-crash error, and
a fresh Execution Module resumes at `POLL` without another `SUBMIT`. The
permit remains held until the recovered terminal poll is committed, then is
released once.

The same restart boundary is covered after the later durable completion steps:

- `TestPostgresArtifactAvailabilityCommitSurvivesWorkerRestart` injects a
  failure after one output is committed `AVAILABLE`; recovery resumes at
  `TRANSFER`, reuses the existing Artifact IDs and staging evidence, and
  releases the remote permit exactly once.
- `TestPostgresCompletionCommitSurvivesWorkerRestart` injects a failure after
  the Completion transaction commits; recovery resumes at `FINALIZE` and
  replays Provider Cost and permit reconciliation idempotently.
- `TestPostgresFinalizeCommitSurvivesWorkerRestart` injects a failure after
  optional Standalone Settlement commits; repeated `FINALIZE` calls return the
  durable result without a second Hold capture, ledger entry, Provider Cost,
  or Provider Spend mutation.

These are database-gated integration tests. Without
`MEDIA2API_TEST_DATABASE_URL`, they are intentionally skipped; a hosted
PostgreSQL run is still required before claiming crash safety in production.

The provider call happens only after the Attempt is durably `SUBMITTING`. If the
Worker crashes during the call, or if outcome persistence fails, ordinary
Workers do not Submit that Attempt again. `PlanReconcile` inspects only that
durable Attempt and provider evidence. It may authorize the same Attempt for
Submit again only after a complete provider response proves `NOT_ACCEPTED` and
zero Provider Liability.

## Preparation and immutable snapshots

`Prepare` locks the Tenant Job and compares the Work Item version with the
authoritative Job version. Older work returns `ErrWorkSuperseded`; a Work Item
ahead of PostgreSQL fails closed; a terminal Job returns a consumed plan.

For a new Attempt, route candidate resolution, capability planning, current-Key
resolution, and Attempt creation happen in the same transaction that moves the
Job from `QUEUED` to `RUNNING`. The shared Routing Module evaluates at most
`RouteCandidateLimit` active Channel candidates (default `16`, hard maximum
`64`). Its PostgreSQL Candidate Repository reads one additional metadata row
only to report whether the bounded set was truncated. The in-memory Routing
Policy exhausts lower numeric priority tiers first and applies configured
weight only inside an equal-priority tier. Its stable Attempt-ID seed makes the
order deterministic across replicas without a shared counter, database random
ordering, or global lock.

The Capability Planner receives a credential-free `CapabilitySnapshot` with
only Channel/provider mapping metadata and the Canonical Request. It does not
decrypt Credentials, read input Artifacts, acquire permits, or perform provider
I/O. Unsupported Channels are skipped. For the first lossless Channel, the
Module reads that Channel's one current active Credential. Credentials are not
a routing tier: there is no Key pool, Credential priority, Credential weight,
or Key round-robin. If the current Key is cooling or unavailable, that Channel
is unavailable for this Attempt and the Module may evaluate the next model
Route Candidate. Only then are the exact Channel and current Credential frozen
together in the Attempt.
If every inspected Channel is unsupported, the first viable Channel/Credential
combination is kept only as a durable identity, the Attempt is locally rejected,
and every Channel exclusion is recorded before a `FINALIZE` Outbox is written.
Poll and reconciliation must reuse the frozen snapshot rather than reroute an
active remote operation.

The read-only `media2api route simulate` command uses the same Routing Module,
Candidate Repository, built-in Adapter revision catalog, and deterministic seed
contract. It reports the bounded decision evidence without creating an Attempt,
decrypting a Credential, acquiring a permit, or contacting a Provider. A
simulation is diagnostic evidence, not a Route reservation.

Attempt creation evidence includes the routing policy revision and each
excluded Channel's stable identity, priority, weight, Adapter/template revision,
and client-safe capability issue. It never includes a Credential secret.

A Model Revision Route therefore belongs to a Channel, not to one Credential.
Adding or rotating a provider Key changes only the Channel's current execution
identity and does not duplicate model routes. Route priority and weight are
the only routing controls. Historical Credential rows remain for frozen
Attempts and recovery; they are never selected for new work.

Concurrent preparation is serialized by the Job row. The PostgreSQL integration
test starts 32 callers and proves that one creates the Attempt while 31 observe
superseded work.

## Lifecycle-aware Provider resolution

The Worker never asks a Resolver for an unqualified adapter. It supplies the
operation purpose together with the immutable Attempt execution snapshot:

| Purpose | Required configuration | Meaning |
| --- | --- | --- |
| `SUBMIT` | Channel `ACTIVE` and current Key configured | A new provider exchange may be created |
| `POLL` | Frozen Channel/Key identity | Inspect the Attempt's known Remote Operation |
| `CANCEL` | Frozen Channel/Key identity | Address that same Remote Operation |
| `RECONCILE` | Frozen Channel/Key identity | Investigate that same Attempt; never Submit |

Disabling a Channel is therefore a traffic-control action, not evidence that
previously accepted provider work disappeared. It cannot release remote permits
or Provider Spend. Recovery always uses the Channel/current-Key identity and
protocol frozen on the Attempt; it never selects a new route. Deletion, lookup
failure, identity mismatch, protocol drift, missing secret material, and
decryption failure all remain closed failures. The legacy
Resolver method is treated as `SUBMIT`, so callers cannot accidentally bypass
the active-status gate.

## Capability planning and strict loss policy

During `Prepare`, each Channel Route Candidate is evaluated by a registered pure
`CapabilityPlanner` before a Route Snapshot is frozen. After selection, the
frozen Provider Adapter evaluates the same `PlanSubmission` seam defensively
before remote permits, Submit authorization, Input Artifact reads, or provider
HTTP. Every decision is a deterministic local calculation over an immutable,
credential-free Capability Snapshot. It must not be represented as a Provider
Outcome because no upstream exchange has occurred.

V1 accepts only `LOSSLESS` or `UNSUPPORTED`. An unsupported decision identifies
the first stable canonical field using `unsupported_provider_capability`. The
Execution Module commits it through a dedicated transaction:

| Decision | Attempt transition | Job transition | Permits | Provider liability | Next action |
| --- | --- | --- | --- | --- | --- |
| `LOSSLESS` | unchanged `CREATED` | unchanged `RUNNING` | Not yet acquired | None | Continue to permit acquisition and Submit authorization |
| `UNSUPPORTED` | `CREATED -> REJECTED` | `RUNNING -> FINALIZING` | Never acquired | None | Finalize failure and release Provider Spend |

`UNSUPPORTED` does not reuse `SubmissionNotSent`: retrying the same immutable
Route cannot make an unrepresentable field lossless, so it must never enter
`SUBMIT_RETRY_WAIT`. Finalization records no Provider Cost and releases the
Provider Spend reservation. OpenAI, Gemini, and Unified Async render the same
persisted code/field through their own error envelopes.

Provider Adapters call the same planner defensively when `Submit` is invoked
directly, but the production Execution Module owns the durable rejection path.
Configured lossy fallbacks are not implemented; any future fallback must be
immutable policy and must produce a durable Canonical Result warning.

The immutable built-in catalog provides exact-revision planners for `FAKE`,
`OPENAI`, and `GEMINI`. There is no protocol-level or Adapter-level fallback.
`CUSTOM` routes remain fail-closed until a versioned custom planner/template is
explicitly registered; an unknown revision never becomes an implicit
best-effort mapping.

## Provider Health and cooldown decisions

Health is consulted only while deciding whether to create a **new** Attempt. The
Worker first reads each bounded Route Candidate and its Channel current-Key
target from the current Provider Health epoch, then releases the Redis
connection before taking the PostgreSQL Job lock. The Routing Module evaluates
that immutable Snapshot together with fresh catalog metadata. A missing target
means healthy; a missing, rebuilding, stale, or malformed epoch means the
preparation fails closed and the Work Item is delayed. Redis/Valkey I/O never
occurs inside the Job lock transaction.

If every lossless candidate is cooling, `Prepare` returns a typed
`RouteCooldownError` containing the exact earliest `RetryAt`; the Worker delays
the same Work Item until that time without creating an Attempt, acquiring a
Remote Permit, reading input bytes, or contacting a Provider. A compatible
candidate with an available current Key can still be selected even when another
candidate is cooling. Health does not inspect or reserve capacity: the final
bounded Remote Permit acquisition remains atomic and authoritative.

The outcome-to-observation policy is deliberately narrow:

| Durable Submit outcome | Observation | Projection effect |
| --- | --- | --- |
| `ACCEPTED` or synchronous `COMPLETED` | `RECOVERED / ROUTE` | Clears Channel/current-Key failure state |
| `rate_limited` or `authentication` | Current-Key failure | Cools the Channel's current Key, making that Channel unavailable for new Attempts |
| `transport`, `provider`, or Adapter `internal` | Channel-scoped failure | Cools the Channel for new Attempts |
| `invalid_request` or `canceled` | No observation | No health change |

Observations have a unique source Attempt event and a monotonic database
sequence. The Scheduler projects them with sequence-aware Lua, so duplicate or
out-of-order delivery cannot roll a target backward. The default policy is a
two-second base cooldown, five-minute exponential ceiling, fifteen-minute
`Retry-After` ceiling, ten-minute failure window, and twenty-five-hour
projection TTL. A Channel policy may disable cooldown or set a fixed cooldown
duration. Poll, Cancel, Reconciliation, Artifact transfer, and finalization do
not clear a failure produced by an independent Submit; they continue on the
frozen Route Snapshot.

Cooldown is temporary route avoidance, not a full circuit breaker: there is no
half-open probe state. When every compatible route for a model is cooling,
`Prepare` delays the same Job until the earliest cooldown deadline; it does not
consume another Submit authorization. The next Attempt then evaluates routing
and health again. A downstream Client Key is never cooled.

## Retry budget and route scope

The retry budget belongs to the durable Job for one logical model request. The
Job freezes the retry switch and retry count from its first selected Channel;
changing Channels later does not change or reset that budget. The count is the
number of additional Submit authorizations after the first, accumulated across
all Channels. `0` disables additional submissions and an omitted count has no
upper limit. Polling and evidence reconciliation do not consume this budget.

Adapters classify retry safety from the provider response and exchange stage;
HTTP status alone is not a universal retry rule:

| Evidence | Next action |
| --- | --- |
| Request was not sent | Retry the same Attempt on its frozen Route after a short delay. |
| Provider explicitly rejected a retryable submission with `new_attempt_same_route` | Create a new Attempt for the same public model and keep it on the failed Channel. |
| Provider explicitly rejected a retryable submission with `new_attempt_any_route` (including HTTP 429) | Create a new Attempt for the same public model. Prefer another compatible Channel, then use normal cooldown-aware routing if no alternative can serve it. |
| Provider may have accepted the request (for example, a timeout or HTTP 5xx after writing the request) | Reconcile the existing Attempt. Never blindly submit a duplicate. |
| Invalid request or a terminal provider rejection | Finish the Job with an error. |

The Attempt's failure is persisted before the next route is planned, so a
cross-route retry can prefer a different Channel even before its asynchronous
health observation has reached Redis. The failed Channel remains a fallback
when no other compatible route can serve the model. A cooling fallback is
skipped; if all compatible routes are cooling, the Job waits for the earliest
cooldown deadline as described above.

## Submission outcomes

Provider Adapters return a closed `Submission`; raw transport errors do not
cross the provider seam. Invalid Adapter output is conservatively converted to
`AMBIGUOUS` because the exchange might have reached the provider.

| Submission | Attempt transition | Job transition | Permits | Next action |
| --- | --- | --- | --- | --- |
| `NOT_SENT` | `SUBMITTING -> SUBMIT_RETRY_WAIT` | `RUNNING -> RETRY_WAIT` | Release after commit | Retry the same Attempt after bounded delay |
| `ACCEPTED` | `SUBMITTING -> ACCEPTED` | `RUNNING -> PROVIDER_PENDING` | Retain | Poll the frozen Remote Operation |
| retryable `REJECTED` | `SUBMITTING -> RETRYABLE_FAILED` | `RUNNING -> RETRY_WAIT` | Release after commit | Create a new Attempt when due |
| terminal `REJECTED` | `SUBMITTING -> REJECTED` | `RUNNING -> FINALIZING` | Release after commit | Finalize failure and settlement |
| `AMBIGUOUS` | `SUBMITTING -> AMBIGUOUS` | `RUNNING -> RECONCILING` | Retain | Reconcile; never blindly resubmit |
| `COMPLETED` | `SUBMITTING -> COMPLETION_PENDING -> SUCCEEDED` | `RUNNING -> STORING_ARTIFACTS -> FINALIZING` | Retain until final Completion commit | Materialize and verify private Artifacts |

An accepted Remote Operation is polled through the frozen Attempt Route. A
pending Poll retains both the Attempt identity and all remote permits. Failed
and ambiguous Poll outcomes are classified and committed with the same
Job/Attempt/event/Outbox transaction rules as Submit. A completed Poll enters
the same Artifact Completion Processor as a synchronous completed Submit.

## Provider Evidence Reconciliation

`SUBMITTING` and `AMBIGUOUS` Attempts produce `PlanReconcile`. Cancellation of
a `SUBMITTING` Attempt with no Remote Operation ID also reconciles first rather
than inventing a provider task. The Worker resolves the frozen Provider Adapter
and calls an optional evidence Interface; it never calls `Submit` on this path.
Older Adapters fall back to `Poll` only when the Attempt already owns a Remote
Operation. With no supported lookup, the Adapter returns `REVIEW_REQUIRED`; the
Execution Module bounds it as an unknown result awaiting the confirmation deadline.

OpenAI and Gemini Adapters currently reuse their Remote Operation Poll lookup.
They do not pretend that their image protocols offer a portable query by
provider request ID or Media2API idempotency key. A custom Adapter may use those
identities because every Reconciliation request carries the immutable
Execution snapshot, existing Remote Operation, and provider request ID.

| Reconciliation | Attempt transition | Job transition | Permits | Next action |
| --- | --- | --- | --- | --- |
| `ACCEPTED` / `PENDING` | `SUBMITTING/AMBIGUOUS -> ACCEPTED` | `RUNNING/RECONCILING -> PROVIDER_PENDING` | Retain | Poll the proven Remote Operation |
| `COMPLETED` | `SUBMITTING/AMBIGUOUS -> COMPLETION_PENDING -> SUCCEEDED` | `RUNNING/RECONCILING -> STORING_ARTIFACTS -> FINALIZING` | Retain until final Completion commit | Materialize and verify Artifacts |
| `NOT_ACCEPTED` | `SUBMITTING/AMBIGUOUS -> SUBMIT_RETRY_WAIT` | `RUNNING/RECONCILING -> RETRY_WAIT` | Release after commit | Retry the same immutable Attempt after delay |
| `FAILED` | `SUBMITTING/AMBIGUOUS -> FAILED` | `RUNNING/RECONCILING -> FINALIZING` | Release after commit | Finalize from terminal evidence |
| `CANCELED` | `SUBMITTING/AMBIGUOUS -> CANCELED` | `RUNNING/RECONCILING -> FINALIZING` | Release after commit | Finalize cancellation evidence |
| `UNKNOWN` | `SUBMITTING -> AMBIGUOUS` or remains `AMBIGUOUS` | `RUNNING -> RECONCILING` or remains `RECONCILING` | Retain | Reconcile later with bounded backoff; never Submit |
| `REVIEW_REQUIRED` | Normalize to `UNKNOWN` / `AMBIGUOUS` | Continue `RECONCILING` | Retain until deadline | Schedule the confirmation deadline; fail delivery at expiry without Submit |

Cancellation intent has priority over a newly discovered live operation.
`ACCEPTED` or `PENDING` moves the Job and Attempt to `CANCEL_REQUESTED` so the
next action addresses the proven Remote Operation. A proven `NOT_ACCEPTED`
cancels locally and finalizes; a discovered Completion still enters Artifact
Completion because already produced provider output cannot be erased.

The PostgreSQL Reconciliation transaction compares Job, Attempt, Remote
Operation, provider request ID, status, and versions; then atomically writes the
Attempt, Job, both events, and the next Outbox intent. Only after this commit may
the Execution Module release terminal remote permits. A stale plan returns
`ErrStateConflict`; an Outbox failure rolls back every write. Invalid Adapter
evidence is normalized to conservative `REVIEW_REQUIRED`, then bounded by the
same confirmation deadline.

An `UNKNOWN` result increments the durable reconciliation-attempt count and
uses exponential delay from 10 seconds up to 15 minutes. A deterministic
per-Attempt jitter of at most ten percent spreads recovery after a provider or
scheduler outage without allowing replicas to disagree on timing. A longer
provider `Retry-After` is respected up to the confirmation deadline.

The confirmation deadline is 30 minutes from submission, falling back to Attempt
creation when the submission timestamp is absent. `UNKNOWN` results keep bounded
backoff within that deadline. `REVIEW_REQUIRED` evidence schedules one wakeup at
the deadline instead of polling an unavailable lookup path. When the deadline
expires, the Module records `upstream_result_unconfirmed`, fails delivery and
releases the local permit after commit. Possible supplier liability remains
recorded: this timeout does not prove that the supplier stopped or will not
charge, and it never authorizes a replacement submission.

Migration 81 resumes historical nonterminal execution review records through this
same evidence path. It preserves the Attempt identity and failure evidence and
creates a versioned Outbox intent. Other review causes, including finalization
validation, keep their existing review semantics. For legacy parked execution
records, the local command below moves the Job to `RECONCILING` and the Attempt to
`AMBIGUOUS`, with actor/reason evidence and one Outbox intent:

```shell
go run ./cmd/media2api review resume \
  --tenant-id ten_01... \
  --job-id job_01... \
  --actor operator-name \
  --reason "adapter lookup repaired"
```

It requires `DATABASE_URL`, opens a single PostgreSQL connection, and does not
require Redis. The command is intentionally local rather than an
unauthenticated public management endpoint. A second resume fails with
`ErrProviderReviewNotRequired`. If cancellation intent is already durable, the
same transaction resumes to `CANCEL_REQUESTED` instead of ordinary
reconciliation.

## Cancellation

The public cancellation command first locks the Job and latest Attempt in
PostgreSQL. Cancellation before provider authorization transitions the Job and
any `CREATED` or `SUBMIT_RETRY_WAIT` Attempt to `CANCELED`, then releases the
Provider Spend reservation exactly once. Standalone Billing also releases its
active Hold and writes the customer ledger entry. This path cannot call a
provider.

Once the Attempt is `SUBMITTING`, cancellation may race an exchange that has
already reached the provider. The command therefore keeps the Provider Spend
reservation and any optional Hold, changes Job and Attempt to
`CANCEL_REQUESTED`, and writes the next Outbox intent. If the
Remote Operation is not yet known, `Prepare` returns `PlanReconcile` rather
than inventing an operation ID or submitting again. A late Submit result that
loses this state CAS retains Remote Permits for Reconciliation.

For a known Remote Operation, `PlanCancel` performs exactly one classified
provider Cancel exchange:

| Cancellation | Attempt transition | Job transition | Permits | Next action |
| --- | --- | --- | --- | --- |
| `NOT_SENT` | remains `CANCEL_REQUESTED` | remains `CANCEL_REQUESTED` | Retain | Retry Cancel after bounded delay |
| `REQUESTED` | `CANCEL_REQUESTED -> ACCEPTED` | `CANCEL_REQUESTED -> PROVIDER_PENDING` | Retain | Poll for actual termination |
| `NOT_SUPPORTED` / `TOO_LATE` | `CANCEL_REQUESTED -> ACCEPTED` | `CANCEL_REQUESTED -> PROVIDER_PENDING` | Retain | Poll; cancellation delivery is not termination |
| `CONFIRMED` | `CANCEL_REQUESTED -> CANCELED` | `CANCEL_REQUESTED -> FINALIZING` | Release after commit | Settle from cancellation evidence |
| `AMBIGUOUS` | `CANCEL_REQUESTED -> AMBIGUOUS` | `CANCEL_REQUESTED -> RECONCILING` | Retain | Reconcile |

`STORING_ARTIFACTS` and `FINALIZING` already own a durable provider outcome.
A cancellation arriving there, or after the Job is terminal, is an idempotent
read: it cannot invalidate Artifact completion, alter the finalization CAS, or
release a cost reservation without evidence. Cancellation intent never erases
Provider Cost.

A parked `REVIEW_REQUIRED` Job remains cancelable. Cancellation changes Job and
Attempt to `CANCEL_REQUESTED`, preserves Provider Spend and permits, and writes
one new Outbox intent. With no proven Remote Operation ID, the next `Prepare`
returns `PlanReconcile`; it never invents an operation or treats cancellation
as proof that the upstream incurred no cost.

For `RETRY_WAIT`, a terminal retry failure with proven zero Provider Liability
can be canceled and released. Unknown or malformed liability evidence instead
suppresses the retry, retains the Provider Spend reservation and optional Hold,
and schedules `FINALIZE`; it never
attempts to cancel an already terminal Remote Operation.

## Artifact Completion

The Artifact Processor first records a `CompletionHandoff` before consuming any
transient provider `OutputSource`. Its short PostgreSQL transaction locks the
Job, compares the Attempt identity, stores the provider-URL-free Completion
manifest and deterministic staging descriptors, reserves ordered output
Artifact IDs, links them to the Attempt, advances Job and Attempt state, and
writes the `TRANSFER` recovery Outbox intent. That intent is available only
after the source-acquisition deadline plus two bounded persistence windows,
covering staging and evidence/cleanup. Callers without an action deadline use
the Artifact Processor's configured source-acquisition timeout. The handoff
starts in `STAGING`; it contains no provider URL, authorization header, or
transient stream.

For each output, the Processor then streams the source into the already
reserved staging key. A single bounded read computes SHA-256 and size while the
image validator checks MIME and decoded dimensions; the remainder of the stream
is drained before the evidence is accepted. The resulting evidence is written
with a versioned `RecordCompletionHandoffOutput` transaction. If a Worker dies
between these steps, a replacement Worker finds the same descriptor and either
verifies the existing staging object or reports that the source is unavailable;
it never creates another Artifact identity. Once every output has evidence, the
handoff is `READY`. Concurrent or uncertain retries reuse the first Artifact
IDs, staging keys, and final object keys; changed evidence fails closed.

`TRANSFER` loads that document and the ordered Artifacts from PostgreSQL. It
does not resolve a Channel or Credential and cannot call Submit, Poll, or any
other provider operation. The original `Process` call may continue directly
from staging into publication. A separately scheduled recovery `TRANSFER`
waits until the persisted recovery boundary, even if a caller supplies a plan
whose timestamp says it is due; the Processor checks the loaded handoff from
PostgreSQL before reading staging objects. Before changing an Artifact, the
Processor also verifies that its durable store identity matches the configured
store.

Each content transition uses a version compare-and-swap and writes one
`artifact_events` row in the same short transaction:

```text
RESERVED -> TRANSFERRING -> VERIFYING -> AVAILABLE
                 |              |
                 +--> FAILED <--+
                         |
                         +--> TRANSFERRING
```

The configured Object Store publishes staging bytes with no-overwrite
semantics. The Local Adapter uses a synced atomic link; the S3-compatible
Adapter uses conditional copy plus a post-copy checksum check. Repeating the
same key and bytes is idempotent; different bytes for the same key are a hard
conflict. Once the final Artifact is `AVAILABLE`, staging deletion is best
effort and cannot roll back availability. A dedicated Artifact Cleanup
Reconciliation module discovers expired Artifacts, expired ingress/preparation
staging, terminal completion staging, and stale multipart uploads; it rechecks
durable references under PostgreSQL leases before deleting. PostgreSQL stores
object identity and verified metadata, never media bytes, Base64, provider URLs,
or signed delivery URLs.

URL delivery is an optional Artifact Projection seam. Job Control verifies the
authorized Artifact state and asks a URL-capable Object Store for a short-lived
GET capability on each request; the URL and expiry stay in process memory and
are never persisted. The configured TTL is bounded to one second through seven
days. Local storage intentionally returns an unavailable projection, while the
S3-compatible Adapter signs against the configured private bucket.

`CommitCompletion` locks the Job and all ordered output Artifacts. It refuses
success until every Artifact is `AVAILABLE`, then commits the durable Result,
Attempt `SUCCEEDED`, Job `FINALIZING`, Attempt event, Job event, and Outbox as
one transaction. The object is deliberately not deleted when a later database
write fails; a retry reuses it. A duplicate final transaction returns the
already committed Result without appending another fact set.

The current Completion document is schema version 2. Version 1 predates durable
staging evidence and is intentionally rejected because Media2API has not yet
carried production Jobs across this pre-release change. Before the first live
rolling upgrade, schema evolution must use a dual reader or an explicit drain
and migration procedure; mixed Worker versions are not claimed safe today.

The durable recovery Outbox and planner both honor the handoff's recovery
boundary. A replacement Worker returns `PlanWait` before that time, including
when the Redis lease expires during a source read or staging write. Staging
reads and detached persistence operations from the original Processor are
bounded by the same absolute cutoff. Once due, recovery checks deterministic
staging keys and recorded evidence; a crash before the bytes become durable can
still leave a source unavailable. A `READY` handoff is also recovered at the
same boundary, so this safety window can add latency after all evidence has
arrived. Recovery never authorizes another paid Submit. Availability loss
remains preferable to a duplicate provider call.

## Transaction boundaries

Preparation, Submit authorization, outcome persistence, Artifact transitions,
and final Completion are separate short PostgreSQL transactions. No database
transaction is held open across Redis, provider, or Object Store I/O.

Outcome persistence locks the Job, compares the exact Job and Attempt versions,
and commits the following together:

- Attempt status, next action, redacted failure evidence, Remote Operation ID,
  and provider request ID;
- Job status and next action;
- one versioned Attempt event and one versioned Job event;
- one versioned Outbox event for the next execution action.

An Outbox insertion failure rolls back every preceding outcome write. A stale
retry returns `ErrStateConflict` and cannot append duplicate events. Provider
outcome persistence and finalization are deliberately separate short
transactions. Finalization commits Provider Cost, Provider Spend resolution,
terminal Job transition, events, and optional Credit Account, customer Ledger,
and Hold changes as one atomic fact set. Known cost commits actual spend and
releases the ceiling reservation; proven zero cost releases it; unknown cost
keeps it in `REVIEW_REQUIRED`. Repeating Finalize returns the durable result
without charging or releasing twice. Neither Customer Charge nor Provider Cost
is inferred from whether the client polls, cancels, or downloads.

## Provider Cost evidence

A Provider Adapter reports raw `UsageMeasurement` values, not money. The image
Adapters currently report `image = <output count>`. At Job acceptance, Intake
freezes the priced usage unit, monetary cost per unit, and total Provider Cost
ceiling from the selected Model Revision. Mutable catalog prices are never read
again for that Job.

For a successful Attempt, Finalize sums measurements matching the frozen unit,
requires that quantity to equal the number of durably available output
Artifacts, and multiplies it by the frozen per-unit rate. This produces known
Provider Cost. Missing, invalid, overflowing, or count-mismatched evidence
produces unknown cost and retains the full Provider Spend reservation in
`REVIEW_REQUIRED`; it never guesses from an Adapter currency field. Proven
pre-provider or zero-liability failure evidence produces zero cost and releases
the reservation.

## Permit ownership

Permit acquisition is idempotent by Attempt ID and distinguishes newly added
membership from existing membership. That distinction is diagnostic only. It
is not enough for a losing Worker to decide that it may release capacity:

```text
Worker A acquires new permits
Worker B re-enters and sees existing permits
Worker B wins the PostgreSQL SUBMITTING CAS
Worker A loses the CAS
```

If Worker A released permits based on its earlier `NewlyAdded` result, Worker B
would run an uncounted paid operation. Therefore ordinary Workers retain all
permits after any post-acquisition conflict or uncertainty. Only a durably
persisted safe terminal outcome, or a Reconciler that has checked PostgreSQL,
may release them.

## Terminal Permit Reconciliation

Every terminal Attempt has a durable Permit-release marker, retry time, error
code, attempt count, and short PostgreSQL lease. Reconciler replicas claim due
rows in bounded batches with `FOR UPDATE SKIP LOCKED`, reconstruct the exact
five-dimensional Permit snapshot frozen on the Attempt, and commit the claim
before touching Redis. No external I/O occurs inside the database transaction.

Redis releases membership idempotently only while the complete scheduler epoch
Hash is `READY`. A missing, malformed, or `REBUILDING` epoch leaves membership
unchanged and records an exponentially backed-off PostgreSQL retry. Redis
success is followed by a separate owner-checked completion update. If that
update fails or its lease is taken over, another Reconciler repeats the safe
release and writes the completion marker; cleanup does not depend on the
original Worker surviving.

Batch size, concurrency, operation timeout, lease, polling, and retry bounds
are explicit configuration. Startup rejects a lease that cannot cover the
bounded claim plus Redis and PostgreSQL operations for every concurrency wave,
and a full batch is drained without spawning work beyond the configured pool.

## Settlement Repair

Settlement Repair is the PostgreSQL-authoritative recovery path for a durable
`FINALIZING` Job with a terminal Attempt when the normal `EXECUTE` scheduling
intent was not delivered or was left in an unusable state. Discovery freezes
the observed Job and Attempt versions in a repair task. Replicas claim tasks
with a short PostgreSQL lease and repair them in bounded parallel waves.

```text
FINALIZING Job + terminal Attempt
  -> discover candidate after the grace period
  -> persist one version-frozen Repair Task
  -> claim the task with a PostgreSQL lease
  -> lock Repair Task -> Job -> Attempt -> EXECUTE Outbox
  -> verify JobVersion and AttemptVersion still match
  -> terminal Job: complete the Repair Task without scheduling work
  -> active DELIVERING Outbox lease: DEFERRED, then bounded Retry
  -> current-version Outbox exists: reuse its ID and reset it to PENDING
  -> current-version Outbox is missing: create exactly one EXECUTE Outbox
  -> ordinary Scheduler projects the recovered Outbox to Redis/Valkey
  -> Worker continues the existing FINALIZE action
```

The repair transaction does not resolve or call a Provider, create an Attempt,
or touch Redis. An existing current-version Outbox is always reused; a new ID
is generated only when that Outbox is absent. A changed Job/Attempt version,
invalid state, missing evidence, duplicate Outbox, or other safety conflict is
parked as `REVIEW_REQUIRED` rather than guessed. `DEFERRED` and transient
failures use bounded retry with lease ownership checks, so a replacement
Reconciler cannot overwrite another worker's task.

## Verification

Unit tests cover state planning, closed Submit/Poll/Reconciliation outcome mapping, invalid
Adapter results, timeout-independent persistence, permit retention, remote
Cancel mapping, image validation, Artifact recovery, Settlement policy, and
Local Object Store concurrency. PostgreSQL integration tests cover concurrent
Prepare, exactly-one Submit authorization, synchronous and asynchronous
Completion, final-step rollback, Artifact/event ordering, concurrent
Completion and Finalize, Client-Key isolation, exactly-once pre-provider
cancellation Release, Submit/cancel races, cancel/Finalize races, and release
only after durable success. Provider Evidence Reconciliation tests cover Poll
fallback without Submit, bounded deterministic unknown backoff, durable
no-evidence parking, audited operator resume, cancellation intent, Completion
handoff, persistence-before-release, stale plans, and transactional rollback.
The PostgreSQL suite additionally forces resume Outbox failure and proves that
state, audit events, and scheduling intent roll back together.
Terminal Permit Reconciliation tests additionally cover claim ownership, retry
backoff, epoch fencing, completion takeover, and bounded parallel release.

The integration suite uses `MEDIA2API_TEST_DATABASE_URL` and skips when no test
PostgreSQL instance is configured. Settlement Repair PostgreSQL integration
tests cover discovery, missing-Outbox reconstruction, Outbox ID reuse,
active-delivery deferral, Job/Attempt version conflicts, terminal Job handling,
concurrent claims, and the invariant that repair never creates a new Attempt.
The restart tests above use the same gate and are included in the full package
suite. Local execution therefore proves compilation and unit behavior, while
hosted PostgreSQL/Valkey/Object Store fault runs remain a release prerequisite.
