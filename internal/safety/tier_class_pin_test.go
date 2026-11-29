package safety

import (
	"sort"
	"testing"
)

// pinnedToolClasses is the exhaustive, literal pin of every toolRegistry row's
// action class. It is the expectation TestToolRegistry_ClassPinIsExhaustive
// compares the registry against, so it must stay a hand-written literal.
//
// DO NOT build this table from toolRegistry, ClassifyTool, or anything derived
// from either. A table computed from the registry at test time compares the
// registry with itself and can never fail — the vacuity
// docs/backlog/structural-guard-vacuity.md describes. The point of the pin is
// that changing a tool's class, adding a tool, or removing one takes an edit
// here as well as in tier.go, so the change is deliberate and visible in the
// diff.
//
// What this pins is that a class is STABLE, not that it is CORRECT. A new
// mutating tool written as ActionRead both in tier.go and here passes. No test
// can decide from a name whether a tool mutates the managed system; that stays
// a review question.
//
// Every row is here, including rows no production registry advertises today —
// the six rows with no constructor (datadog_query, splunk_query,
// dynatrace_query, newrelic_query, github_list_prs, gitlab_list_mrs; see
// docs/backlog/advertised-dead-tools.md) and the three parked graph_* writers
// (internal/coreagent/agent.go). Pinning a row decides nothing about its fate:
// deleting one is an edit to both tables.
//
// The grouping mirrors tier.go.
var pinnedToolClasses = map[string]ActionClass{
	// Core tools
	"list_components":   ActionRead,
	"graph_query":       ActionRead,
	"graph_related":     ActionRead,
	"k8s_get":           ActionRead,
	"k8s_logs":          ActionRead,
	"git_read":          ActionRead,
	"git_log":           ActionRead,
	"git_diff":          ActionRead,
	"aws_ec2":           ActionRead,
	"aws_eks":           ActionRead,
	"aws_rds":           ActionRead,
	"aws_vpc":           ActionRead,
	"repo_search":       ActionRead,
	"resolve_component": ActionRead,

	// Observability
	"prometheus_query": ActionRead,
	"loki_query":       ActionRead,
	"tempo_search":     ActionRead,
	"jaeger_traces":    ActionRead,

	// Alerting and dashboards
	"alertmanager_alerts": ActionRead,
	"pagerduty_incidents": ActionRead,
	"grafana_dashboards":  ActionRead,

	// Shared diagnostics
	"tcp_connect":  ActionRead,
	"port_scan":    ActionRead,
	"dns_lookup":   ActionRead,
	"http_request": ActionRead,
	"trace_route":  ActionRead,
	"web_search":   ActionRead,

	// Data stores
	"postgres_stat":         ActionRead,
	"postgres_query":        ActionRead,
	"mysql_stat":            ActionRead,
	"mysql_query":           ActionRead,
	"redis_info":            ActionRead,
	"redis_slowlog":         ActionRead,
	"mongodb_stat":          ActionRead,
	"kafka_topics":          ActionRead,
	"kafka_brokers":         ActionRead,
	"kafka_consumers":       ActionRead,
	"elasticsearch_health":  ActionRead,
	"elasticsearch_indices": ActionRead,

	// Networking and ingress
	"nginx_ingresses":  ActionRead,
	"nginx_status":     ActionRead,
	"nginx_config":     ActionRead,
	"envoy_clusters":   ActionRead,
	"envoy_config":     ActionRead,
	"envoy_stats":      ActionRead,
	"istio_config":     ActionRead,
	"istio_resource":   ActionRead,
	"cilium_policies":  ActionRead,
	"cilium_endpoints": ActionRead,

	// Security and runtime
	"falco_alerts": ActionRead,
	"falco_rules":  ActionRead,

	// Proprietary observability vendors (no constructor registers these)
	"datadog_query":   ActionRead,
	"splunk_query":    ActionRead,
	"dynatrace_query": ActionRead,
	"newrelic_query":  ActionRead,

	// Container registries
	"registry_query":    ActionRead,
	"artifactory_query": ActionRead,
	"ecr_query":         ActionRead,

	// K8s CRD-based tools
	"certmanager_certs":    ActionRead,
	"certmanager_issuers":  ActionRead,
	"keda_scaledobjects":   ActionRead,
	"opa_constraints":      ActionRead,
	"opa_violations":       ActionRead,
	"crossplane_providers": ActionRead,
	"crossplane_resources": ActionRead,

	// GitOps, CD and IaC
	"argocd_apps":        ActionRead,
	"argocd_app":         ActionRead,
	"argocd_diff":        ActionRead,
	"argocd_history":     ActionRead,
	"flux_status":        ActionRead,
	"flux_resource":      ActionRead,
	"terraform_state":    ActionRead,
	"terraform_resource": ActionRead,
	"terraform_outputs":  ActionRead,
	"helm_releases":      ActionRead,
	"helm_release":       ActionRead,
	"helm_history":       ActionRead,

	// Joe's own model maintenance (Read per D-0018/D-0019)
	"graph_add_node":     ActionRead,
	"graph_add_edge":     ActionRead,
	"graph_update_node":  ActionRead,
	"register_component": ActionRead,

	// Code review — read-only PR/MR data
	"github_pr_get":   ActionRead,
	"github_pr_diff":  ActionRead,
	"github_list_prs": ActionRead,
	"gitlab_mr_get":   ActionRead,
	"gitlab_mr_diff":  ActionRead,
	"gitlab_list_mrs": ActionRead,

	// Code review — external PR/MR thread writes
	"github_comment":         ActionMutate,
	"gitlab_comment":         ActionMutate,
	"github_request_changes": ActionMutate,
}

// TestToolRegistry_ClassPinIsExhaustive asserts toolRegistry equals
// pinnedToolClasses exactly: the same key set, and the same class for every
// key. It is the break-test for four regressions, each of which fails it:
//
//   - a Read row flipped to Mutate — the direction that silently disables a
//     tool, and which TestActionClass_IsBinary and
//     TestRegisteredMutatesAreUngrantable both pass, since the row is still
//     binary and still a denied Mutate;
//   - a Mutate row flipped to Read — which would skip the act-policy gate and
//     the write floor;
//   - a row added to toolRegistry with no pin;
//   - a pin with no row, i.e. a row deleted or renamed in tier.go alone.
//
// A tool advertised by a production registry with no row at all is missing
// from both sides of this comparison and passes it; that case is pinned by
// TestAdvertisedToolsHaveExplicitRows (tier_advertised_rows_test.go).
func TestToolRegistry_ClassPinIsExhaustive(t *testing.T) {
	// Sanity: an empty pin compared with an empty registry would pass
	// vacuously.
	if len(pinnedToolClasses) == 0 {
		t.Fatal("pinnedToolClasses is empty — the comparison below is vacuous")
	}

	for _, name := range sortedKeys(toolRegistry) {
		want, pinned := pinnedToolClasses[name]
		if !pinned {
			t.Errorf("toolRegistry row %q (class %v) has no entry in pinnedToolClasses — "+
				"a row added to tier.go must be pinned here in the same change", name, toolRegistry[name].Class)
			continue
		}
		if got := toolRegistry[name].Class; got != want {
			t.Errorf("toolRegistry[%q].Class = %v, pinned %v — an action-class change "+
				"must be made deliberately, in tier.go and in this table together", name, got, want)
		}
	}

	for _, name := range sortedKeys(pinnedToolClasses) {
		if _, ok := toolRegistry[name]; !ok {
			t.Errorf("pinnedToolClasses entry %q (class %v) has no row in toolRegistry — "+
				"a row removed or renamed in tier.go must be removed or renamed here too", name, pinnedToolClasses[name])
		}
	}

	// The table classifies through ClassifyTool too, so a future change that
	// stopped ClassifyTool reading toolRegistry would not leave this pin
	// asserting against a map nothing consults.
	for _, name := range sortedKeys(pinnedToolClasses) {
		if _, ok := toolRegistry[name]; !ok {
			continue // reported above
		}
		if got := ClassifyTool(name).Class; got != pinnedToolClasses[name] {
			t.Errorf("ClassifyTool(%q).Class = %v, pinned %v", name, got, pinnedToolClasses[name])
		}
	}
}

// sortedKeys returns m's keys in order, so failures are reported
// deterministically rather than in map-range order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
