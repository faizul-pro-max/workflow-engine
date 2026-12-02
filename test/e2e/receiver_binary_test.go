//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/faizulg/workflow-engine/internal/engine"
	"github.com/faizulg/workflow-engine/internal/outbox"
)

// receiverEvents mirrors GET /events of cmd/webhook-receiver.
type receiverEvents struct {
	Items []struct {
		EventID         string `json:"event_id"`
		EventType       string `json:"event_type"`
		InstanceID      string `json:"instance_id"`
		InstanceVersion int64  `json:"instance_version"`
		CurrentState    string `json:"current_state"`
		Deliveries      int    `json:"deliveries"`
	} `json:"items"`
	Stats struct {
		Accepted          int `json:"accepted"`
		Duplicates        int `json:"duplicates"`
		InvalidSignatures int `json:"invalid_signatures"`
		InjectedFailures  int `json:"injected_failures"`
	} `json:"stats"`
}

// TestWebhookReceiverBinary runs the real host simulator (FAIL_FIRST_N=1) behind a memory-driver
// server: every event is refused once, retried by the relay, verified and listed on /events.
func TestWebhookReceiverBinary(t *testing.T) {
	rcv := startProcess(t, "webhook-receiver", receiverBin, "ADDR", "/healthz",
		map[string]string{"WEBHOOK_SECRET": webhookSecret, "FAIL_FIRST_N": "1"})
	srv := startProcess(t, "server-memory-demo", serverBin, "HTTP_ADDR", "/readyz",
		serverEnv(map[string]string{"DB_DRIVER": "memory"}, rcv.base+"/webhook"))
	c := newClient(srv.base, apiToken)

	c.createWorkflow(t, customsDef(t, "wf_demo"))
	inst := c.createInstance(t, engine.CreateInstanceRequest{WorkflowID: "wf_demo", CreatedBy: maker.ID, EntityContext: shipmentCtx(true, true, false, 10)})
	c.execOK(t, inst.InstanceID, trSubmit, engine.ExecuteTransitionRequest{Actor: maker}, engine.OutcomeTransitioned)

	hc := &http.Client{Timeout: 5 * time.Second}
	list := func() receiverEvents {
		resp, err := hc.Get(rcv.base + "/events?instance_id=" + url.QueryEscape(inst.InstanceID))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var ev receiverEvents
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&ev))
		return ev
	}
	eventually(t, 20*time.Second, func() (bool, string) {
		ev := list()
		return len(ev.Items) == 2, fmt.Sprintf("%d events listed, stats %+v", len(ev.Items), ev.Stats)
	})
	ev := list()
	types := map[string]int64{}
	for _, it := range ev.Items {
		types[it.EventType] = it.InstanceVersion
		require.GreaterOrEqual(t, it.Deliveries, 2, "FAIL_FIRST_N=1 forces a retry of %s", it.EventID)
	}
	require.Equal(t, map[string]int64{"workflow.instance.created": 1, "workflow.transition.completed": 2}, types)
	require.Zero(t, ev.Stats.InvalidSignatures)
	require.GreaterOrEqual(t, ev.Stats.InjectedFailures, 2)

	// A forged delivery is refused with 401 and counted.
	body := []byte(`{"event_id":"msg_forged","event_type":"workflow.instance.created"}`)
	req, err := http.NewRequest(http.MethodPost, rcv.base+"/webhook", bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("X-Event-ID", "msg_forged")
	req.Header.Set("X-Signature-256", outbox.Sign([]byte("not-the-secret"), body))
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Equal(t, 1, list().Stats.InvalidSignatures)
}
