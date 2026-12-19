[Docs](../README.md) › [Operate](README.md) › Upgrading

# Upgrading

The commands use the `compose` function from [Operating nbsandbox](README.md). A new runner image is [below](#runner-image).

Each release is tested as an upgrade from the one before it, with sessions open and runs active: data, results, published functions and open sessions survive, as described in step 5 (`make test-upgrade`, also in the weekly run).

1. Read the release notes and [CHANGELOG.md](../../CHANGELOG.md).
2. **Back up first** ([Backup and restore](backup.md)).
3. **Optional: drain**, so no run is interrupted: no queued run starts, running ones finish, and new runs still queue. No interactive session starts either; open ones keep running through the upgrade and are re-attached ([operate/sessions.md](sessions.md)). Wait until `running_runs` is 0. The drain is stored in the database, so it holds across the restart; resume afterwards (step 7). A long drain may set off the queue-backlog alert.
   ```bash
   curl -su root -X PUT "https://$HOST/v1/admin/drain" -H 'Content-Type: application/json' -d '{"draining":true,"reason":"upgrade"}'
   curl -su root "https://$HOST/v1/admin/drain"     # {"draining":true, ..., "queued_runs":3,"running_runs":0}
   ```
4. Check out the new release and update `NBSANDBOX_IMAGE` and `NBSANDBOX_RUNNER_IMAGE` in `deploy/.env`, and, if you set them, `NBSANDBOX_PACKAGES_BUILDER_IMAGE` and `NBSANDBOX_FETCHER_IMAGE`: the builder and the fetcher must come from the same release.
5. Pull and restart:
   ```bash
   sudo docker pull <new nbsandboxd, runner, builder and fetcher images>
   compose up -d --wait
   ```
   - **Database migrations** run automatically at startup, inside a transaction each.
   - **Active runs:** nbsandboxd is stopped gracefully (`shutdown_grace`, 60 s by default). Runs still active after that end as `interrupted`, and queued runs stay queued and start after the upgrade.
   - **A new runner image** applies to runs started after the restart. Runs never switch images half-way.
6. If the new nbsandboxd reports `runner_image` as not ready, the runner image's status format isn't supported by this nbsandboxd. Use the runner image from the same release.
7. **If you drained, resume:** `curl -su root -X PUT "https://$HOST/v1/admin/drain" -H 'Content-Type: application/json' -d '{"draining":false}'`. The queued runs start.

## Runner image

The runner image is the only environment notebooks run in. It is rebuilt monthly for security updates (Renovate opens the update):
- **patch:** rebuild only;
- **minor:** packages added;
- **major:** status format or Python major version.

To add packages for every space of your deployment (for one space's own, see [use/packages.md](../use/packages.md)):
1. Edit `runner-image/requirements.in`.
2. Lock it with `make runner-lock`, which pins exact versions with hashes.
3. Build with `make runner-image RUNNER_IMAGE=nbsandbox-runner:custom BUILDER_IMAGE=nbsandbox-runner-builder:custom`. This also writes the package manifest label nbsandboxd needs, and builds the matching builder image. With custom packages on, set `packages.builder_image` to it: package sets must be built against the runner's exact packages.
4. Check with `make runner-test RUNNER_IMAGE=nbsandbox-runner:custom`.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · **Upgrading** · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
