package api

import (
	"context"
	"strings"
	"testing"

	"github.com/jaimegago/joe/internal/agentloop"
)

// runScoped resolves the request's zone scope once, builds the task run from
// that one value, and runs it, returning the resolution, the prepared run and
// the system prompt the model received.
func runScoped(t *testing.T, zones []string) (zoneScopeResult, *preparedTask, string) {
	t.Helper()
	stub := &zoneScopeLLM{}
	f := setupZoneScopeServer(t, stub, zoneScopeOpts{})
	h := &taskHandler{server: f.srv}
	ctx := context.Background()

	req := taskRequest{Message: "hi"}
	if zones != nil {
		req.Config = &taskConfig{AllowedZones: zones}
	}
	scope, err := h.resolveZoneScope(ctx, req.Config)
	if err != nil {
		t.Fatalf("resolveZoneScope(%v): %v", zones, err)
	}
	prepared := h.buildTaskRun(ctx, req, scope, 1, &agentloop.SliceObserver{})
	t.Cleanup(prepared.session.Close)
	if _, err := prepared.agent.Run(ctx, prepared.session, "hi"); err != nil {
		t.Fatalf("agent.Run: %v", err)
	}
	return scope, prepared, stub.firstSystem()
}

// Break-test 4. For a requested zone that exists and holds no component, the
// system prompt the model receives carries the empty-scope section AND the
// executor holds a non-nil, empty allow-list, both from one resolution. The
// prompt used to claim a total block while the executor held no restriction
// at all; here the two are read back from the same run.
func TestBuildTaskRun_EmptyZoneScope_PromptAndExecutorAgree(t *testing.T) {
	scope, prepared, system := runScoped(t, []string{"zone-empty"})

	if scope.allowedComponentIDs == nil || len(scope.allowedComponentIDs) != 0 {
		t.Errorf("resolution of a known empty zone: allowedComponentIDs = %#v, want empty and non-nil", scope.allowedComponentIDs)
	}

	// The prompt: the section from this resolution, in its empty-scope branch.
	if scope.scopeDesc == "" || !strings.Contains(system, scope.scopeDesc) {
		t.Fatalf("system prompt does not carry the zone-scope section this resolution produced:\n%s", system)
	}
	if !strings.Contains(system, "Empty Zone (zone-empty)") || !strings.Contains(system, "currently hold no components") {
		t.Errorf("system prompt lacks the empty-scope statement:\n%s", system)
	}

	// The executor: the restriction from the same resolution, deny-all.
	ids, restricted := prepared.executor.AllowedComponents()
	if !restricted {
		t.Fatalf("executor holds no component restriction while the prompt states an empty scope")
	}
	if len(ids) != 0 {
		t.Fatalf("executor allow-list = %v, want empty", ids)
	}
}

// Regression pin 6 at the executor. Absent and [] install no restriction and
// add no section; a matching scope installs exactly its components and the
// prompt lists them. All three hold on main as well.
func TestBuildTaskRun_ZoneScopeRegression(t *testing.T) {
	for _, tc := range []struct {
		name  string
		zones []string
	}{
		{"absent", nil},
		{"empty-list", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, prepared, system := runScoped(t, tc.zones)
			if ids, restricted := prepared.executor.AllowedComponents(); restricted {
				t.Errorf("no zone scope requested, yet the executor is restricted to %v", ids)
			}
			if strings.Contains(system, "SECURITY SCOPE") {
				t.Errorf("no zone scope requested, yet the prompt carries a zone-scope section")
			}
		})
	}
	t.Run("matching", func(t *testing.T) {
		_, prepared, system := runScoped(t, []string{"zone-a"})
		ids, restricted := prepared.executor.AllowedComponents()
		if !restricted || strings.Join(ids, ",") != "k8s-frontend" {
			t.Errorf("executor restriction = %v (restricted %v), want [k8s-frontend]", ids, restricted)
		}
		if !strings.Contains(system, "Authorized component IDs: k8s-frontend") {
			t.Errorf("prompt does not list the matching component:\n%s", system)
		}
	})
}
