-- Phase 1 data model: missions, hives, runs, cells, findings, cost tracking.

-- Mission definitions loaded from missions/*.yaml (the files are the source of truth).
CREATE TABLE missions (
    name        text PRIMARY KEY,
    definition  jsonb       NOT NULL,
    checksum    text        NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- The thing being worked on: a website, a catalog, a repo, a sheet.
CREATE TABLE hives (
    id          bigserial PRIMARY KEY,
    kind        text        NOT NULL,              -- list, website, sheet, store, repo
    key         text        NOT NULL,              -- source identity, e.g. a URL
    name        text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, key)
);

-- One execution of a mission against a hive.
CREATE TABLE runs (
    id               bigserial PRIMARY KEY,
    hive_id          bigint      NOT NULL REFERENCES hives (id),
    mission_name     text        NOT NULL,
    mission          jsonb       NOT NULL,         -- snapshot of the definition used
    state            text        NOT NULL DEFAULT 'queued'
                     CHECK (state IN ('queued', 'mapping', 'scanning', 'verifying', 'completed', 'failed')),
    budget_usd       numeric(12, 6) NOT NULL DEFAULT 0,   -- 0 = no limit
    cost_usd         numeric(12, 6) NOT NULL DEFAULT 0,   -- LLM spend so far
    budget_exhausted boolean     NOT NULL DEFAULT false,  -- queen fell back to rules
    error            text,
    created_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    finished_at      timestamptz
);
CREATE INDEX runs_created_idx ON runs (created_at DESC);

-- One small unit of work: a page, a product, a file, a row.
-- pending -> scanning -> clean | suspected | error; after verification suspected -> issue | clean.
CREATE TABLE cells (
    id          bigserial PRIMARY KEY,
    run_id      bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    key         text        NOT NULL,              -- stable identity within the hive (URL, SKU, path)
    type        text        NOT NULL,
    ref         text        NOT NULL DEFAULT '',   -- storage key of the cell's content
    context     jsonb       NOT NULL DEFAULT '{}',
    demand      double precision NOT NULL DEFAULT 0, -- higher = claimed first
    state       text        NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending', 'scanning', 'clean', 'suspected', 'issue', 'error')),
    claimed_by  text,
    claimed_at  timestamptz,
    attempts    int         NOT NULL DEFAULT 0,
    error       text,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, key)
);
-- Bees claim the highest-demand pending cell with FOR UPDATE SKIP LOCKED.
CREATE INDEX cells_claim_idx ON cells (run_id, demand DESC, id) WHERE state = 'pending';
CREATE INDEX cells_run_state_idx ON cells (run_id, state);

-- What a bee reported. The queen moves it from suspected to confirmed, rejected or merged.
CREATE TABLE findings (
    id             bigserial PRIMARY KEY,
    run_id         bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    cell_id        bigint      NOT NULL REFERENCES cells (id) ON DELETE CASCADE,
    skill          text        NOT NULL,
    severity       text        NOT NULL CHECK (severity IN ('info', 'low', 'medium', 'high', 'critical')),
    title          text        NOT NULL,
    evidence       jsonb       NOT NULL DEFAULT '[]',
    suggested_fix  text        NOT NULL DEFAULT '',
    confidence     double precision NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    state          text        NOT NULL DEFAULT 'suspected'
                   CHECK (state IN ('suspected', 'confirmed', 'rejected', 'merged')),
    merged_into    bigint      REFERENCES findings (id),
    verdict_reason text,
    verified_by    text,                           -- "rules" or "queen:<model>"
    created_at     timestamptz NOT NULL DEFAULT now(),
    verified_at    timestamptz
);
CREATE INDEX findings_run_state_idx ON findings (run_id, state);
CREATE INDEX findings_cell_idx ON findings (cell_id);

-- Every skill execution, for compute cost and debugging.
CREATE TABLE skill_runs (
    id             bigserial PRIMARY KEY,
    run_id         bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    cell_id        bigint      NOT NULL REFERENCES cells (id) ON DELETE CASCADE,
    skill          text        NOT NULL,
    bee            text        NOT NULL,
    status         text        NOT NULL CHECK (status IN ('ok', 'error', 'timeout')),
    duration_ms    bigint      NOT NULL,
    findings_count int         NOT NULL DEFAULT 0,
    error          text,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX skill_runs_run_idx ON skill_runs (run_id);

-- Every LLM call, for token cost per run, per mission, per customer.
CREATE TABLE llm_calls (
    id                 bigserial PRIMARY KEY,
    run_id             bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    role               text        NOT NULL,       -- queen | bee
    purpose            text        NOT NULL,       -- verify, map, skill:<name>
    model              text        NOT NULL,
    input_tokens       bigint      NOT NULL DEFAULT 0,
    output_tokens      bigint      NOT NULL DEFAULT 0,
    cache_read_tokens  bigint      NOT NULL DEFAULT 0,
    cache_write_tokens bigint      NOT NULL DEFAULT 0,
    cost_usd           numeric(12, 6) NOT NULL DEFAULT 0,
    duration_ms        bigint      NOT NULL DEFAULT 0,
    error              text,
    created_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_calls_run_idx ON llm_calls (run_id);
