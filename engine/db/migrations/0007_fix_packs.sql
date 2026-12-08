-- v0.6 Phase 2: fix packs. A website fix carries what the owner needs to
-- apply it on any site: ready-to-paste HTML, files to download (stored under
-- fixpacks/run_<run>/finding_<finding>/<name>), Apache and Nginx rules, and a
-- drafted message to the host.
ALTER TABLE fixes ADD COLUMN pack jsonb;
