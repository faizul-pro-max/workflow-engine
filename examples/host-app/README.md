# Host app demo

A minimal "host SaaS app" (Express + one HTML page) that uses the workflow engine the way a real product would:

- **It owns its data.** Users and roles are hardcoded in `server.js` and can be changed from the page. Shipments live in the app's memory. The engine never stores users.
- **It asks the engine what each user may do.** `available-transitions` checks roles, guards, self-approval and votes already cast.
- **It performs actions.** Plain transitions, or APPROVE / REJECT votes.
- **It learns about state changes only from signed webhooks.** It checks the HMAC, drops duplicates by `X-Event-ID`, and ignores out-of-order events by `instance.version`.

## Run

```bash
# 1. Engine, sending webhooks to this app (memory store; use run-pg / run-mongo to persist)
WEBHOOK_URL=http://localhost:3000/webhooks WEBHOOK_SECRET=dev-secret make run-memory

# 2. This app (in another terminal)
cd examples/host-app && npm install && npm start      # or: make demo
```

Open http://localhost:3000. Behind the nginx entry point (`make proxy`, see below) it is at http://localhost:8088/demo/. If the engine runs with `API_TOKEN`, start the app with the same `API_TOKEN=...`.

Env vars: `ENGINE_URL` (default `http://localhost:8080`), `API_TOKEN`, `WEBHOOK_SECRET` (default `dev-secret`, must match the engine), `PORT` (default `3000`).

## One entry point with nginx (and ngrok)

`deploy/nginx/nginx.conf` puts the whole local stack behind **:8088**:

| Path | Goes to |
|---|---|
| `/` | editor (Vite dev server, :5173) |
| `/v1/`, `/healthz`, `/readyz` | workflow engine (:8080) |
| `/demo/` | this app (:3000), prefix stripped |
| `/demo/webhooks` | blocked (404). The engine posts webhooks to :3000 directly, so they are never public |

```bash
make proxy                                     # nginx in Docker (host networking)
~/.local/toolchains/bin/ngrok http 8088        # optional: public URL for all of it
make proxy-down
```

## Try this

| Step | Acting as | Do | You should see |
|---|---|---|---|
| 1 | alice (agent_maker) | Create a shipment (amount 45000) | `draft / ACTIVE`; a `workflow.instance.created` webhook |
| 2 | alice | Select it | No actions: the guard needs `has_invoice` and `has_bol` |
| 3 | alice | Tick both, Save, then "Do it" on Submit | `pending_check`; a `transition.completed` webhook |
| 4 | eve (no roles) | Select it | No actions. Tick `compliance_checker` and Approve/Reject appear (role change) |
| 5 | bob | Approve | `VOTE_RECORDED`, 1 approval remaining. Approving again gives `DUPLICATE_VOTE` |
| 6 | dave (compliance_lead) | Approve | `approved / COMPLETED` (quorum 2 met) |
| 7 | alice + compliance_checker | Approve her own shipment | Hidden / `FORBIDDEN` (prevent_self_approval) |
| 8 | carol | Shipment with amount 250000 and hs_verified off | Only **Reject** is offered (the guard fails, but reject is always allowed). Rejecting moves it to `rejected / REJECTED` |

The audit trail panel reads `GET /v1/instances/{id}/audit` from the engine.

## Where to look in the code

- `server.js`
  1. `users` holds the hardcoded roles.
  2. `contextOf()` builds the `entity_context` sent on every call; it includes every key the guards read.
  3. `/webhooks` shows signature check, dedupe and version ordering.
  4. `/api/shipments/:id/actions*` are thin wrappers around the engine's two key endpoints.
- `index.html` uses one `api()` fetch helper and polls `/api/state` every 1.5s to show webhook updates.
