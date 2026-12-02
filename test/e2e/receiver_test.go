//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/outbox"
)

// retryEntityPrefix marks instances whose events the receiver answers with HTTP 500 for the
// first failTimes deliveries, to exercise the relay's retry/backoff path.
const (
	retryEntityPrefix = "RETRY-"
	failTimes         = 3
)

// delivery is one signature-verified webhook request.
type delivery struct {
	EventID   string
	EventType string // X-Event-Type header
	Body      []byte
	Payload   domain.EventPayload
	Status    int // what the receiver answered
}

// testReceiver is the in-process host app: it verifies signatures on the raw body, records
// every verified attempt, dedupes by X-Event-ID and injects failures for RETRY- entities.
type testReceiver struct {
	srv    *httptest.Server
	secret []byte

	mu         sync.Mutex
	attempts   map[string][]delivery // every verified attempt per event id, in arrival order
	accepted   map[string]delivery   // first accepted (2xx) delivery per event id
	invalidSig int
	problems   []string // protocol violations (header/body mismatch, undecodable payload, ...)
}

func newTestReceiver(t *testing.T) *testReceiver {
	r := &testReceiver{secret: []byte(webhookSecret), attempts: map[string][]delivery{}, accepted: map[string]delivery{}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.handle))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *testReceiver) URL() string { return r.srv.URL + "/webhook" }

func (r *testReceiver) handle(w http.ResponseWriter, req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if req.Method != http.MethodPost {
		r.problems = append(r.problems, "unexpected method "+req.Method)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !outbox.Verify(r.secret, body, req.Header.Get("X-Signature-256")) {
		r.invalidSig++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	d := delivery{EventID: req.Header.Get("X-Event-ID"), EventType: req.Header.Get("X-Event-Type"), Body: body}
	if ct := req.Header.Get("Content-Type"); ct != "application/json" {
		r.problems = append(r.problems, fmt.Sprintf("%s: Content-Type %q", d.EventID, ct))
	}
	if ua := req.Header.Get("User-Agent"); ua != outbox.UserAgent {
		r.problems = append(r.problems, fmt.Sprintf("%s: User-Agent %q", d.EventID, ua))
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d.Payload); err != nil {
		r.problems = append(r.problems, fmt.Sprintf("%s: payload does not decode into domain.EventPayload: %v", d.EventID, err))
	}
	if d.EventID == "" || d.Payload.EventID != d.EventID {
		r.problems = append(r.problems, fmt.Sprintf("X-Event-ID %q != payload event_id %q", d.EventID, d.Payload.EventID))
	}
	if d.Payload.EventType != d.EventType {
		r.problems = append(r.problems, fmt.Sprintf("%s: X-Event-Type %q != payload event_type %q", d.EventID, d.EventType, d.Payload.EventType))
	}
	if prev := r.attempts[d.EventID]; len(prev) > 0 && !bytes.Equal(prev[0].Body, body) {
		r.problems = append(r.problems, fmt.Sprintf("%s: redelivery body differs from the first delivery", d.EventID))
	}

	d.Status = http.StatusOK
	_, seen := r.accepted[d.EventID]
	if !seen && strings.HasPrefix(d.Payload.Instance.EntityID, retryEntityPrefix) && len(r.attempts[d.EventID]) < failTimes {
		d.Status = http.StatusInternalServerError
	}
	r.attempts[d.EventID] = append(r.attempts[d.EventID], d)
	if d.Status == http.StatusOK && !seen {
		r.accepted[d.EventID] = d
	}
	w.WriteHeader(d.Status)
}

type receiverSnapshot struct {
	accepted   map[string]delivery
	attempts   map[string][]delivery
	invalidSig int
	problems   []string
}

func (r *testReceiver) snapshot() receiverSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := receiverSnapshot{accepted: map[string]delivery{}, attempts: map[string][]delivery{}, invalidSig: r.invalidSig,
		problems: append([]string(nil), r.problems...)}
	for k, v := range r.accepted {
		s.accepted[k] = v
	}
	for k, v := range r.attempts {
		s.attempts[k] = append([]delivery(nil), v...)
	}
	return s
}

// byInstance groups the accepted (deduped) deliveries by instance id.
func (s receiverSnapshot) byInstance() map[string][]delivery {
	out := map[string][]delivery{}
	for _, d := range s.accepted {
		out[d.Payload.Instance.InstanceID] = append(out[d.Payload.Instance.InstanceID], d)
	}
	return out
}
