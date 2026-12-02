# Technical Details: Observations & Assumptions

This file records the decisions the spec leaves open, and anything observed during implementation that deviates from or clarifies REQUIREMENTS.MD / PLAN.MD.

## 1. Environment observations

| # | Observation | Impact |
|---|---|---|
| E1 | Go, Node and Docker were not installed. The system-wide `sudo apt` install was blocked by the permission policy. | Go 1.27.4 and Node 26.14.0 were installed as tarballs under `~/.local/toolchains`. The Makefile prepends them to `PATH`. |
| E2 | Docker was initially unavailable; the user installed it later the same day (Compose v5.8.1). | `docker-compose.yml` is written but has not been validated. Postgres/Mongo integration tests self-skip (`TEST_POSTGRES_DSN`/`TEST_MONGO_URI` unset). Adapter correctness is verified only by compilation and code review until Docker exists. |
| E3 | `github.com/google/cel-go` now declares its module path as `cel.dev/cel-go` (v0.33.4). | All imports use `cel.dev/cel-go/cel` and `cel.dev/cel-go/ext`. PLAN.MD references to `github.com/google/cel-go` should be read as `cel.dev/cel-go`. |
| E4 | Pinned versions: pgx/v5 v5.13.0, mongo-driver/v2 v2.10.1, uuid v1.6.0, testify v1.12.1. | Agents must verify API names with `go doc` against these versions. |

## 2. Spec ambiguities and assumptions (from PLAN.MD §5)

| # | Topic | Assumption |
|---|---|---|
| A1 | Reject target | Additive `approval_config.reject_state`. A REJECT sets status `REJECTED`; `current_state` becomes `reject_state` if set, else stays at `from`. |
| A2 | REJECT under QUORUM/ALL | A single REJECT ends the round and rejects the instance. |
| A3 | Guard on REJECT | Skipped. RBAC, self-approval and duplicate-vote checks still apply. |
| A4 | ALL without eligible_count | Validator error; at runtime 0 means never met. |
| A5 | Vote rounds on re-entry | Additive `WorkflowInstance.StateSeq`; round key `<from>:<tr>:<wf_version>:<state_seq>`. |
| A6 | Decision on non-approval transitions | Empty or APPROVE is ignored; REJECT returns 400. Approval transitions default to APPROVE. |
| A7 | required + empty strategy | Normalized to `ANY_ONE`. |
| A8 | prevent_self_approval | Compares only to `created_by`; applies to every decision and transition kind when set. |
| A9 | Non-approval move during a pending round | The round is abandoned (state_seq changes). |
| A10 | Post-action WEBHOOK target | A logical event type, not a URL. Single `WEBHOOK_URL` destination (avoids SSRF). Distinct targets add extra outbox messages only on TRANSITIONED. |
| A11 | Tenant & auth | Optional bearer `API_TOKEN`, optional `X-Tenant-ID`; a cross-tenant read returns 404. `workflow_id` is globally unique. |
| A12 | Available transitions | Excludes terminal instances, RBAC/self-approval failures, actors who already voted, and false guards on non-approval transitions. Guard errors count as false. |
| A13 | IDs | Server-generated prefixed UUIDv7 (`inst_`, `vote_`, `evt_`, `msg_`). |
| A14 | entity_context merge | Deep merge, request wins; arrays/scalars replace; persisted on every commit. |
| A15 | CEL variables | `doc`, `invoice`, `actor` (dyn), `ctx` (whole map); cross-type numeric comparisons on. |
| A16 | Outbox payload | `domain.EventPayload`; `event_id == message_id == X-Event-ID`. HMAC over the exact bytes sent. |
| A17 | Outbox attempts | Every Mark* increments attempts; FAILED when attempts reach max; at-least-once delivery. |
| A18 | No WEBHOOK_URL | The relay is not started; messages stay PENDING. |
| A19 | Version numbering | Server-assigned (create gives 1, publish gives latest+1). |
| A20 | Instance version | Starts at 1; state_seq starts at 0. |
| A21 | Timestamps | UTC, truncated to milliseconds. |
| A22 | Unknown or wrong-state transition | `ErrInvalidState` (422). |
| A23 | Extra validator rules | Exactly one INITIAL; no transitions out of FINAL; id charset. Unreachable states are a warning. |
| A24 | Extra endpoints | GET definitions, validate endpoints, list instances, healthz/readyz. |
| A25 | Mongo votes | Separate `approval_votes` collection with a unique index. |

## 3. Implementation observations (appended as work progresses)

- WP0: The frozen contract files were extracted verbatim from PLAN.MD §2 (line ranges), so the plan and the code cannot drift.

### WP1: CEL evaluator and validator
- CEL issue columns are converted to 1-based (cel-go reports 0-based). Line is 1-based; 0 means no location.
- `doc`/`invoice` are bound to `{}` when missing or null; `ctx` is `{}` when the context is nil. `actor` is always `{id, roles}`, and a context `actor` key is only readable as `ctx.actor`.
- Check accepts an output type of `bool` or `dyn`. A non-bool runtime result gives `ErrEvaluation`.
- A missing key (e.g. `doc.nope == true`) is a runtime **error** (`ErrEvaluation`), not false. CEL error absorption makes `a || b` true if either side is true. The engine treats ErrEvaluation as a false guard in available-transitions, and as 422 GUARD_EVALUATION_ERROR on execute.
- Compile errors are not cached. The cost limit is 100,000. Cancellation surfaces as ErrEvaluation.
- INVALID_ID applies to workflow/state/transition ids, not to roles or post-action targets.
- Zero INITIAL states shows up as INITIAL_STATE_MISSING/WRONG_TYPE; several give one MULTIPLE_INITIAL_STATES at path `states`.
- DUPLICATE_*_ID is reported on the later occurrence.
- APPROVAL_FIELDS_IGNORED (warning) fires once per transition when required=false and strategy/min/eligible/reject_state is set. prevent_self_approval is exempt (A8).
- Reachability is a BFS over `to` edges plus `reject_state` (only when required=true).
- Post-action type must be exactly `WEBHOOK` or `EVENT`.
- `Validate` does not normalize; callers use `Validate(Normalize(def), eval)`. Normalize deep-copies slices but shares the Meta/Config maps.

### WP4: PostgreSQL adapter (not yet verified against a live DB)
- `Open` is lazy (pgxpool); connection errors surface at Ping/Init.
- Schema isolation: the quoted schema is set as the `search_path` startup param. Init takes an advisory lock, creates the schema, then `schema_migrations`, and applies each embedded migration in its own tx.
- CommitTransition: `UPDATE … WHERE instance_id AND version RETURNING`; on no row, a `SELECT 1` distinguishes NotFound from VersionConflict. Then vote, audit and outbox (batch) are inserted and the votes reread in the same tx. Version conflicts are **never** detected via 23505 (unlike the REQUIREMENTS §6 hint).
- 23505 on constraint `uq_votes_round_actor` gives ErrDuplicateVote; any other 23505 gives ErrAlreadyExists; an FK violation (missing definition) gives ErrNotFound.
- Reads of an instance plus its votes use a read-only REPEATABLE READ tx (consistent snapshot).
- ID ordering uses `COLLATE "C"` so DB order matches Go byte order.
- The outbox payload is stored as JSONB (key order/whitespace may change, harmless: the relay signs the bytes it sends). ClaimPending re-sorts in Go because `UPDATE…RETURNING` is unordered; under contention a claimer may get fewer than batchSize rows.
- Extra index `idx_votes_instance (instance_id, voted_at, vote_id)`.
- A nil entity_context is stored as `{}` and reads always return a non-nil map; nil roles are stored as `[]`.

### WP3: Store contract suite + memory adapter
- Comparison: structs compared after a JSON round-trip with null/empty dropped (nil == empty). `entity_context`/`meta`/`details`/`config` compared exactly after a JSON round-trip. Outbox payloads use `JSONEq`.
- **Every returned time must be in `time.UTC`.** Adapters must call `.UTC()` on read; this is a likely pitfall for mongo-driver v2.
- Lease boundaries are inclusive: `next_retry_at <= now` and `locked_until <= now` are due. Claim sets `updated_at` and leaves `attempts` alone.
- CommitTransition takes its identity from `cmd.Instance.InstanceID` and ignores immutable fields, `Version` and `Votes` in cmd. Votes are added only via CommitTransition (CreateInstance ignores `inst.Votes`).
- Error precedence in Commit: NotFound, then VersionConflict, then DuplicateVote.
- Memory adapter: JSON round-trip deep copies (ints come back as float64, like real DBs); a non-JSON-able context is rejected; a cancelled ctx returns `ctx.Err()`. A reused vote/event/message id gives ErrAlreadyExists (not covered by the contract).
- Test ids like `evt_0`, `wf-seed` are plain text: DB id columns must not be UUID-typed.
- Concurrency tests have bounded retry loops (max 1000), so a broken adapter fails rather than hangs.

### WP5: MongoDB adapter (not yet verified against a live DB)
- Client options: `SetBSONOptions{DefaultDocumentMap, BinaryAsSlice}`, plus a `normalize` pass: nested docs become `map[string]any`, arrays `[]any`, all numbers `float64`, dates UTC `time.Time`, ObjectID a hex string, Decimal128 a string, Binary `[]byte`.
- Free-form maps (entity_context, meta, config, details) are stored as native BSON documents (queryable). A nil map is stored as null and reads back nil.
- The outbox payload is stored as a BSON **string**, so the exact bytes are kept.
- `_id`: definitions use `"<workflow_id>:<version>"` (lookups use the unique `(workflow_id,version)` index); everything else uses its domain id.
- Transactions are manual sessions (read concern snapshot, write concern majority, primary). Code 112 or a `TransientTransactionError` label gives ErrVersionConflict (the engine retries). `UnknownTransactionCommitResult` triggers one commit retry. Aborts use `context.WithoutCancel`.
- Duplicate key is ErrDuplicateVote only if the message names `uq_votes_round_actor`; otherwise ErrAlreadyExists (mirrors the Postgres constraint-name check).
- Reads (GetInstance/List) run in a read-only tx with read concern `local` for an instance+votes snapshot without majority lag.
- Known edge: a concurrent CreateInstance with the same id may surface as VersionConflict (write conflict) instead of AlreadyExists; ids are server-generated, so practically moot.
- ClaimPending: one `FindOneAndUpdate` per message, sorted `{next_retry_at, _id}`, outside a tx. On a mid-batch error, already-claimed messages become reclaimable on lease expiry.
- The URI is used verbatim; dev/test URIs **must** include `?directConnection=true` (the replica-set member is advertised as `localhost:27017` inside the container).
- Decoder gotcha: decoding into a reused struct merges maps, so always decode into fresh values.

### WP2: Engine
- Tenant visibility is strict: `callerTenant == "" || == resource.TenantID`. A tenant-less resource is **not** visible to a tenant caller.
- CreateWorkflow: a body tenant_id that conflicts with the caller tenant gives 400; otherwise the caller tenant wins. PublishVersion inherits the tenant from latest. An empty body workflow_id takes the path id.
- Publish order: Normalize, then stamp Version/CreatedAt/Tenant, then Validate. Version allocation retries 3 times on ErrAlreadyExists.
- The entity_context is JSON-normalized up front; a non-encodable value gives 400. Nil/empty is persisted as `{}`. MergeContext deep-copies.
- Guard errors on execute pass through (422 GUARD_EVALUATION_ERROR). With CEL `false || <missing key>` is an error, so **hosts should send every key a guard reads**.
- ALL with eligible_count=0 reports required=0/remaining=0 (never met).
- REJECT bumps state_seq only if reject_state differs from the current state. The reject vote is not counted in approve_count.
- Audit details on approval transitions: decision, vote_id, round_key, approve_count, required_approvals (+comment). Non-approval transitions record only the comment.
- Post-action messages only for WEBHOOK/EVENT types; others are ignored at runtime (the validator rejects them anyway).
- The retry backoff exponent is capped at 2^8 and stops early on ctx cancellation.
- Concurrency proof: 20 concurrent approvers on QUORUM 3 against the memory store give exactly 1 TRANSITIONED, 2 VOTE_RECORDED and 17 ErrInvalidState.

### WP6: Outbox relay, API, config, server
- Backoff is `base*2^(n-1) + jitter` with n = attempts+1 (the first retry waits about `base`), capped at OUTBOX_BACKOFF_MAX.
- A send aborted by shutdown does **not** consume an attempt; the lease expires and the message is redelivered. Mark* calls run on a detached 5s context so completed deliveries are recorded during shutdown.
- A lost lease (Mark* gives ErrNotFound) is logged as a warning and ignored.
- **Webhook ordering is not guaranteed**: the relay sends up to OUTBOX_CONCURRENCY messages in parallel. In the smoke test `vote.recorded` arrived before an earlier `transition.completed`. Receivers must use `payload.instance.version` to order events and `X-Event-ID` to dedupe.
- A body over 1 MiB gives 400 INVALID_REQUEST (no 413 in the contract). Unknown routes and wrong methods give a JSON 404.
- Middleware order: CORS, then auth, then tenant. Preflights return 204 without a token.
- Body `tenant_id` must equal X-Tenant-ID; with no header, a body tenant_id is rejected (400).
- Config: OUTBOX_LEASE > WEBHOOK_TIMEOUT is always enforced; WEBHOOK_URL must be absolute http(s).
- **Quirk:** `ENGINE_MAX_RETRIES=0` does not disable retries; the engine treats `MaxRetries <= 0` as the default of 5 (frozen Options semantics). Use 1 for minimal retrying.
- The Dockerfile copies only go.mod/go.sum/cmd/internal and assumes a `golang:1.27-alpine` image. Not built (no Docker).
- Server timeouts: ReadHeader 10s, Read 30s, Write 60s, Idle 120s; store Open/Init 60s; JSON logs to stdout.

### WP7: React Flow editor
- Stack: Vite 8.4, React 18.3, @xyflow/react 12.12.1 (v12 chosen though v13 exists; the spec allows either), TypeScript 7.0 (native compiler, strict + `noUncheckedIndexedAccess`), vitest 5 + jsdom.
- Builds: `dist/app` (demo host) and `dist/lib` (`npm run build:lib`, React and @xyflow/react external).
- `<WorkflowEditor definition onChange onPublish apiBaseUrl apiToken tenantId className />`; without `onPublish` it publishes via REST itself (POST /versions, falling back to create on 404).
- Server treated as "unavailable" on a network error, timeout, 502/503/504 or a non-envelope response; editing never blocks; client checks still gate Publish.
- CEL live check: 400ms debounce, AbortController, LRU cache, plus an offline heuristic when the server is down.
- Positions are persisted in `state.meta.position` (integers); unknown keys round-trip losslessly.
- onChange is suppressed during a drag. The host `definition` prop reloads only when its JSON differs from the last emission, so echoing it back is safe.
- Client graph checks now mirror `internal/definition/validator.go` exactly, except CEL_COMPILE_ERROR, which stays server-side by design, so client and server issues dedupe by (path, code). Five divergences were fixed: MULTIPLE_INITIAL_STATES path, reject_state reachability only when required=true, INITIAL_STATE_MISSING on empty states, EMPTY_ALLOWED_ROLES only on length 0, duplicate state ids skipped in reachability.
- Dev proxy: `/v1` and `/healthz` go to `http://localhost:8080`.

### WP8: E2E, receiver, README
- `E2E_DRIVERS` defaults to `memory`. Each driver runs its own server subprocess on a free port, with an isolated `POSTGRES_SCHEMA=e2e_<rand>` / `MONGO_DATABASE=wf_e2e_<rand>` that is dropped afterwards.
- The e2e binaries are race-built when tests run with `-race`, so a server data race, panic or non-zero exit fails the suite.
- Webhook expectations are derived from the audit trail: one lifecycle event per audit entry plus post-action events on TRANSITIONED only. This held exactly on memory (35 events, 0 bad signatures, retries after 3x500 deduped).
- Under 15 concurrent approvers (ENGINE_MAX_RETRIES=20, memory): 0 409s; the losers got INVALID_STATE.
- The receiver's `FAIL_FIRST_N` counts per event id; `GET /events` returns `{"items","stats"}`.
- The test package imports pgx/mongo for cleanup (outside `internal/`, so the vendor-leak lint is unaffected).

## 4. Coordinator fixes and final notes
- WP0 bug: the compose file was extracted with a leading markdown fence; WP6 caught it and it was fixed.
- `.env.example` no longer has inline comments (they break `docker --env-file`).
- Makefile e2e targets now pass `$(RACE)`.
- Branching: all work is on `integration` (forked from `main`). Worktrees ../wf-wp1..8 were removed after merge; their branches are kept for history.
- **Not verified in this environment:** live Postgres/Mongo behaviour (SQL, transactions, SKIP LOCKED, the Mongo replica-set healthcheck), the Docker image build, and visual rendering of the editor in a browser.

## 5. Docker verification findings (2026-12-02)
- **MongoDB open-file limit:** Docker's default `nofile` here is 1024. Each contract-suite subtest creates a database with ~6 collections and ~8 indexes (each a WiredTiger file), and dropped collections release their files lazily. mongod hit EMFILE and aborted with a WiredTiger fatal assertion (`__posix_directory_sync`). Fix: `ulimits: nofile: {soft: 64000, hard: 64000}` on the mongo service (MongoDB's documented recommendation). **Production deployments must set the same limit.**
- Lesson: the earlier "pass" was a single short run; the failure appeared only on the second run, once files accumulated. Contract suites are now run with `-count=3` as the acceptance bar.
- Both adapters passed the full contract suite on their first live run with no code changes, so the BSON normalization, transaction error mapping, SKIP LOCKED claim and constraint-name mapping all held as designed.
- Postgres contract suite: ~5s per run. Mongo: ~10s per run (majority write concern + per-test DB create/drop).
- The Docker image (`golang:1.27-alpine` build, `gcr.io/distroless/static:nonroot` runtime) builds in ~50s cold. The server logs the expected WARN when WEBHOOK_URL is unset.
- This session's shell has the docker group only via `sg docker -c ...` (group added after login); a new login shell won't need it.

## 6. Demo & reverse proxy
- `examples/host-app`: Express 5.3 host-app simulator. Its state changes only via webhooks; out-of-order delivery is handled by `instance.version`.
- nginx (`deploy/nginx/nginx.conf`) runs with `network_mode: host` because the engine, Vite and the demo run as host processes and Vite binds to localhost only; host networking is Linux-only. `absolute_redirect off` keeps redirects correct behind ngrok's https. The access log is off by default (quiet); turn it on for routing debugging.
- The demo's webhook endpoint is not reachable through the public entry point; the engine delivers to `localhost:3000/webhooks` directly.
- ngrok free plan: a second tunnel from the same agent reuses the single dev domain and ngrok **load-balances** between upstreams. Use a reverse proxy, not multiple tunnels.
