# Cached input is priced at the full input price

Status: open

Joe prices every input token at the model's input price, including the ones
the provider served from its prompt cache. Providers bill cached input below
the list price. This item states what was read and measured. It is a design
item and settles nothing.

## What Joe does today

- **A price row has no cached price.** It is one input price, one output
  price and a currency (`PerTokenPrice`, `internal/llmusage/cost.go`).
- **The recorder prices input and output only** (`record`,
  `internal/llmusage/recorder.go`; `EstimateCostNano`, `cost.go`). The cache
  counts are on `llm.TokenUsage` and on the task response, and reach neither
  the cost nor the `llm_usage` row.
- **The counts differ by provider.** Gemini's prompt count includes its
  cached tokens, so the cached count is a subset of input. Anthropic reports
  cached input apart from `input_tokens`, and Joe does not add it in, so on
  that adapter cached reads and cache writes are priced at nothing rather
  than in full.

## What was measured

From joe-pm `threads/carbon-cost-probe.md`:

- The provider reported 46% of the probe's `gemini-4-carbon` input as served
  from cache, and 55% of `gemini-3.8-flash`'s in the proof evaluation.
- The flash bill came to about half of Joe's estimate. Cached input priced in
  full is the likeliest cause. It was not confirmed.
- The cached price for carbon was not read, so no corrected figure exists.

This is a larger error than uncounted thinking was, and it runs the other
way: thinking made recorded cost low, and full-price cached input makes it
high. The cost limits read recorded cost, so they fire early by the same
margin.

## What a design session has to settle

1. Whether a price row carries a cached-read price, and a cache-write price
   where a provider charges a premium for one.
2. What input means per provider once cached tokens are priced apart:
   Gemini's are inside the prompt count and Anthropic's are beside it.
3. Whether `llm_usage` records the cached counts, and what rows already
   written mean.
4. What a provider that reports no cache count is priced at.

## Neighbours

- [`price-rows-dated-changes`](price-rows-dated-changes.md): the other things
  a price row cannot hold, a dated change and a prompt-size tier. A cached
  price is a third.
- [`thinking-tokens-unrecorded`](thinking-tokens-unrecorded.md): what is left
  of the thinking question.

Filed by joe-pm `threads/thinking-tokens-counted.md`.
