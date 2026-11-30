package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jaimegago/joe/internal/adapters"
	"github.com/jaimegago/joe/internal/audit"
	"github.com/jaimegago/joe/internal/config"
	"github.com/jaimegago/joe/internal/core"
	"github.com/jaimegago/joe/internal/graph"
	"github.com/jaimegago/joe/internal/llm"
	"github.com/jaimegago/joe/internal/rbac"
	"github.com/jaimegago/joe/internal/store"
)

// The tests in this file pin the zone-scope fail-closed invariant
// (D-0175): once a task request names at least one zone, resolving the scope
// can only narrow it, never yield "unrestricted". They drive the task routes,
// not the executor, because the executor-level deny-all
// (TestExecutor_ZoneScope_EmptyAllowedSources_DeniesAll) already held and
// proved nothing about the API path, which never produced the empty list.

// zoneScopeLLM issues one scripted tool call naming componentID, then answers.
// It counts calls and keeps every request so a test can assert that a refused
// task never reached the model, and read the system prompt a run assembled.
type zoneScopeLLM struct {
	componentID string

	mu    sync.Mutex
	calls int
	reqs  []llm.ChatRequest
}

func (z *zoneScopeLLM) Chat(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.calls++
	z.reqs = append(z.reqs, req)
	if z.calls == 1 && z.componentID != "" {
		return &llm.ChatResponse{
			ToolCalls: []llm.ToolCall{{ID: "tc-read", Name: "k8s_get", Args: map[string]any{
				"component_id": z.componentID,
				"resource":     "pods",
				"namespace":    "default",
			}}},
			Usage: llm.TokenUsage{InputTokens: 10, OutputTokens: 5},
		}, nil
	}
	return &llm.ChatResponse{Content: "done", Usage: llm.TokenUsage{InputTokens: 10, OutputTokens: 5}}, nil
}

func (z *zoneScopeLLM) callCount() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.calls
}

func (z *zoneScopeLLM) firstSystem() string {
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(z.reqs) == 0 {
		return ""
	}
	return z.reqs[0].System.String()
}

// failingZoneStore is the real RBAC repository with one listing made to fail,
// standing in for a zone or assignment store that errors mid-resolution.
type failingZoneStore struct {
	rbac.Repository
	failZones       bool
	failAssignments bool
}

var errZoneStoreDown = errors.New("zone store unavailable")

func (f *failingZoneStore) ListZones(ctx context.Context) ([]rbac.Zone, error) {
	if f.failZones {
		return nil, errZoneStoreDown
	}
	return f.Repository.ListZones(ctx)
}

func (f *failingZoneStore) ListAssignments(ctx context.Context) ([]rbac.ComponentZoneAssignment, error) {
	if f.failAssignments {
		return nil, errZoneStoreDown
	}
	return f.Repository.ListAssignments(ctx)
}

// zoneScopeFixture is a task server over SQLite with three zones:
//   - zone-a holds k8s-frontend
//   - zone-b holds k8s-payments
//   - zone-empty exists and holds no component
//
// The audit repository is wired, so every accessor decision writes a row; a
// component with no row was never reached through the accessor, and so never
// had its adapter resolved.
type zoneScopeFixture struct {
	srv *Server
	mux *http.ServeMux
	db  *sql.DB
}

type zoneScopeOpts struct {
	noRBAC          bool
	failZones       bool
	failAssignments bool
}

func setupZoneScopeServer(t *testing.T, llmAdapter llm.LLMAdapter, opts zoneScopeOpts) zoneScopeFixture {
	t.Helper()

	sqlStore, err := store.New(store.DatabaseConfig{Driver: store.DriverSQLite, DSN: ":memory:"}, nil)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	if err := sqlStore.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := sqlStore.DB().Exec(`
		INSERT INTO components (id, type, name, config) VALUES ('k8s-frontend', 'kubernetes', 'Frontend K8s', '{}');
		INSERT INTO components (id, type, name, config) VALUES ('k8s-payments', 'kubernetes', 'Payments K8s', '{}');
	`); err != nil {
		t.Fatalf("seed components: %v", err)
	}

	services := &core.Services{
		Config:   &config.Config{Server: config.ServerConfig{Address: "localhost:7777"}},
		Graph:    graph.NewSQLiteStore(sqlStore.DB(), nil),
		Store:    sqlStore,
		Adapters: adapters.NewRegistry(),
		LLM:      llmAdapter,
		Audit:    audit.NewRepository(sqlStore.DB(), sqlStore.Driver()),
	}

	if !opts.noRBAC {
		repo := rbac.NewRepository(sqlStore.DB(), "sqlite")
		ctx := context.Background()
		for _, z := range []rbac.Zone{
			{ID: "zone-a", Name: "Frontend Zone"},
			{ID: "zone-b", Name: "Payments Zone"},
			{ID: "zone-empty", Name: "Empty Zone"},
		} {
			z.AllowedActions = []rbac.Action{rbac.ActionRead, rbac.ActionQuery}
			if _, err := repo.CreateZone(ctx, z, "test"); err != nil {
				t.Fatalf("create %s: %v", z.ID, err)
			}
		}
		for comp, zone := range map[string]string{"k8s-frontend": "zone-a", "k8s-payments": "zone-b"} {
			if err := repo.UpsertAssignment(ctx, rbac.ComponentZoneAssignment{
				ComponentID: comp, ZoneID: zone, AssignedBy: "test",
			}, "test"); err != nil {
				t.Fatalf("assign %s: %v", comp, err)
			}
		}
		services.RBAC = &failingZoneStore{Repository: repo, failZones: opts.failZones, failAssignments: opts.failAssignments}
	}

	srv := New(services, TestingPolicyEngine(services))
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return zoneScopeFixture{srv: srv, mux: mux, db: sqlStore.DB()}
}

// accessorRows counts the accessor's audit rows for a component: zero means no
// tool call for it got past the executor to the accessor, let alone an adapter.
func (f zoneScopeFixture) accessorRows(t *testing.T, componentID string) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE component_id = ?`, componentID).Scan(&n); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return n
}

func zoneTaskBody(zones []string) map[string]any {
	body := map[string]any{"message": "check the frontend pods"}
	if zones != nil {
		body["config"] = map[string]any{"allowed_zones": zones}
	}
	return body
}

func decodeTaskResponse(t *testing.T, body []byte) taskResponse {
	t.Helper()
	var resp taskResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode task response: %v\n%s", err, body)
	}
	return resp
}

// firstToolResult returns the first tool result of the first step.
func firstToolResult(t *testing.T, resp taskResponse) taskToolResult {
	t.Helper()
	if len(resp.Steps) == 0 || len(resp.Steps[0].ToolResults) == 0 {
		t.Fatalf("expected a tool result in the first step, got steps=%+v", resp.Steps)
	}
	return resp.Steps[0].ToolResults[0]
}

// Break-test 1. A task scoped to an existing zone that holds no component runs,
// and a component-scoped READ is denied by the executor's scope check with
// scope_denial. The denial is the executor's step 4, which returns before
// safety.CheckAccess and before the tool runs, so the accessor writes no row
// for the component and no adapter is resolved for it.
func TestTaskEndpoint_EmptyZoneScope_DeniesComponentRead(t *testing.T) {
	stub := &zoneScopeLLM{componentID: "k8s-frontend"}
	f := setupZoneScopeServer(t, stub, zoneScopeOpts{})

	w := doRequest(f.mux, "POST", "/api/v1/tasks", zoneTaskBody([]string{"zone-empty"}))
	if w.Code != http.StatusOK {
		t.Fatalf("a known zone with no components must run (ruling 2): got %d: %s", w.Code, w.Body.String())
	}
	tr := firstToolResult(t, decodeTaskResponse(t, w.Body.Bytes()))
	if tr.ErrorCode != errorCodeScopeDenial {
		t.Fatalf("component-scoped read under an empty zone scope: error_code = %q, want %q (error %q)",
			tr.ErrorCode, errorCodeScopeDenial, tr.Error)
	}
	if !strings.Contains(tr.Error, "ZONE BOUNDARY VIOLATION") {
		t.Errorf("denial should be the executor's zone violation, got %q", tr.Error)
	}
	if n := f.accessorRows(t, "k8s-frontend"); n != 0 {
		t.Errorf("the denied read reached the accessor (%d audit rows for k8s-frontend); it must stop at the executor", n)
	}
}

// Break-test 2. allowed_zones is present and the zone or assignment store
// errors during resolution. The task is refused with a server error and runs
// no step: the model is never called and no tool call reaches the accessor.
// Both routes, both listings.
func TestTaskEndpoint_ZoneScopeStoreError_RefusesTask(t *testing.T) {
	for _, route := range []string{"/api/v1/tasks", "/api/v1/tasks/stream"} {
		for _, tc := range []struct {
			name string
			opts zoneScopeOpts
		}{
			{"assignments", zoneScopeOpts{failAssignments: true}},
			{"zones", zoneScopeOpts{failZones: true}},
		} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				stub := &zoneScopeLLM{componentID: "k8s-frontend"}
				f := setupZoneScopeServer(t, stub, tc.opts)

				w := doRequest(f.mux, "POST", route, zoneTaskBody([]string{"zone-a"}))
				if w.Code != http.StatusInternalServerError {
					t.Fatalf("store error during zone resolution: got %d, want 500: %s", w.Code, clip(w.Body.String()))
				}
				if n := stub.callCount(); n != 0 {
					t.Errorf("a refused task called the model %d time(s); it must run no step", n)
				}
				if n := f.accessorRows(t, "k8s-frontend"); n != 0 {
					t.Errorf("a refused task reached the accessor (%d rows)", n)
				}
			})
		}
	}
}

// Break-test 3. An allowed_zones entry naming a zone that does not exist
// refuses the whole request with a 4xx naming the offending ID, alone or
// beside a valid zone, so a typo never takes effect. Both routes.
func TestTaskEndpoint_UnknownZone_Refused(t *testing.T) {
	for _, route := range []string{"/api/v1/tasks", "/api/v1/tasks/stream"} {
		for _, tc := range []struct {
			name  string
			zones []string
		}{
			{"alone", []string{"zone-nope"}},
			{"beside-valid", []string{"zone-a", "zone-nope"}},
		} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				stub := &zoneScopeLLM{componentID: "k8s-frontend"}
				f := setupZoneScopeServer(t, stub, zoneScopeOpts{})

				w := doRequest(f.mux, "POST", route, zoneTaskBody(tc.zones))
				if w.Code != http.StatusBadRequest {
					t.Fatalf("unknown zone: got %d, want 400: %s", w.Code, clip(w.Body.String()))
				}
				assertUnknownZonesNamed(t, w.Body.Bytes(), []string{"zone-nope"})
				if n := stub.callCount(); n != 0 {
					t.Errorf("a refused task called the model %d time(s)", n)
				}
			})
		}
	}
}

// With no zone store at all (RBAC not configured), no named zone can exist, so
// ruling 2's unknown-zone refusal applies: 400, every requested ID named. It
// was a silent "ignoring" warning and an unscoped run.
func TestTaskEndpoint_ZonesWithoutZoneStore_Refused(t *testing.T) {
	for _, route := range []string{"/api/v1/tasks", "/api/v1/tasks/stream"} {
		t.Run(route, func(t *testing.T) {
			stub := &zoneScopeLLM{componentID: "k8s-frontend"}
			f := setupZoneScopeServer(t, stub, zoneScopeOpts{noRBAC: true})

			w := doRequest(f.mux, "POST", route, zoneTaskBody([]string{"zone-a", "zone-b"}))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("allowed_zones with no zone store: got %d, want 400: %s", w.Code, clip(w.Body.String()))
			}
			assertUnknownZonesNamed(t, w.Body.Bytes(), []string{"zone-a", "zone-b"})
			if n := stub.callCount(); n != 0 {
				t.Errorf("a refused task called the model %d time(s)", n)
			}
		})
	}
}

// clip keeps a failure message to the head of a response body.
func clip(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

func assertUnknownZonesNamed(t *testing.T, body []byte, want []string) {
	t.Helper()
	var e struct {
		Error   string         `json:"error"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("decode error body: %v\n%s", err, body)
	}
	if e.Error != errorCodeInvalidRequest {
		t.Errorf("error code = %q, want %q", e.Error, errorCodeInvalidRequest)
	}
	for _, id := range want {
		if !strings.Contains(e.Message, id) {
			t.Errorf("message must name unknown zone %q: %q", id, e.Message)
		}
	}
	raw, _ := e.Details["unknown_zones"].([]any)
	var got []string
	for _, v := range raw {
		s, _ := v.(string)
		got = append(got, s)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("details.unknown_zones = %v, want %v", got, want)
	}
}

// Regression pin 6 (expected to pass before and after the fix). allowed_zones
// absent and allowed_zones [] both mean "no zone scope": the read is not
// scope-denied and reaches the accessor.
func TestTaskEndpoint_NoZoneScope_Unrestricted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		zones []string
	}{
		{"absent", nil},
		{"empty-list", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &zoneScopeLLM{componentID: "k8s-payments"}
			f := setupZoneScopeServer(t, stub, zoneScopeOpts{})

			w := doRequest(f.mux, "POST", "/api/v1/tasks", zoneTaskBody(tc.zones))
			if w.Code != http.StatusOK {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
			tr := firstToolResult(t, decodeTaskResponse(t, w.Body.Bytes()))
			if tr.ErrorCode == errorCodeScopeDenial {
				t.Fatalf("no zone scope requested, yet the read was scope-denied: %q", tr.Error)
			}
			if n := f.accessorRows(t, "k8s-payments"); n == 0 {
				t.Errorf("an unscoped read should reach the accessor")
			}
			if strings.Contains(stub.firstSystem(), "SECURITY SCOPE") {
				t.Errorf("no zone scope requested, yet the prompt carries a zone-scope section")
			}
		})
	}
}

// Regression pin 6, the non-empty matching path. A scope that resolves to a
// component allows that component and still denies one outside it.
func TestTaskEndpoint_MatchingZoneScope_Unchanged(t *testing.T) {
	t.Run("inside", func(t *testing.T) {
		stub := &zoneScopeLLM{componentID: "k8s-frontend"}
		f := setupZoneScopeServer(t, stub, zoneScopeOpts{})
		w := doRequest(f.mux, "POST", "/api/v1/tasks", zoneTaskBody([]string{"zone-a"}))
		if w.Code != http.StatusOK {
			t.Fatalf("got %d: %s", w.Code, w.Body.String())
		}
		tr := firstToolResult(t, decodeTaskResponse(t, w.Body.Bytes()))
		if tr.ErrorCode == errorCodeScopeDenial {
			t.Fatalf("component inside the scope was denied: %q", tr.Error)
		}
		if !strings.Contains(stub.firstSystem(), "Authorized component IDs: k8s-frontend") {
			t.Errorf("non-empty branch of the zone-scope section changed:\n%s", stub.firstSystem())
		}
	})
	t.Run("outside", func(t *testing.T) {
		stub := &zoneScopeLLM{componentID: "k8s-payments"}
		f := setupZoneScopeServer(t, stub, zoneScopeOpts{})
		w := doRequest(f.mux, "POST", "/api/v1/tasks", zoneTaskBody([]string{"zone-a"}))
		if w.Code != http.StatusOK {
			t.Fatalf("got %d: %s", w.Code, w.Body.String())
		}
		tr := firstToolResult(t, decodeTaskResponse(t, w.Body.Bytes()))
		if tr.ErrorCode != errorCodeScopeDenial {
			t.Fatalf("component outside the scope: error_code = %q, want %q", tr.ErrorCode, errorCodeScopeDenial)
		}
		if n := f.accessorRows(t, "k8s-payments"); n != 0 {
			t.Errorf("an out-of-scope read reached the accessor (%d rows)", n)
		}
	})
}
