-- v0.3 swarm core: the queen's versioned broadcast, bee escalations, and
-- the per-run chat with the queen.

-- The queen's instructions to every bee of a run. Bees read the latest
-- version whenever they claim a cell; every report records the version it
-- was made under.
CREATE TABLE broadcasts (
    id          bigserial PRIMARY KEY,
    run_id      bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    version     int         NOT NULL,
    body        jsonb       NOT NULL,              -- goal, rules, priorities, language, escalate_below, ignore
    author      text        NOT NULL,              -- "mission", "queen:<model>" or "person"
    reason      text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, version)
);
ALTER TABLE runs ADD COLUMN broadcast_version int NOT NULL DEFAULT 0;
ALTER TABLE findings ADD COLUMN broadcast_version int NOT NULL DEFAULT 0;

-- "Not sure": a bee hands a report up to a stronger brain instead of
-- guessing (rule tool -> bee model -> queen).
CREATE TABLE escalations (
    id                bigserial PRIMARY KEY,
    run_id            bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    cell_id           bigint      NOT NULL REFERENCES cells (id) ON DELETE CASCADE,
    skill             text        NOT NULL,
    from_brain        text        NOT NULL CHECK (from_brain IN ('rule', 'bee')),
    reason            text        NOT NULL,       -- why the bee was unsure
    finding           jsonb,                      -- the report it was unsure about (none if it could not decide at all)
    state             text        NOT NULL CHECK (state IN ('reported', 'dismissed', 'unresolved')),
    decided_by        text        NOT NULL,       -- "bee:<model>", "queen:<model>" or "rules"
    decision_reason   text        NOT NULL DEFAULT '',
    finding_id        bigint      REFERENCES findings (id) ON DELETE SET NULL,
    broadcast_version int         NOT NULL DEFAULT 0,
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX escalations_run_idx ON escalations (run_id, cell_id);

-- Questions to the queen about a run, and her answers. An answer may carry a
-- proposed broadcast change that a person can send to the swarm.
CREATE TABLE chat_messages (
    id               bigserial PRIMARY KEY,
    run_id           bigint      NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    role             text        NOT NULL CHECK (role IN ('person', 'queen')),
    text             text        NOT NULL,
    cell_id          bigint      REFERENCES cells (id) ON DELETE SET NULL,
    proposal         jsonb,                       -- a broadcast change the queen suggests
    applied_version  int,                         -- the broadcast version it became, once sent
    by               text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chat_messages_run_idx ON chat_messages (run_id, id);
