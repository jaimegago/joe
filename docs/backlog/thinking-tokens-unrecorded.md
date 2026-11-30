# Does the output cap bound thinking, and should Joe set a thinking budget

Status: open
Priority: later

Joe counts thinking tokens since D-0174: output includes them for every
provider, a thinking count sits beside it, and every meter is input plus
output. One question from the original item is left, and this file carries
only that. It settles nothing.

## The question

- **Does the output cap bound thinking?** Every capability row caps output at
  4,096 (`internal/llmusage/capabilities.go`), and the Gemini adapter sends
  it as `MaxOutputTokens` (`applyMaxOutputTokens`,
  `internal/llm/gemini/gemini.go`). Whether a Gemini model counts its
  thinking against that cap, and what it does when thinking alone would
  exceed it, has not been read.
- **Should Joe set a thinking budget?** Joe sends no thinking setting to any
  provider, so thinking runs at each model's default. Setting one is a
  product decision about how the agent behaves, not an accounting fix.

## What is known

- **Measured, one probe.** On `gemini-4-carbon` at the model's default,
  thinking ran from 98 to 942 tokens a call, and no truncation was seen
  (joe-pm `threads/carbon-cost-probe.md`). At that size it sits well inside
  the cap whichever way the cap counts.
- **Read, for Anthropic.** Anthropic documents that thinking tokens count
  toward `max_tokens` for the turn (read 2026-11-30). Joe enables no extended
  thinking on that adapter, so nothing reaches the cap today.
- **Not read:** the same fact for Gemini and for OpenAI-compatible servers.

## What would reopen this at a higher priority

A truncated answer on a thinking model, or a `thinking_tokens` count on the
task response that approaches the cap. Both are visible now: the count is on
every Gemini call.

## Neighbours

- [`cached-input-pricing`](cached-input-pricing.md): the larger error in
  recorded cost, in the opposite direction.
- [`llmusage-tables-cover-two-models`](llmusage-tables-cover-two-models.md):
  where the cap's value per model lives.

Rewritten in place by joe-pm `threads/thinking-tokens-counted.md`; the
original item was filed by joe-pm `threads/thinking-tokens-item.md`.
