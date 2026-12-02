# Tracker: Workflow & Approval Engine

Coordinator: main Claude session. Plan: [PLAN.MD](PLAN.MD). Assumptions and observations: [technical details.md](technical%20details.md).
Models: implementation agents use **Sonnet**, the planner uses **Opus**, code exploration uses **Haiku**.

Legend: ⬜ not started · 🟦 in progress · ✅ done · ⛔ blocked · ⚠️ done with caveats

## Work packages

| WP | Scope | Owner | Branch / worktree | Status | Notes |
|---|---|---|---|---|---|
| Plan | PLAN.MD | Opus planner agent | – | ✅ | 1714 lines; saved to PLAN.MD |
| WP0 | Foundation: go.mod, frozen contracts, stubs, compose, Makefile | Coordinator | integration | ✅ | build/vet/lint green. `make up` **not run: Docker not installed** |
| WP1 | Rules (CEL) + definition validator | Sonnet agent | wp1 / ../wf-wp1 | ✅ | merged; coverage rules 94.8%, definition 98.1% |
| WP2 | Engine (executor, quorum, available transitions) | Sonnet agent | wp2 / ../wf-wp2 | ✅ | merged; 95.7% coverage; verified vs memory store + real CEL (20 concurrent approvers on QUORUM 3) |
| WP3 | storetest contract suite + memory adapter | Sonnet agent | wp3 / ../wf-wp3 | ✅ | merged; 32 contract cases; memory store passes 10x under -race; mutation-tested (7 injected bugs all caught) |
| WP4 | PostgreSQL adapter | Sonnet agent | wp4 / ../wf-wp4 | ✅ | merged; **live Postgres 16: contract suite 96/96 (32 cases × 3, -race)**; e2e pass |
| WP5 | MongoDB adapter | Sonnet agent | wp5 / ../wf-wp5 | ✅ | merged; **live Mongo 7.0 RS: contract suite 96/96 (32 cases × 3, -race)** after the compose ulimit fix; e2e pass |
| WP6 | Outbox relay + HTTP API + config + cmd/server | Sonnet agent | wp6 / ../wf-wp6 | ✅ | merged; Docker image built (golang:1.27-alpine to distroless); containerized customs flow passed on postgres and mongo |
| WP7 | React Flow editor | Sonnet agent | wp7 / ../wf-wp7 | ✅ | merged; 75 tests, build OK; verified vs live backend through the Vite proxy; client graph checks mirror the Go validator |
| WP8 | E2E, webhook receiver, README | Sonnet agent | wp8 / ../wf-wp8 | ✅ | merged; 12 e2e scenarios pass on memory, postgres and mongo |

## Environment checklist

| Item | Status |
|---|---|
| Go 1.27.4 (~/.local/toolchains/go) | ✅ |
| Node 26.14.0 (~/.local/toolchains/node) | ✅ |
| gcc (for -race) | ✅ |
| Docker + compose | ✅ installed by the user (Compose v5.8.1); this session reaches it via `sg docker` until a new login shell |

## Log

- 2026-12-02: Read REQUIREMENTS.MD. Opus planner produced PLAN.MD.
- 2026-12-02: Installed Go and Node into the user's home (the sudo apt install was denied). Docker deferred.
- 2026-12-02: WP0 done. cel-go module path changed to `cel.dev/cel-go` v0.33.4. Frozen contracts extracted verbatim from PLAN.MD §2.
- 2026-12-02: Committed WP0 on branch `integration` (main untouched). Created worktrees ../wf-wp1..7. Launched 7 Sonnet agents (WP1–WP7) in parallel.
- 2026-12-02: WP1 done and merged into integration (commit 8e6584b). Tests green with -race. Passed its integration notes to the WP2 agent.
- 2026-12-02: WP4 merged (9e79321). Integration test gated behind a build tag until storetest (WP3) lands.
- 2026-12-02: WP3 merged (bb3592f). Coordinator removed the `integration` build tag from the postgres contract test. Full `go test -race ./...` green. WP2/WP5/WP6 notified to `git merge integration`.
- 2026-12-02: WP5 merged (55df6ba + c3790b8). Adapter-level tests green; live Mongo verification pending Docker.
- 2026-12-02: WP2 merged (0ae2a83). Whole repo `go test -race ./...` green.
- 2026-12-02: WP6 merged (7572d8a). It found a stray "```yaml" fence on line 1 of docker-compose.yml (a coordinator extraction bug in WP0), which the coordinator fixed; the file now parses with services postgres/mongo/server.
- 2026-12-02: **Coordinator smoke test**: real server binary (DB_DRIVER=memory) plus a Python HMAC-verifying receiver. Ran the customs flow through REST: publish 201, create, guard fail 422, submit, available-transitions (remaining 2), self-approval 403, vote 1 VOTE_RECORDED, duplicate 422, vote 2 TRANSITIONED/COMPLETED, audit trail of 4 entries, CEL validate with line/col. 4 webhooks delivered, all signatures valid, 0 errors in the server log.
- 2026-12-02: WP8 (e2e, receiver, README) launched.
- 2026-12-02: WP7 merged. Coordinator ran the real server (memory) + `vite` dev server: /v1 proxy works, CEL syntax error returned with line/col, customs example validates clean, publish gives v1 then v2. Browser UI rendering not visually checked (no browser). Sent the WP7 agent an alignment fix for MULTIPLE_INITIAL_STATES path and reject_state reachability.
- 2026-12-02: WP7 follow-up merged (b53d9ee/dd42ed9): client checks aligned, plus 3 further mismatches found and fixed (INITIAL_STATE_MISSING on empty states, EMPTY_ALLOWED_ROLES semantics, duplicates skipped in reachability).
- 2026-12-02: WP8 merged. No bugs found in other packages. Coordinator fixes: `.env.example` inline comment moved to its own line (breaks `docker --env-file`); `e2e-memory` added to .PHONY; `$(RACE)` added to e2e targets so server data races fail e2e.
- 2026-12-02: Haiku explore agent audited the README against the editor code: only gaps were internal/ids + internal/deps missing from the layout tree, and the undocumented Vite proxy / lib build / props. All fixed.
- 2026-12-02: **Final verification on `integration`**: build, vet (incl. e2e tag), lint, `go test -race ./...` (12 packages ok), `make e2e-memory` PASS, web typecheck, 75 web tests and build OK.

## Final status

**Done:** all 9 work packages are merged on branch `integration`. Everything is verified with the in-memory store, the real CEL evaluator, the real HTTP server, the relay and the webhook receiver.

**Docker verification (2026-12-02, after the user installed Docker):**
1. ✅ `make up`: postgres and mongo healthy; the replica-set healthcheck init works (`isWritablePrimary=true`).
2. ✅ Contract suite on live DBs: Postgres 96/96 and Mongo 96/96 (32 cases × 3 runs, `-race`).
3. ✅ e2e on postgres + mongo: TestE2E/postgres and TestE2E/mongo PASS (12 scenarios each), plus TestWebhookReceiverBinary.
4. ✅ `docker compose --profile app up --build server`: image built; customs flow over REST passed with DB_DRIVER=postgres and DB_DRIVER=mongo.
5. ⬜ Visual browser check of the editor (no browser available here; proxy and API verified).
6. ⬜ Merge `integration` into `main`: the user's decision.

**Issue found and fixed during Docker verification:** the first Mongo contract run crashed mongod with `Too many open files` (container nofile=1024; each test DB creates ~14 WiredTiger files). Fixed with `ulimits.nofile: 64000` on the mongo service in docker-compose.yml. No adapter code changes were needed: both adapters passed on their first live run.
- 2026-12-02: Remote demo set up. ngrok 3.39 installed to ~/.local/toolchains/bin; one tunnel to the Vite dev server (:5173), with `/v1` proxied to the API, so the API is not exposed directly. The API was restarted with a random `API_TOKEN` (no token gives 401). `vite.config.ts` now allows `.ngrok-*` hosts only (other hosts get 403).
- 2026-12-02: Added `examples/host-app` (Express 5.3 + one HTML page, about 150 lines of JS server code). Verified by the coordinator via its API: guard false gives no actions; submit; role change makes actions appear; vote, duplicate vote, quorum gives COMPLETED; self-approval FORBIDDEN; amount>100k offers only REJECT, then REJECTED; forged webhook gives 401; host state is driven only by webhooks and is correct despite out-of-order delivery.
- 2026-12-02: The demo is exposed on the same ngrok URL at `/demo/` via a Vite proxy rule (free plan: a second tunnel reuses the same domain and ngrok load-balances between them, so that approach was dropped). Demo page fetches made relative. Verified over the public URL: editor at `/`, demo at `/demo/`, create shipment, webhook received, forged webhook 401, engine without token 401.
- 2026-12-02: Replaced the Vite `/demo` proxy rule with **nginx** (`deploy/nginx/nginx.conf`, compose service `nginx`, profile `proxy`, host networking; `make proxy`). Routes: `/` to the editor :5173, `/v1` `/healthz` `/readyz` to the engine :8080, `/demo/` to the demo :3000; `/demo/webhooks` blocked. ngrok now points at :8088. Verified locally and over the public URL (editor, demo, relative redirect, token 401, webhook blocked, create shipment and webhook delivered).
