# Scheduling Projection

This document describes the executable Phase 1B Scheduling Module slice. It
covers PostgreSQL Outbox delivery, versioned Redis/Valkey Work Items, epoch
rebuild, fair reservation, short-lived action leases, non-expiring remote
permits, and the separate Provider Health Observation projection. Durable
Attempt and Submit orchestration is implemented on top of this seam. The
bounded Worker wiring is active; Poll and synchronous Artifact Transfer are
handled by the Execution Module. PlanTransfer recovery, terminal Permit
reconciliation, Finalization Repair, state-aware Artifact cleanup, and health
projection rebuild are implemented as bounded recovery paths. Terminal Job
webhook delivery is owned by a separate PostgreSQL-backed `webhook` role, so it
does not consume the Redis scheduling domain or Worker action pools.

## Authority and flow

PostgreSQL is the only source of truth. Redis contains a disposable execution
projection and cannot authorize a provider Submit or a terminal Job transition.

```text
Intake transaction
  -> PENDING Outbox event in PostgreSQL
  -> Scheduler ensures a READY epoch
  -> claim a bounded batch as DELIVERING with FOR UPDATE SKIP LOCKED
  -> strictly decode and cross-check the Work Item payload
  -> pipeline versioned Lua projections into one Scheduling Domain
  -> acknowledge successful projections as DELIVERED
  -> retry transient failures or mark terminal delivery failures

In parallel, every health-affecting Provider Submit outcome is committed as a
PostgreSQL Provider Health Observation. The Scheduler claims those observations
with the same bounded/leased pattern, applies them to a separate Redis/Valkey
health keyspace, and acknowledges them only after the projection succeeds.
```

All claim leases, expiry comparisons, retry timestamps, and Outbox update times
use PostgreSQL time. All Ready/Delayed comparisons and epoch timestamps use
Redis `TIME`. Scheduler host clock skew therefore cannot extend ownership or
make work prematurely eligible.

## Work Item contract

A Work Item is a non-authoritative instruction to advance one Job version by
one action. Schema version `1` contains exactly these fields:

| Field | Rule |
| --- | --- |
| `schema_version` | Must equal `1` |
| `outbox_id` | Canonical unprefixed ULID |
| `job_id` | Canonical unprefixed ULID |
| `job_version` | Positive integer bounded by PostgreSQL `bigint` |
| `tenant_id` | Canonical unprefixed ULID |
| `action` | `PREPARE_INPUTS` or `EXECUTE` |
| `priority` | Integer from `0` through `3` |
| `available_at` | Non-zero timestamp, normalized to UTC |

Decoding rejects unknown fields, trailing JSON values, unsupported actions,
and invalid identities. The payload identities, version, and action must also
match the authoritative Outbox columns. Prompts, media, balances, credentials,
provider payloads, signed URLs, and Base64 are forbidden from this projection.

## Redis protocol

V1 uses one image Scheduling Domain, `m2a:{img:000}`. Its current key space is:

```text
m2a:{img:000}:epoch
m2a:{img:000}:work:<job_id>
m2a:{img:000}:delayed
m2a:{img:000}:ready:tenants:p<0..3>
m2a:{img:000}:ready:<tenant_id>:p<0..3>
```

The enqueue script receives exactly ten same-slot keys: one Work Hash, one
Delayed set, four tenant-index sets, and four per-Tenant Ready sets. The epoch
key is managed by separate scripts. The per-Job Hash stores only the eight Work
Item fields. Ready and Delayed are sorted sets. A projection first removes the
Job from its previous visible lane, replaces the Hash when appropriate, and
then inserts it into Ready or Delayed according to Redis time.

Ordering uses `(job_version, outbox_id)`. An older pair returns `STALE`; an
exact replay returns `DUPLICATE`; a newer pair replaces the current projection.
An exact replay still reconstructs the expected Ready or Delayed indexes and
rewrites the Hash to exactly eight allowed fields, so a rebuild repairs a
partially missing execution projection instead of preserving it.
The only successful machine codes accepted by the Dispatcher are
`ENQUEUED_READY`, `ENQUEUED_DELAYED`, `DUPLICATE`, and `STALE`. Unexpected Lua
responses and corrupt or conflicting projections fail closed.

Projection batches use a bounded Redis pipeline. The normal path executes the
embedded script by SHA; the first `NOSCRIPT` response falls back to `EVAL` in a
second bounded pipeline. Queue delivery remains at least once, so a Redis
success followed by a PostgreSQL acknowledgement failure is handled as a
duplicate on the next delivery.

## Outbox ownership and retry

The Outbox state machine is:

```text
PENDING -> DELIVERING -> DELIVERED
              |
              +-> PENDING   transient failure with bounded backoff
              +-> FAILED    invalid contract, terminal result, or attempt limit
```

Schedulers claim rows concurrently with `FOR UPDATE SKIP LOCKED`. A claim
increments `attempt_count` and records `lease_owner` plus
`lease_expires_at`. Acknowledgement and rejection require the exact current
owner; losing ownership returns a stable lease-lost error rather than changing
another Scheduler's row.

Expired `DELIVERING` rows below the attempt limit can be reclaimed. An expired
last-attempt lease is first closed as `FAILED` with
`delivery_lease_exhausted`. On later claims, a bounded recovery batch may
re-open only `delivery_lease_exhausted` and the current
`redis_projection_retryable` failures after the configured cooling-off delay.
Recovery first locks the live Job and then its Outbox row, matching the lock
order used by Finalization Repair; it requires the Outbox aggregate version to
match the current Job version and uses `FOR UPDATE SKIP LOCKED`. Terminal Jobs,
terminal or legacy-ambiguous errors, stale versions, and other scheduling
domains remain closed. Transient projection failures use deterministic jittered
exponential backoff bounded by the configured minimum and maximum.

## Provider Health Projection

Provider Health is a second rebuildable Redis/Valkey projection. It is kept out
of the Work Item and Remote Permit key spaces because it is only a routing hint;
it never authorizes a provider call and it never changes an existing Attempt's
Route Snapshot.

The authoritative fact is written in PostgreSQL with the Attempt event that
contains the Submit outcome. Each row has a unique `source_attempt_event_id` and
an identity `sequence`, so a response can be recorded once without updating a
hot Channel or Credential row. The delivery state is:

```text
PENDING -> DELIVERING -> DELIVERED
                         |
                         +-> PENDING   transient Redis/Valkey failure
                         +-> FAILED    corrupt projection or exhausted attempts
```

The Provider Health Observation Dispatcher runs in the `scheduler` role. Each
cycle first calls `EnsureReady`, claims a bounded leased batch with PostgreSQL
`FOR UPDATE SKIP LOCKED`, applies the embedded sequence-aware Lua script in one
Redis pipeline, and acknowledges only observations whose projection succeeded.
An `ErrProjectionNotReady` or transport error returns the row to `PENDING` with
bounded backoff; malformed Redis state is terminal for that observation and is
reported for operator repair. Duplicate and out-of-order sequences are accepted
as `STALE` and are safe to acknowledge.

The current health key space is deliberately separate from the image scheduling
domain:

```text
m2a:{provider-health}:epoch:v1
m2a:{provider-health}:state:v1:tenant:<tenant_id>:channel:<channel_id>
m2a:{provider-health}:state:v1:tenant:<tenant_id>:channel:<channel_id>:credential:<credential_id>
```

The epoch Hash contains exactly `schema_version`, `state`, `generation`, and
`changed_at_ms`. A missing, malformed, or non-`READY` epoch makes health reads
fail closed. The rebuild sequence is independent of Work Item rebuilding:

```text
read epoch
  -> acquire the Provider Health PostgreSQL advisory lock
  -> publish a new generation in REBUILDING state
  -> delete old target hashes
  -> replay recent observations by ascending database sequence (paged)
  -> publish the same generation as READY
  -> release the advisory lock
```

Only the owner that holds the rebuild lock can reset or publish the epoch. A
`STEADY` observation is accepted only while the epoch is `READY`; a `REBUILD`
observation must name the current `REBUILDING` generation. This prevents a
late delivery from writing into a discarded generation. The default replay
lookback is thirty minutes, which is longer than the ten-minute failure window.

Before creating a new Attempt, the Worker reads the bounded Channel and
Credential target set, captures one immutable health Snapshot, releases Redis,
and then performs the short PostgreSQL Job-lock transaction. The Routing Module
checks the epoch again through the Snapshot: a missing target means healthy, a
cooling Channel is skipped before Credential reads, and a cooling Credential is
skipped inside its Channel. If every lossless candidate is cooling, the Work
Item is delayed until the exact earliest projected deadline. Health capture is
never performed while holding the Job lock, and it does not reserve capacity.

Health-affecting Submit mappings are intentionally narrow:

| Submit evidence | Observation | Projection effect |
| --- | --- | --- |
| `ACCEPTED` or synchronous `COMPLETED` | `RECOVERED / ROUTE` | Clear both Route targets |
| `rate_limited` or `authentication` | Credential-scoped failure | Cool only that Credential |
| `transport`, `provider`, or Adapter `internal` | Channel-scoped failure | Cool the Channel for new Attempts |
| `invalid_request` or `canceled` | none | No health change |

Poll, Cancel, Reconciliation, Artifact transfer, and finalization never clear a
failure produced by an independent Submit. Existing accepted or ambiguous
Attempts continue to use their frozen Route while the projection is rebuilding
or a target is cooling. A healthy target may still be full in the independent
Remote Permit sets.

The default policy is a two-second base cooldown, exponential growth capped at
five minutes, a fifteen-minute `Retry-After` ceiling, a ten-minute consecutive
failure window, and a thirty-minute state TTL. These values are deliberately
bounded and are not provider probes or a replacement for atomic permit checks.

## Finalization Repair and Outbox projection

Finalization Repair does not write Redis directly. It runs against PostgreSQL,
discovers a stale `FINALIZING` Job with a terminal Attempt, and restores the
same versioned `EXECUTE` Outbox intent. If that Outbox already exists, its ID
is reused; if it is missing, one new Outbox row is inserted under the normal
unique version key. The repair transaction never creates an Attempt or calls a
Provider. After it commits, the ordinary Scheduler consumes the recovered
`PENDING` Outbox and projects it into the current `READY` Redis/Valkey epoch.

Job/Attempt version changes and unsafe state are parked as
`REVIEW_REQUIRED`. An active `DELIVERING` lease is reported as `DEFERRED` and
retried with bounded backoff. Repair tasks use PostgreSQL leases and `FOR
UPDATE SKIP LOCKED`, so multiple Reconciler replicas can operate concurrently
without duplicating the recovery intent.

## Epoch rebuild

The epoch Hash contains exactly `schema_version`, `state`, `generation`, and
`changed_at_ms`. Readiness requires a valid schema, non-empty generation, and
state `READY`.

When the epoch is missing, invalid, or not ready, one Scheduler acquires a
PostgreSQL advisory lock for the Scheduling Domain. It publishes `REBUILDING`,
pages through the latest Outbox projection for every non-terminal Job in
strict Job ID order, clears the previous Permit projection, and then pages
through every Attempt state that can still own an upstream operation. Each
Attempt restores the frozen Tenant, Client Key, Public Model, Channel, and
Channel and model-counter membership without applying new-submission capacity checks.
`READY` is published only after all Work Item and Permit pages succeed.
Beginning a rebuild rewrites the epoch Hash to exactly its four allowed fields,
and publication rejects a changed or extended Hash. Other Scheduler replicas
remain not ready and retry later.

The active-Attempt scan is deliberately conservative. An Attempt that becomes
terminal concurrently with a page may remain counted until periodic
reconciliation releases it, which can reduce throughput but cannot create free
upstream capacity. Submit closes the opposite race by acquiring once for
capacity, durably entering `SUBMITTING`, and acquiring the same Attempt again
as an epoch fence before calling the provider. Redis state alone never
authorizes paid work.

## Fair reservation and action leases

`ActionQueue.Reserve` executes one bounded Lua operation in the scheduling
domain. It first requires a complete `READY` epoch, promotes only a bounded
number of due entries, expires only a bounded number of leases, removes a
bounded number of stale entries, and then chooses one Work Item. Priority `3`
gets a finite burst; lower priorities rotate through a cursor. Within a lane,
Tenant queues are ordered by a virtual finish timestamp, so one Tenant cannot
hold the head indefinitely while another Tenant has ready work.

The returned lease token is 32 bytes of OS randomness encoded as 43 unpadded
Base64URL characters. The token is stored in `lease:<job_id>` with a short TTL;
the matching deadline is also recorded in `active`. Renewal, delay, and
acknowledgement require the exact token and job identity. A stale Worker gets a
stable `LEASE_LOST` error and cannot mutate a replacement lease. If the token
and active index disagree, the adapter fails closed and the Reconciler must
repair the projection from PostgreSQL.

Lease ownership grants local execution ownership; it does not replace the channel gate.
After reservation a Worker performs a PostgreSQL status/version CAS and only
then enters provider execution.

## Remote permits

Scheduler epoch schema 3 requires a closed-epoch rebuild when upgrading from
older permit layouts. Work Item and Provider Health formats remain schema 1.
Stop all old roles, apply migration 51, then restart; mixed versions are not
supported. Rebuild and release derive the same three dimensions from PostgreSQL.

`RemotePermitStore.AcquirePermits` receives one immutable Attempt ID and all
three dimensions: Channel, Public Model and Channel/Upstream Model.
Only the Channel dimension can have a positive limit; both model dimensions
are observation-only and must have zero limits. All models and caller Keys
share one Channel gate. Zero means unlimited, without disabling occupancy counts. In the same atomic script it verifies the epoch is still `READY`,
then checks every set before adding any member, so an Attempt receives either
all permits or none. A successful response distinguishes newly added permits
from permits already held by the same Attempt. Repeating acquisition is
therefore idempotent without allowing a losing Worker to release permits held
by the winning Worker. Partial ownership across the requested dimensions is
treated as corrupt state and fails closed for reconciliation.
Submit repeats this idempotent acquisition after its PostgreSQL authorization
CAS. If Redis changed generations between the first acquisition and that CAS,
the second acquisition must observe restored membership or acquire capacity in
the current `READY` epoch; otherwise no provider request is sent.
Permit sets intentionally have no TTL; a lost Worker cannot silently free a
paid upstream operation. Only a durable terminal outcome or a Reconciler that
has claimed that terminal fact from PostgreSQL may call `ReleasePermits`, which
is idempotent and requires the epoch to remain exactly `READY`. The epoch Hash
and every Permit set are checked and changed in one Lua operation, so a
Reconciler cannot race the Scheduler's `REBUILDING` reset/replay window. A
Worker retains permits on submit-authorization conflict or database ambiguity:
another Worker may have won the PostgreSQL CAS, so local failure is not proof
that releasing is safe.

The adapter rejects permit keys that have a TTL, reports capacity exhaustion as
`ErrRemotePermitCapacity`, and reports malformed state as
`ErrRemotePermitStateCorrupt`. Redis eviction is therefore configured as
`noeviction`; a missing key is rebuilt rather than interpreted as a free slot.

The stable scheduling errors are:

| Code | Go error | Meaning |
| --- | --- | --- |
| `EPOCH_NOT_READY` | `ErrSchedulerEpochNotReady` | Rebuild or validation is in progress |
| `LEASE_LOST` | `ErrActionLeaseLost` | Another Worker owns or recovered the item |
| `CORRUPT_LEASE` | `ErrActionLeaseCorrupt` | Token/index state cannot be trusted |
| `CORRUPT_PROJECTION` | `ErrSchedulerProjectionCorrupt` | Work Hash is invalid |
| `CORRUPT_PERMIT` | `ErrRemotePermitStateCorrupt` | A permit set has unsafe state |
| `CAPACITY_EXHAUSTED` | `ErrRemotePermitCapacity` | At least one dimension is full |

## Runtime and configuration

The `scheduler` role runs the Dispatcher and exposes health endpoints. In the
development Compose topology they are:

```text
http://127.0.0.1:8082/health/live
http://127.0.0.1:8082/health/ready
```

Readiness checks PostgreSQL, Redis/Valkey, and the `READY` epoch. The `all` role
runs API, Scheduler, Worker, and Reconciler loops in one process for local
development only.

| Variable | Default |
| --- | --- |
| `REDIS_URL` | Required outside Compose |
| `MEDIA2API_REDIS_POOL_SIZE` | `16` |
| `MEDIA2API_REDIS_MIN_IDLE_CONNS` | `2` |
| `MEDIA2API_REDIS_CONNECT_TIMEOUT` | `5s` |
| `MEDIA2API_REDIS_OPERATION_TIMEOUT` | `2s` |
| `MEDIA2API_SCHEDULER_DOMAIN` | `m2a:{img:000}` |
| `MEDIA2API_SCHEDULER_OUTBOX_BATCH_SIZE` | `128` |
| `MEDIA2API_SCHEDULER_REBUILD_BATCH_SIZE` | `256` |
| `MEDIA2API_SCHEDULER_POLL_INTERVAL` | `250ms` |
| `MEDIA2API_SCHEDULER_OUTBOX_LEASE` | `30s` |
| `MEDIA2API_SCHEDULER_MAX_DELIVERY_ATTEMPTS` | `20` |
| `MEDIA2API_SCHEDULER_MIN_RETRY_BACKOFF` | `250ms` |
| `MEDIA2API_SCHEDULER_MAX_RETRY_BACKOFF` | `30s` |
| `MEDIA2API_RECONCILER_BATCH_SIZE` | `32` |
| `MEDIA2API_RECONCILER_CONCURRENCY` | `8` |
| `MEDIA2API_RECONCILER_LEASE` | `50s` |
| `MEDIA2API_RECONCILER_OPERATION_TIMEOUT` | `5s` |
| `MEDIA2API_RECONCILER_POLL_INTERVAL` | `500ms` |
| `MEDIA2API_RECONCILER_MIN_RETRY_BACKOFF` | `1s` |
| `MEDIA2API_RECONCILER_MAX_RETRY_BACKOFF` | `1m` |
| `MEDIA2API_FINALIZATION_REPAIR_BATCH_SIZE` | `32` |
| `MEDIA2API_FINALIZATION_REPAIR_CONCURRENCY` | `8` |
| `MEDIA2API_FINALIZATION_REPAIR_LEASE` | `50s` |
| `MEDIA2API_FINALIZATION_REPAIR_OPERATION_TIMEOUT` | `5s` |
| `MEDIA2API_FINALIZATION_REPAIR_POLL_INTERVAL` | `500ms` |
| `MEDIA2API_FINALIZATION_REPAIR_MIN_RETRY_BACKOFF` | `1s` |
| `MEDIA2API_FINALIZATION_REPAIR_MAX_RETRY_BACKOFF` | `1m` |
| `MEDIA2API_FINALIZATION_REPAIR_DISCOVERY_GRACE` | `1m` |

## Verification

Unit tests cover strict Work Item decoding, envelope consistency, Work Item
Dispatcher retry/acknowledgement behavior, Provider Health Observation mapping
and delivery, rebuild ordering, epoch publication, and configuration validation.
Real infrastructure tests use:

```text
MEDIA2API_TEST_DATABASE_URL
MEDIA2API_TEST_REDIS_URL
```

The PostgreSQL suite covers concurrent claims, lease recovery, bounded retry,
and advisory-lock ownership. The Redis/Valkey suite executes the embedded Lua
against a real server, including duplicate/stale ordering, Ready/Delayed
placement, epoch generation checks, script cache fallback, the eight-field
Hash constraint, and the sequence-aware Provider Health projection. Permit
tests also prove that `REBUILDING` blocks release without deleting membership.
`TestRedisLossBlocksUntilEpochRebuildConverges` also deletes an isolated
domain's complete keyspace, proves `Reserve` and `AcquirePermits` fail closed
while the epoch is absent, and verifies that the same Work Item and Permit
membership are restored before `READY` is published. Provider Health rebuild
tests additionally prove that recent observations replay in sequence order and
that a non-ready health epoch blocks new health snapshots.
CI provides PostgreSQL 17 and Valkey 8; local runs skip these tests when the
environment variables are absent.

The execution ordering that consumes these leases and permits is specified in
[execution.md](execution.md).
