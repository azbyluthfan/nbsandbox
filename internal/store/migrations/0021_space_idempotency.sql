-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Creating a space with an Idempotency-Key (docs/project/plan-v0.6.md, V2): a
-- retried create returns the space the first one made. A deleted space
-- takes its key with it.
CREATE TABLE space_idempotency (
  owner      TEXT NOT NULL,
  key        TEXT NOT NULL,
  body_hash  TEXT NOT NULL,
  space_id   TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (owner, key)
);
CREATE INDEX space_idempotency_created ON space_idempotency(created_at);
