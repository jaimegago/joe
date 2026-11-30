//go:build e2e
// +build e2e

package e2e

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// thinkingScript is DefaultScript's one-tool-call turn with a usage on every
// reply: each reports a completion count and, when reasoning is non-nil, how
// many of those tokens were reasoning. The three replies differ so a count
// read back cannot be one reply's figure repeated.
func thinkingScript(reasoning func(n int) *int) Script {
	return func(call int, req ChatRequest) (Reply, error) {
		switch {
		case req.IsSessionTitle():
			return Reply{Content: "Localhost Lookup", Usage: Usage{PromptTokens: 20, CompletionTokens: 3}}, nil
		case req.IsToolIntentProbe():
			return Reply{
				Content: "No tool call was intended; the answer stands.",
				Usage:   Usage{PromptTokens: 170, CompletionTokens: 8, ReasoningTokens: reasoning(0)},
			}, nil
		case req.HasTools() && !req.HasToolResult():
			return Reply{
				ToolCalls: []ToolCall{{Name: DefaultToolName, Args: map[string]any{"hostname": "localhost", "record_type": "A"}}},
				Usage:     Usage{PromptTokens: 100, CompletionTokens: 60, ReasoningTokens: reasoning(40)},
			}, nil
		default:
			return Reply{
				Content: DefaultAnswer,
				Usage:   Usage{PromptTokens: 150, CompletionTokens: 90, ReasoningTokens: reasoning(55)},
			}, nil
		}
	}
}

// taskCalls returns the replies the responder gave to one task's own calls:
// everything from index from on, less the call joe makes outside the task to
// name the new session. That call is asynchronous, carries no task id, and is
// in neither the task's totals nor its llm_usage rows.
func taskCalls(calls []RecordedCall, from int) []RecordedCall {
	var out []RecordedCall
	for _, c := range calls[from:] {
		if !c.Request.IsSessionTitle() {
			out = append(out, c)
		}
	}
	return out
}

// usageRow is one llm_usage row as joe persisted it.
type usageRow struct {
	input, output int
	thinking      sql.NullInt64
}

// taskUsageRows reads the llm_usage rows joe wrote for one task, in the order
// it wrote them, from joe's database file, read-only. No HTTP read serves a
// row's thinking count, so the persisted row is read where it is persisted.
func taskUsageRows(t *testing.T, h *JoeTestHarness, taskID string) []usageRow {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.DBPath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT input_tokens, output_tokens, thinking_tokens FROM llm_usage WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		t.Fatalf("read llm_usage for task %s: %v", taskID, err)
	}
	defer rows.Close()
	var out []usageRow
	for rows.Next() {
		var r usageRow
		if err := rows.Scan(&r.input, &r.output, &r.thinking); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestE2E_ThinkingTokensCounted drives one turn over the public API against a
// responder whose every completion reports reasoning tokens inside its
// completion count, and reads the count back in two places: on the task
// response, where output_tokens includes it and thinking_tokens equals it, and
// on the llm_usage rows joe persisted for the task.
//
// A second turn, against a responder that reports no reasoning breakdown,
// shows the other half of the contract: thinking_tokens is absent from the
// response and NULL in the row, never a zero.
//
// The expected figures are summed from the replies the responder actually
// gave, so the test follows the loop if the number of calls in a turn changes.
func TestE2E_ThinkingTokensCounted(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	harness := NewTestHarness(t)
	defer harness.Stop()
	if err := harness.Start(); err != nil {
		t.Fatalf("failed to start harness: %v", err)
	}

	// --- A turn whose every call reports its reasoning count.
	harness.Responder.SetScript(thinkingScript(func(n int) *int { return &n }))
	before := len(harness.Responder.Calls())
	resp, err := harness.RunTask("Resolve localhost and tell me what you found.")
	if err != nil {
		t.Fatalf("POST /api/v1/tasks: %v", err)
	}
	if resp.Status != "completed" {
		t.Fatalf("status = %q (error %q), want completed", resp.Status, resp.Error)
	}
	calls := taskCalls(harness.Responder.Calls(), before)
	if len(calls) == 0 {
		t.Fatal("the turn made no call to the responder")
	}
	var wantInput, wantOutput, wantThinking int
	for _, c := range calls {
		wantInput += c.Reply.Usage.PromptTokens
		wantOutput += c.Reply.Usage.CompletionTokens
		wantThinking += *c.Reply.Usage.ReasoningTokens
	}
	if wantThinking == 0 {
		t.Fatal("the script reported no reasoning tokens; the test would prove nothing")
	}

	// On the task response: output includes the reasoning count, and
	// thinking_tokens is that count, beside it and never added to it.
	if resp.TotalTokens.InputTokens != wantInput {
		t.Errorf("total_tokens.input_tokens = %d, want %d", resp.TotalTokens.InputTokens, wantInput)
	}
	if resp.TotalTokens.OutputTokens != wantOutput {
		t.Errorf("total_tokens.output_tokens = %d, want %d (the completion counts, reasoning included)", resp.TotalTokens.OutputTokens, wantOutput)
	}
	if resp.TotalTokens.ThinkingTokens == nil {
		t.Fatalf("total_tokens.thinking_tokens is absent, want %d", wantThinking)
	}
	if got := *resp.TotalTokens.ThinkingTokens; got != wantThinking {
		t.Errorf("total_tokens.thinking_tokens = %d, want %d", got, wantThinking)
	}
	if resp.TotalTokens.OutputTokens < wantThinking {
		t.Errorf("total_tokens.output_tokens = %d is below thinking_tokens %d; thinking is a figure inside output", resp.TotalTokens.OutputTokens, wantThinking)
	}

	// Per step: each step's usage carries its own call's two figures.
	if len(resp.Steps) == 0 {
		t.Fatal("the turn reported no steps")
	}
	for i, step := range resp.Steps {
		u := step.LLMResponse.Usage
		if u.ThinkingTokens == nil {
			t.Errorf("steps[%d].llm_response.usage.thinking_tokens is absent", i)
			continue
		}
		matched := false
		for _, c := range calls {
			if c.Reply.Usage.CompletionTokens == u.OutputTokens && *c.Reply.Usage.ReasoningTokens == *u.ThinkingTokens {
				matched = true
			}
		}
		if !matched {
			t.Errorf("steps[%d].llm_response.usage = output %d / thinking %d, which no reply of the turn reported", i, u.OutputTokens, *u.ThinkingTokens)
		}
	}

	// Through the persisted rows: one llm_usage row per call, each carrying
	// that call's output count and the reasoning count inside it.
	rows := taskUsageRows(t, harness, resp.TaskID)
	if len(rows) != len(calls) {
		t.Fatalf("llm_usage holds %d rows for task %s, want %d (one per responder call)", len(rows), resp.TaskID, len(calls))
	}
	for i, row := range rows {
		want := calls[i].Reply.Usage
		if row.input != want.PromptTokens || row.output != want.CompletionTokens {
			t.Errorf("llm_usage row %d = input %d / output %d, want %d / %d", i, row.input, row.output, want.PromptTokens, want.CompletionTokens)
		}
		if !row.thinking.Valid || int(row.thinking.Int64) != *want.ReasoningTokens {
			t.Errorf("llm_usage row %d thinking_tokens = %+v, want %d", i, row.thinking, *want.ReasoningTokens)
		}
	}

	// --- A turn whose calls report no reasoning breakdown.
	harness.Responder.SetScript(thinkingScript(func(int) *int { return nil }))
	before = len(harness.Responder.Calls())
	plain, err := harness.RunTask("Resolve localhost once more.")
	if err != nil {
		t.Fatalf("POST /api/v1/tasks: %v", err)
	}
	if plain.Status != "completed" {
		t.Fatalf("status = %q (error %q), want completed", plain.Status, plain.Error)
	}
	plainCalls := taskCalls(harness.Responder.Calls(), before)
	wantOutput = 0
	for _, c := range plainCalls {
		wantOutput += c.Reply.Usage.CompletionTokens
	}
	if plain.TotalTokens.OutputTokens != wantOutput {
		t.Errorf("total_tokens.output_tokens = %d, want %d", plain.TotalTokens.OutputTokens, wantOutput)
	}
	if plain.TotalTokens.ThinkingTokens != nil {
		t.Errorf("total_tokens.thinking_tokens = %d, want it absent: the responder reported no breakdown", *plain.TotalTokens.ThinkingTokens)
	}
	for i, step := range plain.Steps {
		if step.LLMResponse.Usage.ThinkingTokens != nil {
			t.Errorf("steps[%d].llm_response.usage.thinking_tokens = %d, want it absent", i, *step.LLMResponse.Usage.ThinkingTokens)
		}
	}
	plainRows := taskUsageRows(t, harness, plain.TaskID)
	if len(plainRows) != len(plainCalls) {
		t.Fatalf("llm_usage holds %d rows for task %s, want %d", len(plainRows), plain.TaskID, len(plainCalls))
	}
	for i, row := range plainRows {
		if row.thinking.Valid {
			t.Errorf("llm_usage row %d thinking_tokens = %d, want NULL (not recorded)", i, row.thinking.Int64)
		}
	}

	t.Logf("✓ task %s: output_tokens %d of which thinking_tokens %d over %d calls, %d llm_usage rows; task %s: no breakdown, thinking absent and NULL",
		resp.TaskID, resp.TotalTokens.OutputTokens, wantThinking, len(calls), len(rows), plain.TaskID)
}
