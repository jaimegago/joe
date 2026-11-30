//go:build e2e
// +build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	zoneScopeComponent = "e2e-zone-k8s"
	zoneScopeEmpty     = "e2e-empty"
	zoneScopeUnknown   = "e2e-no-such-zone"
)

// zoneScopeScript makes one component-scoped READ, k8s_get naming
// zoneScopeComponent, then answers with the tool result it got back.
func zoneScopeScript(call int, req ChatRequest) (Reply, error) {
	usage := Usage{PromptTokens: 10, CompletionTokens: 5}
	switch {
	case req.IsSessionTitle():
		return Reply{Content: "Zone Scope", Usage: usage}, nil
	case req.IsToolIntentProbe():
		return Reply{Content: "No tool call was intended; the answer stands.", Usage: usage}, nil
	case req.HasTools() && !req.HasToolResult():
		return Reply{
			ToolCalls: []ToolCall{{Name: "k8s_get", Args: map[string]any{
				"component_id": zoneScopeComponent, "resource": "pods", "namespace": "default",
			}}},
			Usage: usage,
		}, nil
	default:
		return Reply{Content: "The read was refused by the zone scope.", Usage: usage}, nil
	}
}

// zoneScopeTask is the slice of a task response this scenario reads: the
// typed refusal code on each tool result.
type zoneScopeTask struct {
	Status string `json:"status"`
	Steps  []struct {
		ToolResults []struct {
			Name      string `json:"name"`
			Error     string `json:"error"`
			ErrorCode string `json:"error_code"`
		} `json:"tool_results"`
	} `json:"steps"`
}

// postTask sends one POST /api/v1/tasks as the e2e account, with a turn's
// timeout rather than the harness's status-probe one.
func postTask(t *testing.T, h *JoeTestHarness, body any) (int, []byte) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, h.apiURL+"/api/v1/tasks", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e2eServiceAccountKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/tasks: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

// TestE2E_ZoneScopeFailsClosed drives the zone-scope fail-closed invariant
// (joe D-0175) over the public API behind the scripted responder.
//
// A zone created over the admin API with no component assigned is a known,
// empty zone: a task scoped to it runs, its prompt states the empty scope,
// and a component-scoped read is refused with scope_denial. A zone ID that
// does not exist refuses the task with a 400 naming it, alone or beside the
// valid zone, before the model is called.
func TestE2E_ZoneScopeFailsClosed(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	h := NewTestHarness(t)
	defer h.Stop()
	if err := h.BootstrapAdmin("svc:e2e"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	if err := h.Start(); err != nil {
		t.Fatalf("failed to start harness: %v", err)
	}
	h.Responder.SetScript(zoneScopeScript)

	admin := func(method, path string, body any, want int) {
		t.Helper()
		status, raw, err := h.Do(method, path, e2eServiceAccountKey, body)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		if status != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, raw)
		}
	}
	// A registered component the task will name, and a zone holding nothing.
	admin(http.MethodPost, "/api/v1/components",
		map[string]any{"id": zoneScopeComponent, "type": "kubernetes", "name": zoneScopeComponent}, http.StatusCreated)
	admin(http.MethodPost, "/api/v1/admin/zones",
		map[string]any{"id": zoneScopeEmpty, "name": "E2E Empty", "allowed_actions": []string{"read"}}, http.StatusCreated)

	// --- A known zone with no components: the task runs under deny-all.
	before := len(h.Responder.Calls())
	status, raw := postTask(t, h, map[string]any{
		"message": "Check the pods on " + zoneScopeComponent + ".",
		"config":  map[string]any{"allowed_zones": []string{zoneScopeEmpty}},
	})
	if status != http.StatusOK {
		t.Fatalf("task scoped to a known empty zone: status %d, want 200: %s", status, raw)
	}
	var task zoneScopeTask
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatalf("decode task: %v: %s", err, raw)
	}
	if task.Status != "completed" {
		t.Fatalf("task status %q, want completed: %s", task.Status, raw)
	}
	var denied bool
	for _, s := range task.Steps {
		for _, tr := range s.ToolResults {
			if tr.Name != "k8s_get" {
				continue
			}
			if tr.ErrorCode != "scope_denial" {
				t.Fatalf("k8s_get under an empty zone scope: error_code %q, want scope_denial (error %q)", tr.ErrorCode, tr.Error)
			}
			denied = true
		}
	}
	if !denied {
		t.Fatalf("the scripted k8s_get produced no tool result: %s", raw)
	}
	var sawSection bool
	for _, c := range h.Responder.Calls()[before:] {
		if strings.Contains(c.Request.SystemText(), "currently hold no components") {
			sawSection = true
		}
	}
	if !sawSection {
		t.Errorf("no call carried the empty-scope section in its system prompt")
	}

	// --- An unknown zone, alone and beside the valid one: refused, model not called.
	for _, zones := range [][]string{{zoneScopeUnknown}, {zoneScopeEmpty, zoneScopeUnknown}} {
		t.Run(fmt.Sprintf("unknown/%d", len(zones)), func(t *testing.T) {
			before := len(h.Responder.Calls())
			status, raw := postTask(t, h, map[string]any{
				"message": "Check the pods.",
				"config":  map[string]any{"allowed_zones": zones},
			})
			if status != http.StatusBadRequest {
				t.Fatalf("allowed_zones %v: status %d, want 400: %s", zones, status, raw)
			}
			if !strings.Contains(string(raw), zoneScopeUnknown) {
				t.Errorf("the refusal does not name %q: %s", zoneScopeUnknown, raw)
			}
			// The session-title call joe makes for the earlier, accepted task
			// is asynchronous and can land inside this window; it is not this
			// task's call, so it is left out of the count.
			if n := len(taskCalls(h.Responder.Calls(), before)); n != 0 {
				t.Errorf("a refused task made %d model call(s)", n)
			}
		})
	}
}
