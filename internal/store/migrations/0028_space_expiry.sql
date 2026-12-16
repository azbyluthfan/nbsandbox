-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Expiring spaces (docs/use/spaces-and-files.md): a space may be deleted
-- once it has gone unused for expires_after. Activity moves expires_at
-- forward; the cleanup pass deletes spaces past it. Existing spaces get no
-- expiry.
ALTER TABLE spaces ADD COLUMN expires_after BIGINT NOT NULL DEFAULT 0; -- milliseconds; 0 = never expires
ALTER TABLE spaces ADD COLUMN expires_at    BIGINT;                    -- Unix ms; NULL when it never expires
-- What the cleanup pass reads: the spaces past their expiry.
CREATE INDEX spaces_expires_at ON spaces(expires_at) WHERE expires_at IS NOT NULL;
