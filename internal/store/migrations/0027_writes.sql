-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Writes to external sources (docs/project/plan-writes.md). A connection is
-- read-only unless its owner makes it read_write and names what may be
-- written: tables (databases, a JSON list of schema.table) or one path
-- prefix (object storage).
ALTER TABLE connections ADD COLUMN access TEXT NOT NULL DEFAULT 'read' CHECK (access IN ('read', 'read_write'));
ALTER TABLE connections ADD COLUMN write_tables TEXT NOT NULL DEFAULT '[]';
ALTER TABLE connections ADD COLUMN write_prefix TEXT NOT NULL DEFAULT '';

-- What a run wrote, as its fetcher recorded it (refused writes are in the
-- audit log only). Gone with the run.
CREATE TABLE run_writes (
  seq        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  run_id     TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,   -- the space's name for the connection
  type       TEXT NOT NULL,   -- the connection's type
  op         TEXT NOT NULL CHECK (op IN ('append', 'write_file')),
  target     TEXT NOT NULL,   -- schema.table, or the object's path in its bucket or container
  rows       BIGINT NOT NULL,
  bytes      BIGINT NOT NULL, -- Arrow bytes the fetcher received
  written_at BIGINT NOT NULL
);
CREATE INDEX run_writes_run ON run_writes(run_id, seq);
