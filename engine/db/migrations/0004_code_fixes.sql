-- Phase 6: code fixes. A fix to a repository is applied as a new branch
-- ("branch"), never on the checked-out one. Its change (files, the proof
-- test, the diff, test results, branch and commit) is kept in "change".

ALTER TABLE fixes DROP CONSTRAINT fixes_apply_check;
ALTER TABLE fixes ADD CONSTRAINT fixes_apply_check CHECK (apply IN ('auto', 'manual', 'branch'));
ALTER TABLE fixes ADD COLUMN change jsonb;
