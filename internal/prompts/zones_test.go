package prompts

import (
	"strings"
	"testing"
)

// emptyZoneScope is the section as the task route assembles it when the
// requested zones exist and hold no component (D-0175): the allow-list is
// empty and non-nil, and the executor denies every component-scoped call.
func emptyZoneScope() string {
	return BuildZoneScopePrompt(ZoneScopeParams{
		ZoneNamesStr:        "Empty Zone (zone-empty)",
		AllowedComponentIDs: []string{},
		OtherZoneComponents: map[string][]string{"Frontend Zone (zone-a)": {"k8s-frontend"}},
	})
}

// scopeStatement is the part of the section above the shared ZONE BOUNDARY
// RULES: the statement of what this task's scope is. The rules below it are
// common to every scoped task and are not what the empty-scope branch says.
func scopeStatement(t *testing.T, section string) string {
	t.Helper()
	i := strings.Index(section, "ZONE BOUNDARY RULES")
	if i < 0 {
		t.Fatalf("section has no ZONE BOUNDARY RULES:\n%s", section)
	}
	return section[:i]
}

// TestZoneScopePrompt_EmptyScopeStatesEnforcedWall pins the empty-scope branch
// of the zone-scope section, in the style of
// TestPostureSection_ObservationReadsUnaffected.
//
// The branch used to say "You cannot execute any component-scoped operations"
// while nothing enforced it, the shape of the D-0101 incident: a stopping
// instruction a model follows literally. The scope is now enforced, so the
// text states the wall, says precisely what it covers, and must still not read
// as a reason to stop doing what is permitted.
func TestZoneScopePrompt_EmptyScopeStatesEnforcedWall(t *testing.T) {
	got := scopeStatement(t, emptyZoneScope())

	for _, required := range []struct{ phrase, why string }{
		{"Empty Zone (zone-empty)", "name the authorized zones"},
		{"currently hold no components", "state that they hold no components"},
		{"will be denied", "state that a component-naming call will be denied"},
		{"including a component that resolve_component returned", "say resolution is no exemption"},
		{"Tools that take no component_id remain available", "say the component-free tools stay usable"},
		{"Report the empty scope to the operator as part of your answer", "report the empty scope in the answer"},
		{"carry on with whatever the available tools can establish", "carry on with what is available"},
	} {
		if !strings.Contains(got, required.phrase) {
			t.Errorf("empty-scope branch must %s (missing %q):\n%s", required.why, required.phrase, got)
		}
	}

	// The unenforced flat claim must never come back.
	if strings.Contains(got, "You cannot execute any component-scoped operations") {
		t.Errorf("empty-scope branch still carries the flat stopping claim:\n%s", got)
	}

	// Nothing telling the model to stop, defer, or hand steps to the operator.
	lower := strings.ToLower(got)
	for _, forbidden := range []string{
		"you cannot execute",
		"stop",
		"defer",
		"hand ",
		"ask the operator",
		"wait for the operator",
	} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("empty-scope branch must not read as a reason to stop (found %q):\n%s", forbidden, got)
		}
	}
}

// TestZoneScopePrompt_EmptyScopeKeepsResolveBeforeActing guards the rule
// pinned in tasksystem_resolve_test.go, which sits above this section in the
// assembled prompt: resolution is a read and is always available. The empty
// scope denies calls that NAME a component; it must not tell the model that
// resolving is unavailable or pointless, and resolve_component must be among
// the tools it says remain available.
func TestZoneScopePrompt_EmptyScopeKeepsResolveBeforeActing(t *testing.T) {
	got := scopeStatement(t, emptyZoneScope())

	if !strings.Contains(got, "resolve_component among them") {
		t.Errorf("empty-scope branch must name resolve_component as still available:\n%s", got)
	}
	lower := strings.ToLower(got)
	for _, forbidden := range []string{
		"do not call resolve_component",
		"do not resolve",
		"resolve_component will be denied",
		"resolve_component is denied",
		"cannot resolve",
	} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("empty-scope branch cuts across resolve-before-acting (found %q):\n%s", forbidden, got)
		}
	}

	// The rule itself is still in the prompt the section is appended to.
	for _, required := range []string{
		"before you use it as a component_id",
		"Resolution is a read and is always available to you",
	} {
		if !strings.Contains(TaskSystem, required) {
			t.Errorf("TaskSystem lost the resolve-before-acting rule (missing %q)", required)
		}
	}
}

// The non-empty branch is untouched by D-0175: it lists the authorized IDs and
// says nothing about an empty scope.
func TestZoneScopePrompt_NonEmptyBranchUnchanged(t *testing.T) {
	got := scopeStatement(t, BuildZoneScopePrompt(ZoneScopeParams{
		ZoneNamesStr:        "Frontend Zone (zone-a)",
		AllowedComponentIDs: []string{"k8s-frontend"},
	}))
	if !strings.Contains(got, "Your authorized zones: Frontend Zone (zone-a)\nAuthorized component IDs: k8s-frontend\n") {
		t.Errorf("non-empty branch changed:\n%s", got)
	}
	if strings.Contains(got, "hold no components") {
		t.Errorf("non-empty branch carries empty-scope text:\n%s", got)
	}
}
