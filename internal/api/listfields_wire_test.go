package api_test

// Empty-store pins for the list-field contract (docs/public/api-reference/
// _index.md § Conventions): an array-typed field reaches the wire as [] when
// the list is empty, never null. The structural guard is internal/jsonwire —
// every body goes through its encoder, and guard_test.go fails the gate on a
// write that does not. These tests name the routes that emitted null before
// the encoder did that, so a regression in any one of them is reported by
// route rather than by the guard alone.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/jaimegago/joe/internal/adapters"
	grafanaadapter "github.com/jaimegago/joe/internal/adapters/alerting/grafana"
	mysqladapter "github.com/jaimegago/joe/internal/adapters/datastore/mysql"
	postgresadapter "github.com/jaimegago/joe/internal/adapters/datastore/postgres"
	envoyidapter "github.com/jaimegago/joe/internal/adapters/networking/envoy"
	nginxadapter "github.com/jaimegago/joe/internal/adapters/networking/nginx"
	"github.com/jaimegago/joe/internal/api"
	"github.com/jaimegago/joe/internal/config"
	"github.com/jaimegago/joe/internal/core"
	"github.com/jaimegago/joe/internal/graph"
	"github.com/jaimegago/joe/internal/rbac"
	"github.com/jaimegago/joe/internal/store"
)

// emptyStore is a fresh, migrated SQLite store — what a new install boots on.
type emptyStore struct {
	store *store.Store
	rbac  *rbac.SQLRepository
	graph graph.GraphStore
	mux   *http.ServeMux
}

func newEmptyStoreServer(t *testing.T, registry *adapters.Registry) emptyStore {
	t.Helper()
	s, err := store.New(store.DatabaseConfig{Driver: store.DriverSQLite, DSN: ":memory:"}, nil)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if registry == nil {
		registry = adapters.NewRegistry()
	}
	repo := rbac.NewRepository(s.DB(), store.DriverSQLite)
	g := graph.NewSQLiteStore(s.DB(), nil)
	svc := &core.Services{
		Config:     &config.Config{},
		Store:      s,
		Graph:      g,
		Adapters:   registry,
		RBAC:       repo,
		Principals: repo,
	}
	srv := api.New(svc, api.TestingPolicyEngine(svc))
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return emptyStore{store: s, rbac: repo, graph: g, mux: mux}
}

func getBody(t *testing.T, mux http.Handler, path string) []byte {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body: %s", path, w.Code, w.Body.String())
	}
	return w.Body.Bytes()
}

// assertEmptyArray asserts that the value at a dotted path in body is exactly
// []. A path segment that is a number indexes an array.
func assertEmptyArray(t *testing.T, route string, body []byte, path string) {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("%s: decode: %v; body: %s", route, err, body)
	}
	for _, seg := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				t.Fatalf("%s: field %q absent at %q; body: %s", route, seg, path, body)
			}
			v = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i >= len(node) {
				t.Fatalf("%s: no element %q at %q; body: %s", route, seg, path, body)
			}
			v = node[i]
		default:
			t.Fatalf("%s: cannot descend into %q at %q; body: %s", route, seg, path, body)
		}
	}
	arr, ok := v.([]any)
	if !ok || len(arr) != 0 {
		t.Errorf("%s: %s = %v, want [] (an empty list is never null); body: %s", route, path, v, body)
	}
}

func TestListFieldsEmptyStore_Admin(t *testing.T) {
	es := newEmptyStoreServer(t, nil)

	for route, field := range map[string]string{
		"/api/v1/admin/policies":        "policies",
		"/api/v1/admin/component-zones": "assignments",
		"/api/v1/admin/unassigned":      "component_ids",
		"/api/v1/admin/principals":      "principals",
	} {
		assertEmptyArray(t, route, getBody(t, es.mux, route), field)
	}

	// /admin/zones and /admin/admins are non-empty on a fresh install only
	// because of seed data and the bootstrap admin; the lists are nil-capable
	// all the same.
	if _, err := es.store.DB().Exec(`DELETE FROM security_zones`); err != nil {
		t.Fatalf("clear zones: %v", err)
	}
	if _, err := es.store.DB().Exec(`DELETE FROM admin_principals`); err != nil {
		t.Fatalf("clear admins: %v", err)
	}
	assertEmptyArray(t, "/api/v1/admin/zones", getBody(t, es.mux, "/api/v1/admin/zones"), "zones")
	assertEmptyArray(t, "/api/v1/admin/admins", getBody(t, es.mux, "/api/v1/admin/admins"), "admins")

	// A zone stored with no allowed actions reads back with a nil list.
	if _, err := es.rbac.CreateZone(context.Background(), rbac.Zone{ID: "bare", Name: "Bare"}, "user:test"); err != nil {
		t.Fatalf("create zone: %v", err)
	}
	assertEmptyArray(t, "/api/v1/admin/zones", getBody(t, es.mux, "/api/v1/admin/zones"), "zones.0.allowed_actions")
}

func TestListFieldsEmptyStore_Graph(t *testing.T) {
	es := newEmptyStoreServer(t, nil)

	summary := getBody(t, es.mux, "/api/v1/graph/summary")
	assertEmptyArray(t, "/api/v1/graph/summary", summary, "RecentlyAdded")
	assertEmptyArray(t, "/api/v1/graph/summary", summary, "RecentlyUpdated")

	if err := es.graph.AddNode(context.Background(), graph.Node{ID: "lone", Type: "service"}); err != nil {
		t.Fatalf("add node: %v", err)
	}
	for _, depth := range []string{"0", "1"} {
		route := "/api/v1/graph/related?nodeID=lone&depth=" + depth
		assertEmptyArray(t, route, getBody(t, es.mux, route), "Edges")
	}
}

func TestListFieldsEmptyStore_RunSITREP(t *testing.T) {
	ts, sessRepo, _ := newRunsServer(t)
	sessionID := declareIncident(t, sessRepo, "user:alice")
	runID := startRun(t, ts, sessionID, "user:alice")

	resp := doRequest(t, http.MethodGet, ts.URL+"/api/v1/runs/"+runID, "user:alice", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /runs/{id} = %d, want 200", resp.StatusCode)
	}
	var raw json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertEmptyArray(t, "/api/v1/runs/{id}", raw, "world_handles")
	assertEmptyArray(t, "/api/v1/runs/{id}", raw, "action_ledger")
}

func TestListFieldsEmptyStore_DatastoreStat(t *testing.T) {
	registry := adapters.NewRegistry()
	registry.Register("pg", &mockPostgresAdapter{stat: &postgresadapter.Stat{}})
	registry.Register("my", &mockMySQLAdapter{stat: &mysqladapter.Stat{}})
	es := newEmptyStoreServer(t, registry)

	pg := getBody(t, es.mux, "/api/v1/postgresql/pg/stat")
	for _, field := range []string{"activity", "tables", "replication"} {
		assertEmptyArray(t, "/api/v1/postgresql/{id}/stat", pg, "stat."+field)
	}
	assertEmptyArray(t, "/api/v1/mysql/{id}/stat", getBody(t, es.mux, "/api/v1/mysql/my/stat"), "stat.processes")
}

func TestListFieldsEmptyStore_AdapterNestedLists(t *testing.T) {
	registry := adapters.NewRegistry()
	registry.Register("ngx", &mockNginxAdapter{ingresses: []nginxadapter.Ingress{
		{Name: "no-rules"},
		{Name: "no-paths", Rules: []nginxadapter.IngressRule{{Host: "a.example"}}},
	}})
	registry.Register("env", &mockEnvoyAdapter{clusters: []envoyidapter.ClusterStatus{{Name: "c"}}})
	registry.Register("graf", &mockGrafanaAdapter{
		dashboards: []grafanaadapter.Dashboard{{UID: "d"}},
		dashboard:  &grafanaadapter.DashboardDetail{UID: "d"},
	})
	es := newEmptyStoreServer(t, registry)

	ingresses := getBody(t, es.mux, "/api/v1/nginx/ngx/ingresses")
	assertEmptyArray(t, "/api/v1/nginx/{id}/ingresses", ingresses, "ingresses.0.rules")
	assertEmptyArray(t, "/api/v1/nginx/{id}/ingresses", ingresses, "ingresses.1.rules.0.paths")

	clusters := getBody(t, es.mux, "/api/v1/envoy/env/clusters")
	assertEmptyArray(t, "/api/v1/envoy/{id}/clusters", clusters, "clusters.0.host_statuses")

	dashboards := getBody(t, es.mux, "/api/v1/grafana/graf/dashboards")
	assertEmptyArray(t, "/api/v1/grafana/{id}/dashboards", dashboards, "dashboards.0.tags")

	detail := getBody(t, es.mux, "/api/v1/grafana/graf/dashboards/d")
	assertEmptyArray(t, "/api/v1/grafana/{id}/dashboards/{uid}", detail, "dashboard.tags")
	assertEmptyArray(t, "/api/v1/grafana/{id}/dashboards/{uid}", detail, "dashboard.panels")
}
