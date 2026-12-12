-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Run sizes (docs/project/plan-v0.6.md, V9): the size a run was submitted with, from
-- limits.sizes ("" for a run before sizes, or without any).
ALTER TABLE runs ADD COLUMN size TEXT NOT NULL DEFAULT '';
