-- v0.6 Phase 1: cost per page. An LLM call made for one cell (a bee's AI
-- skill, the queen verifying that cell, a fix or re-check) records it, so
-- spend can be summed per page as well as per run. Run-level calls (the
-- queen's checkpoints, chat) leave it empty.
ALTER TABLE llm_calls ADD COLUMN cell_id bigint REFERENCES cells (id) ON DELETE SET NULL;
CREATE INDEX llm_calls_cell_idx ON llm_calls (cell_id) WHERE cell_id IS NOT NULL;
