-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- A session's resource use over its life (docs/project/plan-v0.6.md, V8), sampled by
-- its worker like a run's, and kept with its record.
CREATE TABLE session_samples (
  session_id     TEXT    NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  at             BIGINT  NOT NULL, -- unix ms
  memory_bytes   BIGINT  NOT NULL, -- working set
  cpu_millicores INTEGER NOT NULL, -- CPU used since the previous sample, per second
  written_bytes  BIGINT,           -- written to disk since it started; NULL: the backend can't say
  PRIMARY KEY (session_id, at)
);
-- Ended sessions, listed in the order they ended (a backend collects each once).
CREATE INDEX sessions_ended_in_space ON sessions(space_id, ended_at, id) WHERE status = 'ended';
