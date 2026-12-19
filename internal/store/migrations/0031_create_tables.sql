-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Creating tables (docs/project/plan-writes.md, "Creating tables"). A
-- writable database connection may name the schemas runs may create tables
-- in (a JSON list of exact schema names); a table in one is also writable
-- as if listed in write_tables.
ALTER TABLE connections ADD COLUMN create_schemas TEXT NOT NULL DEFAULT '[]';

-- A run's writes: create_table too, and whether it created the table (NULL
-- for the other ops); a table already there as asked is false.
ALTER TABLE run_writes DROP CONSTRAINT run_writes_op_check;
ALTER TABLE run_writes ADD CONSTRAINT run_writes_op_check CHECK (op IN ('append', 'upsert', 'write_file', 'create_table'));
ALTER TABLE run_writes ADD COLUMN created BOOLEAN;
