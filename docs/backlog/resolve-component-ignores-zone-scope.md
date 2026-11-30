# `resolve_component` ignores the task's zone scope, so it can offer components the executor will deny

Status: open
Priority: later

Filed by `zone-scope-fail-closed` (D-0175, ruling 4) as a gap adjacent to that work,
not fixed there.

## The gap

A task's zone scope (`allowed_zones`) is enforced at one point: the executor's zone check
(`internal/tools/executor.go`, the step that compares `args["component_id"]` against the
allow-list), which runs after the write floor and before `safety.CheckAccess`. A call
counts as component-scoped only when it carries a non-empty `component_id`.

`resolve_component` carries none, so the zone check never sees it. Its candidates are
filtered by the **principal's grants** (`internal/api/inproc_client.go`, the
`ResolveComponent` dispatch through the accessor), not by the **task's** zone scope, and
its fallback lists every component unfiltered (`internal/access/resolvecomponent.go`, the
no-candidate fallback). The same holds for the other tools that name no component:
`list_components`, `graph_query` and `graph_related`.

The task system prompt tells the model to resolve a phrase with `resolve_component` before
using it as a `component_id` (`TestTaskSystem_ResolveBeforeActing`). Under a zone scope,
that rule can lead the model straight to a component the executor will then deny with
`scope_denial`. D-0175's empty-scope wording says so outright, because under an empty
scope every resolved component is denied. The non-empty scope says nothing about it.

## What is open

- Whether resolution under a zone scope should filter to the scope, mark out-of-scope
  candidates, or stay unfiltered with the prompt saying so in every scoped case.
- Whether `list_components` and the graph tools follow the same answer.

Either change touches what the model is told it can reach, so it is a design question
before it is a code change.
