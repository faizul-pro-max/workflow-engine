package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/domain"
	"github.com/faizulg/workflow-engine/internal/outbox"
)

var testSecret = []byte("s3cret")

func payload(t *testing.T, id, typ, instance string) []byte {
	t.Helper()
	b, err := json.Marshal(domain.EventPayload{
		EventID: id, EventType: typ,
		Instance:   domain.EventInstance{InstanceID: instance, WorkflowID: "wf", WorkflowVersion: 1, CurrentState: "draft", Status: domain.StatusActive, Version: 1},
		Transition: &domain.EventTransition{ID: "tr", From: "a", To: "b"},
		Actor:      domain.EventActor{ID: "u1"},
	})
	require.NoError(t, err)
	return b
}

func post(t *testing.T, h http.Handler, body []byte, id, sig string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(string(body)))
	req.Header.Set("X-Event-ID", id)
	req.Header.Set("X-Signature-256", sig)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

type listing struct {
	Items []Event `json:"items"`
	Stats Stats   `json:"stats"`
}

func list(t *testing.T, h http.Handler, query string) listing {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events"+query, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var l listing
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &l))
	return l
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestReceiverVerifiesDedupesAndLists(t *testing.T) {
	h := newReceiver(testSecret, 0, quietLogger()).routes()
	b1 := payload(t, "msg_1", domain.EventInstanceCreated, "inst_1")
	b2 := payload(t, "msg_2", domain.EventTransitionCompleted, "inst_2")

	require.Equal(t, http.StatusUnauthorized, post(t, h, b1, "msg_1", outbox.Sign([]byte("wrong"), b1)))
	require.Equal(t, http.StatusUnauthorized, post(t, h, b1, "msg_1", "sha256=zz"))
	require.Equal(t, http.StatusUnauthorized, post(t, h, b1, "msg_1", ""))
	require.Equal(t, http.StatusBadRequest, post(t, h, b1, "msg_other", outbox.Sign(testSecret, b1)), "header/body id mismatch")
	require.Equal(t, http.StatusBadRequest, post(t, h, b1, "", outbox.Sign(testSecret, b1)))

	require.Equal(t, http.StatusOK, post(t, h, b1, "msg_1", outbox.Sign(testSecret, b1)))
	require.Equal(t, http.StatusOK, post(t, h, b1, "msg_1", outbox.Sign(testSecret, b1)), "duplicates are acknowledged")
	require.Equal(t, http.StatusOK, post(t, h, b2, "msg_2", outbox.Sign(testSecret, b2)))

	l := list(t, h, "")
	require.Len(t, l.Items, 2)
	require.Equal(t, "msg_1", l.Items[0].EventID)
	require.Equal(t, 2, l.Items[0].Deliveries)
	require.Equal(t, "inst_2", l.Items[1].InstanceID)
	require.Equal(t, "tr", l.Items[1].TransitionID)
	require.JSONEq(t, string(b2), string(l.Items[1].Payload))
	require.Equal(t, Stats{Accepted: 2, Duplicates: 1, InvalidSignatures: 3, BadRequests: 2}, l.Stats)

	require.Len(t, list(t, h, "?instance_id=inst_1").Items, 1)
	require.Len(t, list(t, h, "?event_type="+domain.EventTransitionCompleted).Items, 1)
	require.Empty(t, list(t, h, "?instance_id=nope").Items)
}

func TestReceiverFailFirstN(t *testing.T) {
	h := newReceiver(testSecret, 2, quietLogger()).routes()
	b := payload(t, "msg_1", domain.EventVoteRecorded, "inst_1")
	sig := outbox.Sign(testSecret, b)
	require.Equal(t, http.StatusInternalServerError, post(t, h, b, "msg_1", sig))
	require.Equal(t, http.StatusInternalServerError, post(t, h, b, "msg_1", sig))
	require.Equal(t, http.StatusOK, post(t, h, b, "msg_1", sig))
	l := list(t, h, "")
	require.Len(t, l.Items, 1)
	require.Equal(t, 3, l.Items[0].Deliveries)
	require.Equal(t, 2, l.Stats.InjectedFailures)
}
