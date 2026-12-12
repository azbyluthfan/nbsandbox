-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Credentials supplied per run or per session for connections with
-- credential per_run (docs/project/plan-v0.6.md, V4): sealed (AES-GCM, a key derived
-- from connections.gateway.key), kept until the run or session ends.
CREATE TABLE run_credentials (
  subject    TEXT NOT NULL,   -- a run's or a session's ID
  name       TEXT NOT NULL,   -- the space's name for the connection
  sealed     BYTEA NOT NULL,
  expires_at BIGINT NOT NULL, -- 0: not given
  created_at BIGINT NOT NULL,
  PRIMARY KEY (subject, name)
);
CREATE INDEX run_credentials_created ON run_credentials(created_at);
