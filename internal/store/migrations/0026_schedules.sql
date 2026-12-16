-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Scheduled runs (docs/project/plan-scheduled-runs.md, S7): a space's
-- schedules, the times each fired and what happened, and the runs they
-- started.
CREATE TABLE schedules (
  id              TEXT PRIMARY KEY,
  space_id        TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  creator         TEXT NOT NULL,              -- the caller ID its runs act as
  -- The target: a notebook's path, or a function's name and version (0:
  -- the latest at each fire). Exactly one of notebook and function is set.
  notebook        TEXT NOT NULL DEFAULT '',
  function        TEXT NOT NULL DEFAULT '',
  version         INTEGER NOT NULL DEFAULT 0,
  parameters_json TEXT NOT NULL DEFAULT '{}',
  environment     TEXT NOT NULL DEFAULT '',   -- '' = the space's default
  size            TEXT NOT NULL DEFAULT '',   -- '' = the default size
  cron            TEXT NOT NULL,              -- five fields
  time_zone       TEXT NOT NULL DEFAULT 'UTC',
  paused          BOOLEAN NOT NULL DEFAULT false,
  paused_by       TEXT NOT NULL DEFAULT '',   -- a caller ID, or 'nbsandbox' when nbsandbox paused it
  paused_reason   TEXT NOT NULL DEFAULT '',
  paused_at       BIGINT,
  next_fire_at    BIGINT NOT NULL,            -- the next fire time (Unix ms)
  created_at      BIGINT NOT NULL,
  updated_at      BIGINT NOT NULL,
  UNIQUE (space_id, name),
  CHECK ((notebook = '') <> (function = ''))
);
-- What the scheduler reads every poll: the schedules that are on, by when
-- they fire next.
CREATE INDEX schedules_due ON schedules(next_fire_at) WHERE NOT paused;
CREATE INDEX schedules_creator ON schedules(creator);

-- One row per fire time: pending until a run was started for it (or it was
-- skipped or refused). attempt_at is when a node may next take a pending
-- fire (its holder's claim, or a waiting fire's next try); wait_until how
-- long a notebook fire may wait for the space's write slot.
CREATE TABLE schedule_fires (
  schedule_id TEXT   NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
  fire_time   BIGINT NOT NULL,
  manual      BOOLEAN NOT NULL DEFAULT false, -- fired now (POST …/fire), not by the clock
  fired_by    TEXT NOT NULL DEFAULT '',       -- who fired it now
  outcome     TEXT NOT NULL CHECK (outcome IN ('pending', 'started', 'skipped', 'refused')),
  reason      TEXT NOT NULL DEFAULT '',
  run_id      TEXT NOT NULL DEFAULT '',
  attempts    INTEGER NOT NULL DEFAULT 0,
  attempt_at  BIGINT NOT NULL DEFAULT 0,
  wait_until  BIGINT NOT NULL DEFAULT 0,
  created_at  BIGINT NOT NULL,
  decided_at  BIGINT,
  PRIMARY KEY (schedule_id, fire_time)
);
CREATE INDEX schedule_fires_pending ON schedule_fires(attempt_at) WHERE outcome = 'pending';
CREATE INDEX schedule_fires_decided ON schedule_fires(decided_at) WHERE outcome <> 'pending';

-- The runs a schedule started, and the fire time each was for (NULL for
-- other runs). Not a foreign key: deleting a schedule keeps its runs.
ALTER TABLE runs ADD COLUMN schedule_id TEXT;
ALTER TABLE runs ADD COLUMN fire_time BIGINT;
CREATE INDEX runs_schedule ON runs(schedule_id, created_at) WHERE schedule_id IS NOT NULL;
