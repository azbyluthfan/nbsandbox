-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Keyed appends and upserts (docs/project/plan-writes.md, "Upserts"). A
-- writable database connection may also name the tables runs may upsert
-- into (a JSON list of schema.table, each one of its write_tables): an
-- upsert updates rows, which appending never does.
ALTER TABLE connections ADD COLUMN upsert_tables TEXT NOT NULL DEFAULT '[]';

-- A run's writes: upserts too, the key a keyed append or an upsert went by
-- (a JSON list of columns; '' without one), and the rows it inserted,
-- updated and skipped (NULL where the database doesn't tell them apart, and
-- for files).
ALTER TABLE run_writes DROP CONSTRAINT run_writes_op_check;
ALTER TABLE run_writes ADD CONSTRAINT run_writes_op_check CHECK (op IN ('append', 'upsert', 'write_file'));
ALTER TABLE run_writes ADD COLUMN key_columns TEXT NOT NULL DEFAULT '';
ALTER TABLE run_writes ADD COLUMN inserted BIGINT;
ALTER TABLE run_writes ADD COLUMN updated BIGINT;
ALTER TABLE run_writes ADD COLUMN skipped BIGINT;
