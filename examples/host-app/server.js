// Minimal "host SaaS app" for the workflow engine.
// It owns its own data (users, shipments), calls the engine over REST,
// and learns about state changes from signed webhooks.
const express = require('express');
const crypto = require('crypto');
const path = require('path');

const ENGINE = process.env.ENGINE_URL || 'http://localhost:8080';
const TOKEN = process.env.API_TOKEN || '';
const SECRET = process.env.WEBHOOK_SECRET || 'dev-secret';
const PORT = process.env.PORT || 3000;

// The workflow this app uses (same as examples/customs_clearance.json, own id).
const WORKFLOW = { ...require('../customs_clearance.json'), workflow_id: 'wf_host_demo' };

// 1. Hardcoded users and their roles. Roles can be changed from the page.
const users = {
  alice: ['agent_maker'],
  bob: ['compliance_checker'],
  carol: ['compliance_checker'],
  dave: ['compliance_lead'],
  eve: [],
};

// 2. The app's own business data. The engine never sees this, only entity_context.
const shipments = {}; // id -> { id, title, createdBy, docs, amount, instanceId, state, status, version }
const events = []; // webhooks received, newest first
const seen = new Set(); // X-Event-ID values already processed
let seq = 0;

// Call the engine. Throws { status, code, message } on errors.
async function engine(method, url, body) {
  const res = await fetch(ENGINE + url, {
    method,
    headers: { 'Content-Type': 'application/json', ...(TOKEN && { Authorization: 'Bearer ' + TOKEN }) },
    body: body && JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) throw Object.assign(new Error(data.error.message), { status: res.status, code: data.error.code });
  return data;
}

// Send every key the guards read (missing keys make CEL guards error).
const contextOf = (s) => ({ doc: { ...s.docs }, invoice: { amount: s.amount } });
const actor = (id) => ({ id, roles: users[id] || [] });
function find(id) {
  if (!shipments[id]) throw Object.assign(new Error('no such shipment'), { status: 404, code: 'NOT_FOUND' });
  return shipments[id];
}
// Wrap async routes: errors become { code, message } JSON.
const h = (fn) => (req, res) =>
  fn(req, res).catch((e) => res.status(e.status || 500).json({ code: e.code || 'ERROR', message: e.message }));

const app = express();

// 3. Webhook receiver. Needs the raw body for the HMAC check, so it comes before express.json().
app.post('/webhooks', express.raw({ type: 'application/json' }), (req, res) => {
  const expected = 'sha256=' + crypto.createHmac('sha256', SECRET).update(req.body).digest('hex');
  const got = req.get('X-Signature-256') || '';
  if (got.length !== expected.length || !crypto.timingSafeEqual(Buffer.from(got), Buffer.from(expected))) {
    return res.sendStatus(401);
  }
  const id = req.get('X-Event-ID');
  if (seen.has(id)) return res.sendStatus(200); // delivery is at-least-once: skip duplicates
  seen.add(id);

  const evt = JSON.parse(req.body);
  const s = Object.values(shipments).find((x) => x.instanceId === evt.instance.instance_id);
  // Webhooks can arrive out of order: only apply a newer instance version.
  if (s && evt.instance.version > s.version) {
    Object.assign(s, { state: evt.instance.current_state, status: evt.instance.status, version: evt.instance.version });
  }
  events.unshift({ type: evt.event_type, shipment: s ? s.id : '-', actor: evt.actor.id, state: evt.instance.current_state, status: evt.instance.status, at: evt.occurred_at });
  console.log('webhook', evt.event_type, s ? s.id : '-');
  res.sendStatus(200);
});

app.use(express.json());
app.use(express.static(__dirname)); // serves index.html

// Everything the page shows, in one call.
app.get('/api/state', (req, res) => res.json({ users, shipments: Object.values(shipments), events: events.slice(0, 50) }));

// Role change: replace a user's roles.
app.put('/api/users/:id/roles', (req, res) => {
  users[req.params.id] = req.body.roles;
  res.json(users);
});

// Create a shipment and start a workflow instance for it.
app.post('/api/shipments', h(async (req, res) => {
  const s = {
    id: 'SHP-' + ++seq,
    title: req.body.title || 'Shipment',
    createdBy: req.body.as,
    docs: { has_invoice: false, has_bol: false, hs_verified: false },
    amount: Number(req.body.amount) || 0,
  };
  const inst = await engine('POST', '/v1/instances', {
    workflow_id: WORKFLOW.workflow_id,
    entity_type: 'shipment',
    entity_id: s.id,
    created_by: s.createdBy,
    entity_context: contextOf(s),
  });
  Object.assign(s, { instanceId: inst.instance_id, state: inst.current_state, status: inst.status, version: inst.version });
  shipments[s.id] = s;
  res.json(s);
}));

// Update the shipment's documents / amount (these feed the guards).
app.put('/api/shipments/:id/docs', h(async (req, res) => {
  const s = find(req.params.id);
  Object.assign(s.docs, req.body.docs);
  if (req.body.amount != null) s.amount = Number(req.body.amount);
  res.json(s);
}));

// What can this user do right now? The engine decides (roles, guards, self-approval, votes).
app.get('/api/shipments/:id/actions', h(async (req, res) => {
  const s = find(req.params.id);
  const r = await engine('POST', `/v1/instances/${s.instanceId}/available-transitions`, { actor: actor(req.query.as), entity_context: contextOf(s) });
  res.json(r.items);
}));

// Perform an action (transition or approval vote).
// The shipment's state is NOT updated here: it changes when the webhook arrives.
app.post('/api/shipments/:id/actions/:tr', h(async (req, res) => {
  const s = find(req.params.id);
  const r = await engine('POST', `/v1/instances/${s.instanceId}/transitions/${req.params.tr}`, {
    actor: actor(req.body.as),
    decision: req.body.decision,
    comment: req.body.comment,
    entity_context: contextOf(s),
  });
  res.json({ outcome: r.outcome, state: r.instance.current_state, status: r.instance.status, approval: r.approval });
}));

app.get('/api/shipments/:id/audit', h(async (req, res) => {
  const r = await engine('GET', `/v1/instances/${find(req.params.id).instanceId}/audit`);
  res.json(r.items);
}));

// Publish the workflow once (409 = already published), then start.
engine('POST', '/v1/workflows', WORKFLOW)
  .catch((e) => { if (e.status !== 409) throw e; })
  .then(() => app.listen(PORT, () => console.log(`host app on http://localhost:${PORT}, engine ${ENGINE}`)));
