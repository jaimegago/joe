# Scope denials (`scope_denial`) leave no audit row

Status: open
Priority: later

Filed by `zone-scope-fail-closed` (D-0175, ruling 4) as a gap adjacent to that work,
not fixed there.

## The gap

When the executor refuses a tool call because its `component_id` is outside the task's zone
scope, or its `namespace` is outside the namespace scope, it returns a
`ZoneViolationError` or `NamespaceViolationError` before `safety.CheckAccess` and before
the tool runs (`internal/tools/executor.go`). The executor writes no audit row: its only
side effect is the metrics call `RecordToolExecution`. The model receives
`"Error executing tool: <msg>"` with `IsError`, and the task step carries `error_code`
`scope_denial` (`internal/api/writefailure.go`, `classifyWriteFailure`).

Because the call never reaches the guarded accessor, the accessor's per-decision
`infra_access` row is not written either. A refused attempt to reach a component outside
the operator's scope is visible in the task response and the session transcript, and
nowhere in `audit_log`.

## What was re-established (2026-11-30)

No layer above the executor audits a scope denial. The writers of `audit_log` that sit on
the task path are:

- the accessor, which writes one row per decision it makes and is never reached by a
  denied call;
- `captaingate`, which audits only its own incident-regime refusals
  (`ActionCaptainGateRefused`);
- the agent loop, which audits the iteration cap and the session token ceiling
  (`KindLLMLimitTriggered`);
- the task handler, which audits a context-window overflow.

None handles `ZoneViolationError` or `NamespaceViolationError`. Observed directly: a task
scoped to a zone with no components, whose scripted `k8s_get` was denied with
`scope_denial`, left exactly one `audit_log` row, the graph-summary read made while the
prompt was assembled, and none for the denied call.

## What is open

Whether a scope denial is an auditable decision (it is a refusal to reach a managed system
the operator excluded, and the accessor audits its own denials), and if so where the row
is written, with what `kind`, and under which failure posture (D-0169).
