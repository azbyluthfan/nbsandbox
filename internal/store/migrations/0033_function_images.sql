-- Copyright 2026 The nbsandbox Authors
-- SPDX-License-Identifier: Apache-2.0

-- A published function version keeps its image (docs/project/plan-images.md,
-- I2): the space's image name when it was published ('' default) and that
-- image's reference, pinned by digest ('' for default: its calls follow the
-- runner image).
ALTER TABLE function_versions ADD COLUMN image TEXT NOT NULL DEFAULT '';
ALTER TABLE function_versions ADD COLUMN image_ref TEXT NOT NULL DEFAULT '';
