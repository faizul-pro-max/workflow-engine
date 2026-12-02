# workflow-engine

A visual workflow and approval engine. You define a workflow as a state machine in JSON (or draw it in the React Flow editor). Each transition can have role-based access, a CEL guard expression, multi-party approval rules (ANY_ONE / ALL / QUORUM, with self-approval prevention), and post-actions. Host applications create instances for their business entities, such as shipments or invoices, and drive them over a REST API. Every state change is audited, and webhooks are sent to the host through a transactional outbox that signs each request with HMAC-SHA256.

Project documents:
- [REQUIREMENTS.MD](REQUIREMENTS.MD) is the original specification.
- [PLAN.MD](PLAN.MD) is the implementation plan. It holds the frozen contracts, the work packages and the assumptions A1–A25.
- [Tracker.MD](Tracker.MD) shows the status of each work package and the project log.
- ["technical details.md"](technical%20details.md) records observations and decisions made during implementation. Read it before you integrate.

---

## Architecture

The engine has three layers in a ports-and-adapters (hexagonal) design.

```
            ┌──────────────────────────── inbound adapters ───────────────────────────┐
  host app ─┤  REST API (internal/api, net/http ServeMux)   React Flow editor (web/)  │
            └───────────────────────────────┬─────────────────────────────────────────┘
                                            │ engine.Service
            ┌───────────────────────────────▼─────────────────────────────────────────┐
            │  Core: engine (internal/engine) ── rules (CEL) ── definition validator  │
            │        domain types (internal/domain), store port (internal/ports)      │
            └───────────────────────────────┬─────────────────────────────────────────┘
                                            │ ports.Store
            ┌───────────────────────────────▼─────────────────────────────────────────┐
            │  Outbound adapters: postgres (pgx) | mongodb (driver v2) | memory       │
            │  Outbox relay (internal/outbox) ── signed webhooks ──► WEBHOOK_URL      │
            └─────────────────────────────────────────────────────────────────────────┘
```

1. **Domain and core.** `internal/domain` holds the pure types: definitions, instances, votes, audit entries, outbox messages and event payloads. `internal/engine` implements the transition executor, quorum counting, available transitions and versioned publishing. Every write goes through one atomic `CommitTransition` that applies optimistic locking (`instance.version`) and retries with bounded, jittered backoff. `internal/rules` compiles and caches CEL guards. `internal/definition` validates and normalizes definitions.
2. **Ports.** `internal/ports/store.go` is the only persistence contract. The core never imports a database driver; `make lint` enforces this with a grep check.
3. **Adapters.** The inbound adapter is `internal/api` (REST, auth, tenant and CORS middleware). The outbound adapters are `internal/adapters/{postgres,mongodb,memory}` and the outbox relay, which claims PENDING messages with a lease, POSTs them, and marks them SENT or schedules a retry with exponential backoff. All three stores are written against the same contract suite in `internal/storetest`.

These are the key semantics. The full list is in PLAN.MD §5 and the technical details file.

| Topic | Behaviour |
|---|---|
| Version pinning | An instance stores `workflow_version` and is always evaluated against that version. Publishing a new version affects only new instances. |
| Approval rounds | A vote counts only in round `<from>:<transition>:<wf_version>:<state_seq>`. Re-entering a state, for example after a send-back loop, starts a fresh round (A5). |
| REJECT | One REJECT ends the round, sets status `REJECTED` and moves to `approval_config.reject_state` if one is set. The guard is skipped for a REJECT (A1–A3). |
| Concurrency | Optimistic locking plus a unique `(round_key, actor)` vote key. Under concurrent approvals exactly one request completes the transition. The others get `INVALID_STATE` or `DUPLICATE_VOTE`, or 409 `VERSION_CONFLICT` if the retries run out. |
| Outbox | The instance update, vote, audit entry and outbox messages are written in one transaction. Delivery is at least once and **unordered**. Hosts dedupe by `X-Event-ID` and order by `payload.instance.version`. |
| Guards | CEL variables are `doc`, `invoice`, `actor` and `ctx`. A guard that reads a **missing key raises an evaluation error** (422 `GUARD_EVALUATION_ERROR`); it does not evaluate to false. Hosts must send every key a guard reads. |

## Repository layout

```
cmd/server/                 HTTP API + outbox relay (config from env)
cmd/webhook-receiver/       host-app simulator: verifies signatures, dedupes, GET /events
internal/domain/            domain types and event payloads (frozen contract)
internal/ports/             Store interface and sentinel errors (frozen contract)
internal/engine/            executor, quorum, available transitions, publishing
internal/rules/             CEL evaluator (compile cache, cost limit)
internal/definition/        definition validator and normalizer
internal/adapters/          postgres/ (embedded migrations), mongodb/, memory/
internal/storetest/         shared store contract suite
internal/outbox/            relay, webhook sender, HMAC Sign/Verify, backoff
internal/api/               REST handlers, middleware, error mapping
internal/config/            env configuration
internal/ids/               prefixed UUIDv7 ids (inst_, vote_, evt_, msg_)
internal/deps/              build-tagged blank imports that pin module dependencies
test/e2e/                   end-to-end suite (build tag e2e) against the real binary
examples/                   customs_clearance.json
web/workflow-editor/        React Flow visual editor (Vite + TypeScript)
docker-compose.yml          postgres 16 + mongo 7 (replica set) + server (profile "app")
Dockerfile                  multi-stage server image
```

## Quick start

**Toolchain.** In this environment Go 1.27 and Node 26 are installed as tarballs under `~/.local/toolchains`. The Makefile adds them to `PATH`. When you run `go` or `npm` directly, export the path first:

```bash
export PATH=$HOME/.local/toolchains/go/bin:$HOME/.local/toolchains/node/bin:$PATH
```

**Without a database (memory driver; no Docker needed):**

```bash
make receiver        # terminal 1: webhook receiver on :9090, WEBHOOK_SECRET=dev-secret
DB_DRIVER=memory WEBHOOK_URL=http://localhost:9090/webhook WEBHOOK_SECRET=dev-secret \
  go run ./cmd/server   # terminal 2: API on :8080
```

`make run-memory` also starts the server, but without a webhook URL, so outbox messages stay PENDING.

**With PostgreSQL or MongoDB (`make up` needs Docker):**

```bash
make up              # docker compose: postgres:16 and mongo:7 (single-node replica set), waits for healthy
make run-pg          # DB_DRIVER=postgres; migrations run automatically (AUTO_MIGRATE=true)
make run-mongo       # DB_DRIVER=mongo; collections and indexes created on boot
make down            # or `make reset` to also delete the volumes
```

To run the server inside compose, use `DB_DRIVER=mongo docker compose --profile app up --build`.

### Database drivers

| `DB_DRIVER` | Connection | Notes |
|---|---|---|
| `memory` | – | In-process and non-durable. Use it for demos, editor development and e2e. Passes the full contract suite. |
| `postgres` | `POSTGRES_DSN`, optional `POSTGRES_SCHEMA` | Embedded SQL migrations guarded by an advisory lock. A non-empty schema is created and set as `search_path`; e2e uses this for isolation. |
| `mongo` | `MONGO_URI`, `MONGO_DATABASE` | Requires a replica set for transactions. URIs **must** include `directConnection=true` with the compose setup. |

### Configuration

All settings come from environment variables; see [.env.example](.env.example) and PLAN.MD §1.5. The most important ones:

| Var | Default | |
|---|---|---|
| `HTTP_ADDR` | `:8080` | |
| `DB_DRIVER` | `postgres` | `postgres`, `mongo` or `memory` |
| `API_TOKEN` | empty | When set, `/v1/*` requires `Authorization: Bearer <token>` |
| `REQUIRE_TENANT` | `false` | When true, `X-Tenant-ID` is mandatory |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:5173` | Comma-separated list; `*` is allowed |
| `ENGINE_MAX_RETRIES` | `5` | Optimistic-lock retries (values `<= 0` mean the default) |
| `WEBHOOK_URL` / `WEBHOOK_SECRET` | empty | When `WEBHOOK_URL` is empty the relay does not start. A secret is required when a URL is set. |
| `OUTBOX_POLL_INTERVAL`, `OUTBOX_BATCH_SIZE`, `OUTBOX_LEASE`, `OUTBOX_CONCURRENCY`, `OUTBOX_MAX_ATTEMPTS`, `OUTBOX_BACKOFF_BASE`, `OUTBOX_BACKOFF_MAX` | `1s`, `20`, `30s`, `4`, `8`, `1s`, `5m` | Relay tuning. `OUTBOX_LEASE` must be greater than `WEBHOOK_TIMEOUT`. |

## API reference (summary)

The frozen contract is PLAN.MD §2.10. Every error has the body `{"error":{"code","message","details?"}}`. List endpoints return `{"items":[...]}`.

| Method & path | Purpose |
|---|---|
| `GET /healthz`, `GET /readyz` | Liveness and readiness (readiness pings the store) |
| `POST /v1/workflows` | Create a workflow (version 1). Returns 409 if it already exists and 400 `INVALID_DEFINITION` with `details` if invalid. |
| `POST /v1/workflows/{id}/versions` | Publish version N+1 |
| `GET /v1/workflows/{id}`, `GET /v1/workflows/{id}/versions/{v}` | Get the latest or a specific version |
| `POST /v1/workflows/validate` | `{"valid","issues"}`. Never persists. |
| `POST /v1/cel/validate` | `{"expression"}` → `{"valid","issues":[{"message","line","column"}]}` |
| `POST /v1/instances` | Create an instance. `workflow_version` 0 means the latest; `created_by` is required. |
| `GET /v1/instances?entity_type=&entity_id=` | Look up instances by business entity |
| `GET /v1/instances/{id}` | Get an instance, including all its votes |
| `GET\|POST /v1/instances/{id}/available-transitions` | List transitions for an actor (`?actor_id=&roles=a,b`, or a body that may include a hypothetical `entity_context`) |
| `POST /v1/instances/{id}/transitions/{tr}` | Execute a transition or cast a vote. Outcomes: `TRANSITIONED`, `VOTE_RECORDED`, `REJECTED`. |
| `GET /v1/instances/{id}/audit` | Ordered audit trail |

Error codes: 400 `INVALID_REQUEST` / `INVALID_DEFINITION` / `INVALID_EXPRESSION`, 401 `UNAUTHORIZED`, 403 `FORBIDDEN` (role or self-approval), 404 `NOT_FOUND` (also for other tenants' resources), 409 `ALREADY_EXISTS` / `VERSION_CONFLICT`, 422 `GUARD_FAILED` / `GUARD_EVALUATION_ERROR` / `DUPLICATE_VOTE` / `INVALID_STATE`.

### Walkthrough: customs clearance

The example workflow ([examples/customs_clearance.json](examples/customs_clearance.json)) has the states `draft → pending_check → approved | rejected`. The approval step uses QUORUM 2 with self-approval prevention.

```bash
API=http://localhost:8080
H='Content-Type: application/json'          # add -H "Authorization: Bearer $API_TOKEN" if API_TOKEN is set

# 1. Publish (201, version 1)
curl -s -X POST $API/v1/workflows -H "$H" --data @examples/customs_clearance.json

# 2. Create an instance for a shipment. Send every key the guards read.
INST=$(curl -s -X POST $API/v1/instances -H "$H" -d '{
  "workflow_id":"wf_customs_clearance","entity_type":"shipment","entity_id":"SHP-1001","created_by":"usr_maker",
  "entity_context":{"doc":{"has_invoice":false,"has_bol":true,"hs_verified":false},"invoice":{"amount":5000}}}' | jq -r .instance_id)

# 3. Submitting without an invoice fails: 422 GUARD_FAILED
curl -s -X POST $API/v1/instances/$INST/transitions/tr_submit_review -H "$H" \
  -d '{"actor":{"id":"usr_maker","roles":["agent_maker"]}}'

# 4. Submit with the invoice attached (deep-merged into the stored context): TRANSITIONED to pending_check
curl -s -X POST $API/v1/instances/$INST/transitions/tr_submit_review -H "$H" \
  -d '{"actor":{"id":"usr_maker","roles":["agent_maker"]},"entity_context":{"doc":{"has_invoice":true}}}'

# 5. What can checker_1 do?
curl -s "$API/v1/instances/$INST/available-transitions?actor_id=checker_1&roles=compliance_checker"

# 6. Two approvals (QUORUM 2): VOTE_RECORDED (remaining_approvals 1), then TRANSITIONED with status COMPLETED.
#    The maker gets 403 (self-approval) and a repeated vote gets 422 DUPLICATE_VOTE.
for who in checker_1 checker_2; do
  curl -s -X POST $API/v1/instances/$INST/transitions/tr_approve -H "$H" \
    -d "{\"actor\":{\"id\":\"$who\",\"roles\":[\"compliance_checker\"]},\"decision\":\"APPROVE\"}" | jq '{outcome, status: .instance.status, approval}'
done
#    A "decision":"REJECT" instead ends the instance with status REJECTED in state "rejected".

# 7. Audit trail: CREATED, TRANSITIONED, VOTE_RECORDED, TRANSITIONED
curl -s $API/v1/instances/$INST/audit | jq '.items[] | {action, actor_id, from_state, to_state}'

# 8. Webhooks seen by `make receiver`
curl -s localhost:9090/events | jq '.items[] | {event_type, instance_version, current_state, deliveries}'
```

## Webhooks

Every committed change produces one lifecycle event: `workflow.instance.created`, `workflow.transition.completed`, `workflow.vote.recorded` or `workflow.transition.rejected`. When a transition completes, each `post_actions` entry whose target is a distinct event name produces one more event; see A10 in PLAN.MD. The relay sends:

```
POST $WEBHOOK_URL
Content-Type: application/json
User-Agent: workflow-engine-relay/1
X-Event-ID: msg_...            (== payload.event_id; dedupe on it)
X-Event-Type: workflow.vote.recorded
X-Signature-256: sha256=<hex(HMAC-SHA256(WEBHOOK_SECRET, raw body))>
```

Any non-2xx response is retried with exponential backoff, up to `OUTBOX_MAX_ATTEMPTS`. Always verify the signature over the **raw** body before parsing it:

```go
import "github.com/faizulg/workflow-engine/internal/outbox" // or use the stdlib equivalent below

func handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if !outbox.Verify(secret, body, r.Header.Get("X-Signature-256")) { // constant-time
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	if alreadyProcessed(r.Header.Get("X-Event-ID")) { // at-least-once delivery
		w.WriteHeader(http.StatusOK)
		return
	}
	// decode domain.EventPayload; order by payload.instance.version, not by arrival
}

// Stdlib equivalent:
//   mac := hmac.New(sha256.New, secret); mac.Write(body)
//   ok := hmac.Equal([]byte(header), []byte("sha256="+hex.EncodeToString(mac.Sum(nil))))
```

`cmd/webhook-receiver` (`make receiver`) is a ready-made simulator. It reads `ADDR` (default `:9090`), `WEBHOOK_SECRET` (required) and `FAIL_FIRST_N`, which makes it answer the first N deliveries of every event with 500 to demonstrate retries. It returns 401 for a bad signature, dedupes by `X-Event-ID`, logs each event and lists them on `GET /events` (filters: `?instance_id=`, `?event_type=`).

## Host app demo

`examples/host-app` is a minimal Express + single-HTML-page host application with hardcoded users and roles. It demonstrates available actions, approvals and rejects, role changes, and signed webhook handling end to end. See [examples/host-app/README.md](examples/host-app/README.md) (`make demo`). `make proxy` starts nginx on :8088 as a single entry point: `/` serves the editor, `/v1` the engine and `/demo/` the demo (`deploy/nginx/nginx.conf`).

## Visual editor

The editor lives in `web/workflow-editor`. It is built with React Flow, Vite and TypeScript, and is both a demo app and a library entry point (`WorkflowEditor`, the types and the serializer). It draws states and transitions, edits roles, guards (with live CEL validation through `/v1/cel/validate`), approval rules and post-actions, validates definitions through the server and publishes them.

```bash
make web-install     # npm ci
make run-memory      # API on :8080 (CORS allows http://localhost:5173 by default)
make web-dev         # Vite dev server on http://localhost:5173
make web-test web-typecheck web-build
```

The Vite dev server proxies `/v1` and `/healthz` to `http://localhost:8080`, so the demo app needs no CORS setup in development. `npm run build` writes the demo app to `dist/app`; `npm run build:lib` writes the embeddable library to `dist/lib`, with `react` and `@xyflow/react` as external peer dependencies. `<WorkflowEditor>` props: `definition`, `onChange`, `onPublish`, `apiBaseUrl`, `apiToken`, `tenantId`, `celValidator`, `readOnly`, `height`, `className`.

## Testing

| Level | Command | What it covers | Needs |
|---|---|---|---|
| Unit | `make test` (`go test -race ./...`) | Engine (with fakes and with real CEL plus the memory store), rules, validator, API handlers, config, relay, receiver | Go and gcc (for `-race`) |
| Store contract suite | part of `make test` for memory; `internal/storetest` | 32 shared cases (optimistic locking, duplicate votes, outbox claim and lease, UTC times) that every adapter must pass | – |
| Integration | `make test-pg`, `make test-mongo` (`TEST_POSTGRES_DSN` / `TEST_MONGO_URI`, `REQUIRE_INTEGRATION=1`) | The contract suite against real databases, using a schema or database per subtest | Docker |
| End-to-end | `make e2e-memory`; `make e2e` (postgres and mongo) | The real `cmd/server` binary over HTTP (see below) | Docker for pg/mongo |
| Editor | `make web-test web-typecheck` | Serializer, graph checks, component smoke tests | Node |

The e2e suite (`test/e2e`, build tag `e2e`) builds the server, plus the receiver, with `-race` when the tests run with `-race`. For each driver in `E2E_DRIVERS` it starts the server on a free port with a fresh `POSTGRES_SCHEMA=e2e_<rand>` or `MONGO_DATABASE=wf_e2e_<rand>`, which is dropped afterwards, and an in-process webhook receiver that verifies signatures. A driver whose `E2E_POSTGRES_DSN` / `E2E_MONGO_URI` is unset is skipped, unless `REQUIRE_INTEGRATION=1`. The scenarios:

- **Auth token:** missing or wrong token gives 401; the probes stay open.
- **Publish and versions:** 201, 409 on a duplicate, v2 publish, latest and by-version reads, and `INVALID_DEFINITION` details.
- **CEL validate:** a valid and an invalid expression.
- **Customs happy path:** guard failure, submit, self-approval 403, wrong role 403, QUORUM votes, `DUPLICATE_VOTE`, available transitions per actor, COMPLETED, then `INVALID_STATE`, the audit order and the entity lookup.
- **Reject path:** `reject_state` is applied and REJECT bypasses the guard.
- **Version pinning:** a v1 instance in flight keeps v1 guard and quorum; new instances get v2.
- **Round reset:** a send-back loop starts a fresh round and earlier votes are not counted.
- **Available transitions:** depend on role, guard, a hypothetical context and self-approval.
- **Concurrency:** 15 concurrent approvers give exactly one TRANSITIONED and one VOTE_RECORDED, no 5xx and no lost votes.
- **Tenant isolation:** another tenant's resources return 404.
- **Webhooks:** every audit entry is reconciled with exactly one signed, deduped webhook whose versions run 1..n; post-action events; retries after the receiver returns 500 three times.
- **Receiver binary:** the real `cmd/webhook-receiver` with `FAIL_FIRST_N=1`.

```bash
E2E_DRIVERS=memory go test -tags e2e -race -count=1 -v ./test/e2e/...
E2E_DRIVERS=postgres,mongo E2E_POSTGRES_DSN=... E2E_MONGO_URI=... REQUIRE_INTEGRATION=1 go test -tags e2e -count=1 -v ./test/e2e/...
```

## Known limitations and verification status

- **Verified on Docker (2026-12-02):** the contract suite passes 3/3 runs under `-race` on live PostgreSQL 16 and MongoDB 7.0 (single-node replica set). The e2e suite passes on postgres and mongo. The Docker image builds and runs the customs flow on both drivers. See Tracker.MD for the log.
- MongoDB needs a high open-file limit. The compose file sets `ulimits.nofile=64000`; with Docker's common default of 1024, mongod crashes (WiredTiger `Too many open files`) once enough collections and indexes exist. Apply the same limit in any other deployment.
- The editor has been exercised through its dev proxy against the live API but not visually inspected in a browser in this environment.
- Webhook delivery is at least once and unordered (`OUTBOX_CONCURRENCY` > 1). Messages that fail `OUTBOX_MAX_ATTEMPTS` times become FAILED, and there is no API to replay them.
- All post-actions go to a single `WEBHOOK_URL`. Targets are event names, not URLs (A10).
- Auth is a static bearer token plus a trusted `X-Tenant-ID` header. Real authentication (JWT/mTLS) belongs to a gateway. `workflow_id` is globally unique, not per tenant.
- There is no pagination and no endpoint to list or delete workflows. gRPC is out of scope.
- The CEL program cache is unbounded; in practice the immutable definition set bounds it.
- `ENGINE_MAX_RETRIES=0` does not disable retries; it means the default of 5.
