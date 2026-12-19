-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Groups in shared spaces (docs/project/plan-shared-spaces.md#groups). A
-- space's grants (space_members) may name a group principal,
-- group:<provider>:<name>, as well as a caller. Each caller's groups as last
-- seen on an authenticated request: checks made without a request (a
-- schedule's fire, a run's write) use them while seen_at is within
-- auth.groups_max_age.
CREATE TABLE caller_groups (
  caller  TEXT PRIMARY KEY,
  groups  TEXT NOT NULL,   -- a JSON list of group principals, sorted
  seen_at BIGINT NOT NULL  -- unix ms
);
