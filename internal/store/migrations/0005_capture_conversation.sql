-- sync_research over MCP (PRD section 8, PR 4).
--
-- conversation_key is an opaque id the assistant makes up for one chat and
-- sends with every sync_research call from it. Within one person and key, an
-- entry with the same kind and normalised title as one already saved there
-- is reported as a duplicate and not saved again. What a repeated key should
-- do beyond that (replace earlier entries, share earlier drafts) may change
-- after the no-typing test (docs/prompts/M0-no-typing.md).
--
-- result is what the request produced, as JSON: one {"id", "duplicate"} per
-- submitted entry, in order. A repeated request (same idempotency_key)
-- answers from it instead of saving again. It holds ids only, no entry text,
-- so a withdrawal (PRD 10.5) leaves no copy of the text here.
ALTER TABLE captures ADD COLUMN conversation_key TEXT
  CHECK (conversation_key IS NULL OR length(conversation_key) BETWEEN 1 AND 128);
ALTER TABLE captures ADD COLUMN result TEXT;
CREATE INDEX captures_conversation ON captures (person_id, conversation_key) WHERE conversation_key IS NOT NULL;
