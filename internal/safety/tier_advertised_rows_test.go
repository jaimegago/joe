package safety_test

import (
	"sort"
	"testing"

	"github.com/jaimegago/joe/internal/core"
	"github.com/jaimegago/joe/internal/coreagent"
	"github.com/jaimegago/joe/internal/safety"
	"github.com/jaimegago/joe/internal/tools"
	coretools "github.com/jaimegago/joe/internal/tools/core"
)

// stubCoreClient satisfies coretools.CoreToolsClient for registry
// construction. Registration only stores the client; no method is called, so
// the embedded nil interface is sufficient.
type stubCoreClient struct{ coretools.CoreToolsClient }

// productionToolRegistries returns, per production registration path, the tool
// names that path advertises. The production paths are:
//
//   - tools.NewCoreRegistry — the user task loop (internal/api/tasks.go) and
//     the autonomous run loop (internal/api/autorun.go). Its registrations are
//     unconditional: no configuration gates any of them, and web_search is
//     registered whether or not a search backend is configured.
//   - coreagent.New — the agent:core registry, built by registerCoreAgentTools.
//     It is walked through the exported constructor rather than the
//     unexported helper, so the path walked is the one production builds.
//
// A production registration path added later escapes the test below unless it
// is added here. That is a limit of the property, not a guarantee of totality.
func productionToolRegistries(t *testing.T) map[string][]string {
	t.Helper()

	paths := map[string][]string{}

	coreRegistry := tools.NewCoreRegistry(stubCoreClient{}, nil, nil)
	for _, def := range coreRegistry.ToDefinitions() {
		paths["tools.NewCoreRegistry"] = append(paths["tools.NewCoreRegistry"], def.Name)
	}

	agent := coreagent.New(&core.Services{}, nil, nil)
	for _, tool := range agent.GetAvailableTools() {
		paths["coreagent.New"] = append(paths["coreagent.New"], tool.Name())
	}

	for path, names := range paths {
		sort.Strings(names)
		paths[path] = names
	}
	return paths
}

// TestAdvertisedToolsHaveExplicitRows asserts that every tool name a
// production registry advertises is a key in safety's toolRegistry.
//
// A tool registered with no row does not fail any class pin: it is absent from
// both toolRegistry and the literal pin, so TestToolRegistry_ClassPinIsExhaustive
// passes. ClassifyTool then sends it to the unknown-tool default — Mutate, with
// no policy key — so it is floor-blocked and denied on every call, and the
// suite stays green while the tool is silently unusable. That has happened
// twice; TestClassifyRepoSearchIsRead and TestClassifyResolveComponentIsRead
// were each written after the fact for one tool. This test generalizes them.
//
// One direction only. It does NOT assert that every row has an advertiser:
// rows for tools no constructor registers, and the parked graph_* writers, are
// docs/backlog/advertised-dead-tools.md's question, not this test's.
func TestAdvertisedToolsHaveExplicitRows(t *testing.T) {
	paths := productionToolRegistries(t)

	for _, path := range []string{"tools.NewCoreRegistry", "coreagent.New"} {
		names := paths[path]
		// Sanity: a path that advertised nothing would pass vacuously.
		if len(names) == 0 {
			t.Fatalf("%s advertises no tools — the assertion below is vacuous for it", path)
		}
		t.Logf("%s advertises %d tools", path, len(names))

		for _, name := range names {
			if !safety.HasExplicitToolRow(name) {
				t.Errorf("%s advertises %q, which has no row in toolRegistry "+
					"(internal/safety/tier.go) — it falls to the unknown-tool default "+
					"(Mutate, denied) and is unusable; add an explicit row and pin its class "+
					"in pinnedToolClasses", path, name)
			}
		}
	}
}
