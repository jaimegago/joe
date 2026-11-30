-- thinking-tokens-counted (D-0174): an llm_usage row says how many of its
-- output tokens were thinking.
--
-- output_tokens is every token billed at the output price, the model's
-- thinking (reasoning) tokens included. thinking_tokens is the "of which"
-- figure beside it: a count inside output_tokens, never one to add to it, and
-- never priced on its own.
--
-- The column is NULL when the provider gave no thinking breakdown for the
-- call, and on every row written before this migration. NULL reads as "not
-- recorded", never as zero: for a model that thinks, a NULL row's
-- output_tokens may leave thinking out, because rows written before this
-- migration recorded the Gemini answer count alone. No row is backfilled and
-- none is estimated. Nothing stored could correct one, since the table never
-- held the provider's total.
--
-- ADD COLUMN leaves the table, its indexes and every existing row in place.

ALTER TABLE llm_usage ADD COLUMN thinking_tokens INTEGER;
