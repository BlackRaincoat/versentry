# Commands

Back to [README](../README.md) · [Configuration overview](configuration.md)

## Subcommands

| Command | Description |
|---------|-------------|
| `versentry check` | One stateless pass over running containers, then exit (always reports all updates) |
| `versentry run` | Periodic checks until SIGINT/SIGTERM (suppresses repeat notifications via state file) |
| `versentry links` | Print notification URLs for monitored containers (no registry calls, no notify/state) |
| `versentry notify-test` | Send a sample notification (one semver + one digest update) through every configured notifier; no Docker/registry calls, no state |
| `versentry trigger` | Ask the running `versentry run` for a check now: `docker exec versentry versentry trigger` (scheduled, `SIGUSR1`) or `… trigger --full` (`SIGUSR2`). Refuses to signal anything but `versentry run` |
| `versentry health` | Liveness probe: Docker provider + fresh run-pass stamp (for Docker HEALTHCHECK) |
| `versentry version` | Print build version |

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `-c`, `--config` | `/etc/versentry/config.yaml` | Path to config file |
| `--log-level` | (from config, else `info`) | `debug`, `info`, `warn`, `error` — overrides `log_level` in config |

```bash
# Inside the container (default path is already mounted):
docker exec versentry versentry check
docker exec versentry versentry links
docker exec versentry versentry notify-test
docker exec versentry versentry health

# Local binary / custom path:
./versentry check -c ./config.yaml --log-level debug
./versentry run -c /path/to/config.yaml
./versentry version
```

## `links`

Prints a table of notification URLs for **monitored** containers (same opt-out as checks: `exclude_containers` / `versentry.watch=false`). Uses local data only — Docker list + image/container labels + rules — **no registry API**, no notifications, no state writes.

Useful to verify Hub / GitHub / GHCR links after changing `track: digest` or rules. How URLs are chosen (and when they are empty or point at a wrapper repo): [Notifications — Notification URLs](notifications.md#notification-urls).

```bash
docker exec versentry versentry links
```

Columns: `CONTAINER`, `IMAGE:TAG`, `MODE`, `URL` (`(no url)` when empty). Table on stdout; logs on stderr.

`MODE` values:

| Value | Meaning |
|-------|---------|
| `semver` | Tag parses as Masterminds semver; version comparison |
| `semver(floating)` | Semver, and the current tag is a bare major (`16`, `7-alpine`): newer versions are reported, rebuilds of this tag are not — see [Rules — floating tags](rules.md#floating-tags-on-the-semver-path) |
| `numeric` | Strict dotted numeric only (`v0.63.1.3`); segment comparison when semver rejects the tag |
| `digest(rule)` | Explicit `track: digest` (config or label) |
| `digest(auto)` | Neither semver nor strict numeric — digest fallback (rebuild of the **same** tag only) |
| `error` | Unusable ref (parse failure, digest-only `name@sha256:…`, or bare `sha256:<digest>` with no image name) |

One-time WARN on check/run/links when `digest(auto)` is used (except tag `latest`), and when an `include` rule is ignored under digest tracking — see [Rules](rules.md#digest-diagnostics).

## `notify-test`

Sends one synthetic batch through **every** notifier in the config, so you can check tokens, chat IDs, proxies, and templates without waiting for a real update:

| Container | Change | URL |
|-----------|--------|-----|
| `versentry-test-semver` | `1.4.0 → 1.5.0` (`ghcr.io/blackraincoat/versentry`) | GitHub releases (from the OCI `source` label) |
| `versentry-test-digest` | `digest changed: sha256:111111111111… → sha256:222222222222…` (`nginx:latest`) | Docker Hub tag page |

Two items, so digest-mode templates render the multi-update header (`{{.Count}}`). `instance_name` is resolved as usual. No Docker socket or registry access, no state file read or written — safe to run next to a live `versentry run`.

Exit code is non-zero when no notifier is configured or **any** notifier fails; the others are still tried and each result is logged (`notifier delivered` / `notifier failed`).

```bash
docker exec versentry versentry notify-test
./versentry notify-test -c ./config.yaml --log-level debug
```

## `check` vs `run`

| | `versentry check` | `versentry run` |
|---|-------------------|-----------------|
| Duration | Single pass, exit | Daemon until stopped |
| State read | Never | Yes (scheduled passes) |
| State write | Never | Yes (per notifier, after each successful delivery) |
| Notifications | All updates found | Only updates not already notified (scheduled) |
| Scheduling | N/A | `interval` or cron `schedule`; **initial check when state file is missing**, then tick/slot |

### Pass modes inside `run`

| Trigger | Reads state | Writes state | Notifies |
|---------|-------------|--------------|----------|
| Scheduled tick / SIGUSR1 | yes | yes (after delivery) | new updates only |
| Container start / restart (no state file) | yes | yes (after delivery) | new updates only |
| Container start / restart (state exists) | — | — | **no check** until next tick/slot |
| SIGUSR2 force-check | no | no | all updates (like `check`) |

State key and pruning: [Configuration — notification state](configuration.md#notification-state-versentry-run).

## Signals (`versentry run`)

| Signal | Behavior |
|--------|----------|
| `SIGUSR1` | Run a scheduled check **now** (with state suppress + state write) |
| `SIGUSR2` | Force a full check **now** (like `versentry check` — no state read/write) |
| `SIGINT` / `SIGTERM` | Stop the daemon (clean exit 0; logged as shutdown, not an error) |

If a signal arrives while a check is already running, one follow-up check is queued (`SIGUSR2` overrides a queued `SIGUSR1`). No parallel checks.

### Interval vs cron after a check

With **`interval`**, the ticker resets after a scheduled tick, the initial check (no state file), or **SIGUSR1** — the next automatic run is one full `interval` after that check **finishes**. **SIGUSR2** does not reset the ticker (ad-hoc full check must not push back the regular schedule).

With **`schedule`** (cron), wall-clock slots are unchanged; none of the signals shift the cron expression.

In Docker send signals with `docker exec versentry versentry trigger [--full]`, not `docker kill` — see [Deployment — signals](deployment.md#signals).

## What it does and does not do

| | |
|---|---|
| **Does** | Lists running containers → compares image tags/digests against registries → notifies |
| **Does not** | Auto-update, auto-restart, or write to the Docker daemon beyond read-only inspect |

Detection pipeline: [Configuration — how checks work](configuration.md#how-checks-work).
