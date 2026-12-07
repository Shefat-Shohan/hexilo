-- Phase 3: a run's log lines, so the live view (and run history) can show
-- what happened before the browser connected.
CREATE TABLE run_log (
    id         bigserial   PRIMARY KEY,
    run_id     bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    level      text        NOT NULL CHECK (level IN ('info', 'warn', 'error')),
    msg        text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX run_log_run_idx ON run_log (run_id, id);
