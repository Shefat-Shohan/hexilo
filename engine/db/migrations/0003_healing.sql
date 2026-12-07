-- Phase 4: healing. A confirmed finding gets a bandage and/or a fix; policy
-- decides which apply on their own and which wait for approval; a fix is
-- "healed" only after a re-check no longer finds the problem.

ALTER TABLE runs DROP CONSTRAINT runs_state_check;
ALTER TABLE runs ADD CONSTRAINT runs_state_check
    CHECK (state IN ('queued', 'mapping', 'scanning', 'verifying', 'healing', 'completed', 'failed'));

-- issue -> bandaged (temporary protection on) -> fix_ready (waiting for
-- approval) -> healed (every fix passed its re-check).
ALTER TABLE cells DROP CONSTRAINT cells_state_check;
ALTER TABLE cells ADD CONSTRAINT cells_state_check
    CHECK (state IN ('pending', 'scanning', 'clean', 'suspected', 'issue', 'error', 'bandaged', 'fix_ready', 'healed'));

CREATE TABLE fixes (
    id           bigserial PRIMARY KEY,
    run_id       bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    cell_id      bigint      NOT NULL REFERENCES cells (id) ON DELETE CASCADE,
    finding_id   bigint      NOT NULL REFERENCES findings (id) ON DELETE CASCADE,
    kind         text        NOT NULL CHECK (kind IN ('bandage', 'fix')),
    action       text        NOT NULL,          -- policy name, e.g. "remove repeated word"
    apply        text        NOT NULL CHECK (apply IN ('auto', 'manual')), -- manual: a person applies it on their system
    policy       text        NOT NULL CHECK (policy IN ('automatic', 'ask_me')),
    -- proposed -> approved -> applied -> healed | failed; or declined.
    -- A bandage goes applied -> lifted once the cell is healed.
    state        text        NOT NULL DEFAULT 'proposed'
                 CHECK (state IN ('proposed', 'approved', 'applied', 'healed', 'failed', 'declined', 'lifted')),
    summary      text        NOT NULL,
    before       text        NOT NULL DEFAULT '', -- content (or snippet) the fix was prepared against
    after        text        NOT NULL DEFAULT '', -- new content (auto) or the change to make (manual)
    before_ref   text        NOT NULL DEFAULT '', -- cell content ref before applying (for undo)
    after_ref    text        NOT NULL DEFAULT '', -- cell content ref after applying
    prepared_by  text        NOT NULL,          -- "rules" or "<role>:<model>"
    decided_by   text,                          -- "policy" or "person"
    proof        jsonb,                         -- re-check result
    error        text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz,
    applied_at   timestamptz,
    checked_at   timestamptz,
    UNIQUE (finding_id, kind)
);
CREATE INDEX fixes_run_idx ON fixes (run_id, state);
CREATE INDEX fixes_cell_idx ON fixes (cell_id);
