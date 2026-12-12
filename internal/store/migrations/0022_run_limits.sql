-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Run limits (docs/project/plan-v0.6.md, V3): counting a creator's active runs and
-- a caller's active function calls when a run is submitted.
CREATE INDEX runs_active_space ON runs(space_id) WHERE function = '' AND status IN ('queued', 'running');
CREATE INDEX runs_active_calls ON runs(owner) WHERE function <> '' AND status IN ('queued', 'running');
