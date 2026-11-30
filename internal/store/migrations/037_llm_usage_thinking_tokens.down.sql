-- Reverse of 037: drop the thinking count. output_tokens keeps its value, so
-- a row written after 037 still counts thinking inside it.

ALTER TABLE llm_usage DROP COLUMN thinking_tokens;
