# Experimental fleet broker

Roost's `chickadee-roost` binary owns GitHub scale-set listeners, JIT generation,
customer concurrency and placement. Chickadee's `chickadee-worker` owns trusted
images, physical warm capacity and VM execution. Standalone Chickadee remains
usable without Roost. This is a two-host prototype, not a highly available
scheduler or billing ledger.

Protocol v1 uses Chickadee's public `workerapi` package. Each worker binds an
explicit private/loopback HTTPS address. Require TLS 1.3, a private pinned CA,
serverAuth/clientAuth certificates, worker DNS names and exact URI identities:
`spiffe://chickadee/worker/WORKER_ID` and
`spiffe://chickadee/broker/BROKER_ID`. Restrict the host firewall to the broker;
never expose this API to guests or the public web. Worker certificates grant VM
execution authority. App keys stay exclusively in the broker account. Run the
broker and local worker under separate OS identities.

`chickadee-roost -catalog QUEUES_JSON -fleet FLEET_JSON` reads the established
admission bridge catalog, plus a separate private fleet configuration containing
worker endpoints/TLS files, immutable image digests and aggregate resource limits.
The image digest is SHA256 of the immutable bundle's SHA256SUMS bytes. Workers
verify every listed file, machine and disk shape before serving. Runner labels
resolve to content and resource shape; they never choose a physical host.

The scheduler prefers compatible READY guests, then eligible cold capacity.
Each private worker configuration may set `placement_priority` to an integer
from -100 to 100 (default 0). Higher values prefer that worker among eligible
READY hosts, then among eligible cold hosts when no compatible READY guest exists.
A lower-priority READY guest always wins over higher-priority cold capacity;
equal priorities use worker ID order. Offline, draining or incompatible workers
are skipped. Only trusted broker configuration sets priority; worker inventory
cannot promote itself. Changing priority requires a controlled broker restart.

Workers choose VM IDs and enforce their own CPU/RAM/VM/storage limits. Customer
quotas span labels and hosts; operator scopes may explicitly have larger quotas.
Warm VMs are shared physical capacity, unregistered and credential-free.

Assignments are private, fsynced before reservation and credential intent. JIT is
never stored or replayed. Lost JIT/delivery acknowledgements consume the VM;
local reservation deadlines retire abandoned guests. Running VMs keep their
local job deadline during broker outage. Broker restart reconciles worker
inventory; it does not reap or stop remote jobs. Uncertain hosts/registrations
retain quota. Worker restart conservatively reaps only owned QEMU processes and
confirms exit before removing disks.

SIGHUP changes queue policy and preserves assignments; existing queue identity
and image changes require a controlled broker restart. SIGUSR1 drains central
admission and waits for assignments. SIGTERM stops the broker while worker jobs
continue. Worker SIGTERM drains its local pool while keeping status available until jobs
finish. Worker systemd units must use `KillMode=mixed`: TERM reaches the manager
only, with final group KILL after the bounded stop timeout. Keep stop timeouts
consistent with job deadlines. Roll workers one at a time and wait for
authenticated inventory with READY capacity before stopping the next host;
systemd active alone does not prove that image verification or boot is complete. Do not increment a worker generation with unresolved
assignments; the initial generation is operator-managed, not automatic failover.

The compatibility status/reload/usage files retain existing names for the bridge.
Usage deduplicates central assignment IDs and reports reserved VM time rather
than GitHub job execution time or charges. The website remains a separate unit.

Limitations: one broker, local journals with bounded retained tombstones, no
certificate rotation automation, no host auto-enrollment or remote image builds,
no live VM migration, no sophisticated fairness or multi-broker fencing. Queue
polling uses statistics and bounded per-scope maxima; coordinated fleet-wide
GitHub acquisition credits remain future work, so acquired jobs may wait for
physical capacity. Hostile-tenant cgroups/storage-quota and broad adversarial
acceptance remain required before claiming production-grade isolation.

Live acceptance must prove one real job, exit-before-delete and fresh warm
replacement on each host, broker restart during a running job, missing-host quota
retention, and guest denial of host/LAN/other-guest access. Passing unit tests or
publishing source does not establish these live results.

Worker inventory/status calls have short deadlines so an unavailable host does
not hold every admission pass for the generic HTTP timeout. Cold reserve calls
can time out while a guest continues booting; the broker retries only after a
definitive missing-assignment status and never replays credential delivery.
GitHub JIT calls remain serialized in this prototype, with a five-second deadline
covering authentication and configuration generation. Each attempt uses an
independent API client with retries disabled; an ambiguous failure retains
uncertain quota and never replays credential intent.

## Read-only administrator counts

Optionally set `CHICKADEE_WEB_ADMIN_USER_ID` to one positive immutable GitHub
numeric user ID. That authenticated user sees `/dashboard/admin` and a header
link; usernames grant no authority. Other users cannot read global telemetry.
The existing Unix admin socket remains private. An operator collector may POST
`/telemetry` there with UTC `at`, `ready`, `booting`, `reserved`, `running`,
`uncertain`, `workers_online`, and `workers_total`. Counts contain no customer or
host identities. Invalid/out-of-order samples are rejected. The private durable
history retains the latest report per observed minute for at most 24 hours and
1440 samples. Missing observations are never filled with invented zero counts.
Running describes credentialed intent/connected/waiting VMs, not confirmed job
execution. Offline workers contribute no observed warm counts; uncertain central
assignments remain explicit. Samples older than three minutes are marked stale.

The administrator overview also derives enrollment counts (distinct verified
request creators, connected GitHub accounts and repositories, and status counts)
from persisted service records. Disconnection intent excludes an account/repository
from connected counts; enrollment creator counts retain historical records.
These are not all sign-ins or organization member counts. Seven-day usage sums
fresh authoritative account snapshots once per scope, never repeated enrollment
usage rows. Missing/stale scope snapshots are excluded and reporting coverage is
shown. Completed VMs are not workflow-run, successful-job, or billing counts.
The 24-hour peak and arithmetic average summarize observed reports only, excluding
gaps; configured resource capacity and queue readiness are not inferred.
This is a presentation-only change: existing private JSON contracts and deployment
order are unchanged. Deploy the website independently of broker and workers.

User dashboard totals may also include configured operator-owned accounts that
have no website enrollment. The private `/account-usage` endpoint accepts a full
replacement array of verified snapshots: `observed_at`, numeric `installation_id`
and `account_id`, `account_type`, the complete selected `repository_ids`, and
seven bounded daily `usage` values. The collector must verify actual App
installation identity and runner-group selected-repository access; never replace
a broader ACL with an intersection. Omitted scopes disappear, and observations
expire after five minutes. Personal snapshots require the signed-in owner;
organization snapshots require current organization-owner verification, including
selected-repository groups, because historical usage has no per-repository
provenance. Selected ACLs remain fully verified; all-repository groups additionally
require an all-repository App installation and a complete bounded inventory.
Totals deduplicate enrollment snapshots and include shared organization reserved
VM time. They do not identify which individual GitHub user triggered a job.

Account snapshots may additionally contain `live_at` and `runners`, with supported
`label`, `allocated`, and `credentialed` counts. These are scoped assigned-runner
observations, not tenant-owned warm VM capacity. The user dashboard places this
current activity beneath the account usage graph, followed by repository setup
and service configuration status. Activity older than three minutes is unavailable;
a fresh empty observation may report no assigned runners. Credentialed runners
may be connecting or waiting and do not prove a GitHub job is executing.

### Queue initialization failures

A revoked or temporarily unavailable GitHub scope does not stop other listeners.
Upstream initialization failures retry after 15 seconds with exponential backoff
capped at five minutes; each initialization attempt has a five-second deadline.
Local configuration/key errors remain fatal. Existing journal recovery retains
its recorded scale-set identity without an upstream lookup and never replays
runner credentials.

The compatibility `reload.json` acknowledgement means the queue catalog was
accepted. It does not prove every GitHub listener initialized. New brokers add
`queue_initialized` to each `status.json` queue: true means a listener was
initialized, not that a runner connected or a job is executing. The admission
bridge keeps unavailable queues pending, and treats missing or stale status as
unavailable. Fresh older-broker queue entries without this field retain their
previous interpretation. Deploy the broker first and then the bridge; there is
no worker API or worker deployment change.

## Host resource summaries

Completed VM entries can include resource schema version 1 summaries from the
public host API: credentialed-interval CPU usage/throttling, sampled memory charge,
OOM-kill deltas and single-backing-device block I/O. The broker persists summaries
only from identity-matched terminal worker records. No CPU/process/job-content
inspection is performed in the guest; host device identifiers are not exposed.

The collector attaches at most ten recent completed records per freshly verified
account scope. The existing full selected-repository administration check guards
both usage and resources; partial organization access reveals neither. The user
dashboard shows the latest twenty visible records across scopes in expandable
folds. Old runs without summaries remain unavailable, not zero. Sampling errors
are explicit and host memory includes QEMU/cache rather than guest application RSS.

Deploy readers before writers: website, upgraded broker/API client, collector,
then drained workers one at a time. Worker API v1 adds optional terminal
`resources` (schema version 1); strict older clients/journal readers need upgrading
before summaries appear. Private `/account-usage` adds optional `resources`, with
at most ten rows per scope, 64 scopes, a 1 MiB import and 2 MiB private-store limit.
The broker's existing usage ledger retains its 8 MiB / 10000-record limits.
No historical backfill is inferred. Resource collection itself needs no host
network changes. See [host measurement semantics](https://github.com/plover-digital/chickadee/blob/main/docs/resource-metrics.md).

macOS preview integration: `chickadee-small-macos-26` is an opt-in ARM64
label. `CHICKADEE_MACOS_PREVIEW=1` enables the website option and server-side
request validation; without it the placeholder remains disabled. This flag does
not create capacity. Configure an `apple-vz` worker and matching immutable image
profile, validate one-job routing/cleanup, and provide the backend admission
profile before enabling it. Default Linux queues remain unchanged.

Worker API v1 adds the `apple-vz` machine enum. Upgrade Roost's pinned Chickadee
dependency before adding Mac inventory; older clients reject it. Match machine,
image digest and resources together, with no Linux fallback. Mac JIT uses
`/Users/runner/work`. The current native worker offers one shared 2-vCPU/4-GiB
VM and ten-minute jobs, with Xcode CLI/software parity explicitly in preview.

Managed admission can set private policy `fleet_file` to an absolute fleet JSON
path. Candidate validation then uses `chickadee-roost -catalog ... -fleet ...
-check`; standalone deployments retain the existing controller validator. Deploy
this helper/policy before accepting Mac requests. No worker API fields or stored
enrollment schema change.

## Retiring idle credentialed runners

A delivered runner can remain connected without receiving a job. It still counts
against its scope's concurrency quota; `RUNNING` means listener launch rather
than confirmed GitHub job execution. The broker now attempts ordinary GitHub
runner deregistration after two minutes following acknowledged credential
delivery. Recovery grants a fresh two-minute grace after authenticated worker
observation, so slow provisioning cannot consume the listener grace. Requests
check never-attempted and least-recently-attempted allocations first, preventing
busy runners from monopolizing retirement attempts. Requests run in the
background with at most two in flight, one per execution, and at
least 30 seconds between attempts. Each uses an independent API client and a
five-second deadline, so the pinned SDK's shared mutex cannot block scheduling.
The broker cancels and joins those requests before releasing its state lock. It verifies the
runner name, positive runner ID and exact scale-set ownership before deletion.

The GitHub service refuses ordinary deletion while a job is assigned/running.
That server decision handles a job starting between lookup and deletion; a
sampled `busy=false`, guest message or low CPU usage is never retirement authority.
This follows the upstream [ARC live-runner removal contract](https://github.com/actions/actions-runner-controller/blob/master/controllers/actions.github.com/ephemeralrunner_controller.go)
(`removeRunnerOfLivePod`). No force-delete operation or worker termination is
used. Busy refusals, missing registration, lost replies and GitHub outages leave
execution ownership and capacity charged. The worker's existing job deadline
remains the fallback if the listener does not exit after deregistration.

A successful deregistration does not free quota. The runner listener must exit,
and the authenticated worker must independently confirm process exit and disk
cleanup. Normal terminal registration reconciliation then releases the slot.
Credential intent is never replayed or transferred. Unknown worker identity,
status or credential delivery is not eligible for proactive deregistration.

Worker API v1, fleet configuration v1 and broker journal v1 are unchanged. The
existing `RegistrationCheckedAt` field also records live deregistration attempts
before the request, preserving retry throttling across broker restarts. Upgrade
or roll back the broker using the controlled restart procedure; workers, images
and network rules need no update. Source tests cover busy/job-start races,
identity fencing, API failures, restart and quota retention. Live acceptance of
idle exit and job-start races is still required before production rollout.
Standalone controller idle draining remains tracked separately in
[Chickadee issue 26](https://github.com/plover-digital/chickadee/issues/26).

### Offline registration observation (experimental)

Use the unprivileged broker binary with both
`-observe-registration <assignment-id>` and
`-observation-backend <client-id>:<installation-id>:<runner-group-id>:<scale-set-id>`.
Obtain the original identity from independent trusted records. The queue archive
is mutable and cannot establish historical identity by itself. If that identity
cannot be established, leave the assignment unresolved.

This mode needs exclusive broker state ownership and GitHub connectivity.
Plan a controlled broker stop and retain fallback capacity. The command refuses
a busy lock, noncanonical broker state, mismatched generation or backend,
and any assignment except a completed, credential-uncertain execution strictly
past the ten-minute guard. It uses the existing App authentication exchanges
and reads the scale set and runner name. It opens no listener, issues no JIT
configuration and never removes runners. An explicit empty result is required.

On success, the broker atomically writes a private version 1 observation to
`registration-absence-<assignment-id>.json` in its state directory. It binds
the assignment, VM, worker generation, queue, backend and observation times.
A successful repeat replaces the previous observation. A failed command must
never be treated as confirmation, even if a file exists. This point-in-time
record cannot establish permanent absence or authorize journal rotation.
No consumer is enabled. The original uncertainty and check timestamps remain
unchanged. Broker journal, configuration and worker API stay at v1.

Stage with fixture state first. Verify the release includes existing placement
protections before any rollout. Restart the original broker after the offline
check and verify fallback dispatch. For rollback use the prior binary with the
same state and retain any observations for audit. Older binaries ignore them.

### Queue admission fairness and quota reloads

Admission rotates across scopes and across queues within each scope. A
continuous backlog on one label cannot always take a shared slot before another
eligible label. Every admission still requires the existing scope/global/worker
budgets and durable intent; skipping a full, incompatible or zero-demand queue
does not advance the cursors. Cursors are in memory and reset on broker restart;
repeated restarts can bias ordering. This is admission fairness, not binding a VM
to a particular GitHub job or overriding GitHub workflow/repository policy.

A scope quota change updates both current demand and the existing poller's
policy even when the per-label advertised maximum is unchanged. Queue-only
reload preserves the listener session and already allocated jobs. Lowering a
quota never releases existing executions early; admission waits until their
normal cleanup brings the scope under its new limit.

## Convergence during slow operations

Demand observations are coalesced by queue rather than replayed from a global
FIFO. Before every reconciliation, the broker consumes the latest observation
for every queue. Runner completion identities survive count replacement within
the existing bounded completion window. Listener generations fence removed or
replaced queues, and observation times prevent an older periodic read from
replacing a newer listener count. Serial periodic reads use a dedicated API
client and a five-second deadline, so listener acquisition cannot hold their
SDK mutex. A slow worker or GitHub operation can delay a pass, but it must not create a growing queue of historical scaling decisions.

Terminal registration cleanup runs separately from admission, with two in-flight
requests, independent GitHub clients, five-second deadlines and persisted
30-second retry bounds. Terminal executions precede delayed-registration checks
for uncertain completed executions. Successful guarded removal is applied by a
later reconciliation; terminal quota remains charged until then. Shutdown cancels
and joins cleanup before releasing journal ownership. Worker exit and disk
cleanup remain mandatory, and registration cleanup never force-removes a busy
runner.

A missing worker record is not proof that a timed-out reservation cannot still
commit. Workers with outstanding assignments absent from authenticated inventory
are excluded from new placement while their capacity remains charged. This
prevents multiple durable intents from claiming the same apparently free slot.
Other authenticated workers may continue serving eligible demand.

If a credential-free reservation intent never materialized and its demand was
withdrawn, the broker idempotently establishes the original reservation without
sealing it or requesting credentials. The worker's ordinary reservation deadline
then provides process-exit and disk-cleanup proof. It does not infer cancellation
from a 404, release quota early, replay credentials or change the reserved
profile. Missing hosts, identity changes or failed reservation recovery retain
quota until authoritative reconciliation is possible. Worker profile/generation
changes still require resolving outstanding assignments first.

### Saturated worker journals

Worker API v1 inventory holds at most 1,024 records. Roost excludes full
inventories from warm and cold placement even when a legacy worker still
advertises capacity. A lost Reserve response normally retains quota.
A credential-free, unbound intent can be retired only after an authenticated
not-found response and matching drained, empty worker capacity with a full
set of distinct terminal tombstones for the same generation, excluding that
assignment. These tombstones are immutable until generation rotation fences
the old requests. Roost persists the retirement before scheduling more work.
No VM usage or completion credit is created. A partition, stale profile,
missing proof or uncertain credential state keeps the assignment accounted.
Rotation still requires operator action.

### Broker history and restart

The broker writes completed VM usage before compacting the active journal at
2,048 assignments or 4 MiB. This also runs at startup before new placement.
Only completed, VM-bound, credential-certain records older than ten minutes
and below their queue's highest durable demand revision can move. The latest
revision and its credits survive restart. Unresolved work remains in the
active snapshot and continues counting against limits.

The broker syncs private v1 snapshots named `completed-<sha256>.json` before
replacing `assignments.json`. Keep the entire directory backed up. A crash
may leave overlapping history. Audit readers must deduplicate by assignment
ID and reject conflicting identities. Only the active file drives recovery.
The usage ledger uses a rolling 30-day window measured from the latest
completion, including on out-of-order replay. History files are never
automatically deleted. Monitor storage, active journal and usage size. Both
live files retain their 8 MiB and 10,000-row safety bounds.

Broker configuration, journal and worker API remain v1. Upgrade offline
history consumers before restarting the single broker. Verify queue
initialization and worker coverage. Roll back with the prior compatible
broker and current state, preserving all segments and newer work.
