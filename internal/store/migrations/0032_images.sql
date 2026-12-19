-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- Bring your own image (docs/project/plan-images.md): a space's image, a
-- name from the catalog (images.catalog; '' is the runner image, default),
-- and what each worker knows about the catalog's images (JSON: by
-- reference, its ID, manifest, completion index and readiness).
ALTER TABLE spaces ADD COLUMN image TEXT NOT NULL DEFAULT '';
ALTER TABLE workers ADD COLUMN images TEXT NOT NULL DEFAULT '{}';
