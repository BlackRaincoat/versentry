# Deployment

Versentry is designed as a **long-running daemon** on the same host as the containers it watches. Mount the Docker socket and persist notification state on a volume.

Back to [README](../README.md) · [Configuration overview](configuration.md)

## Quick deploy (Compose)

```bash
cp docker-compose.example.yml docker-compose.yml
cp config.example.yaml config.yaml
# Edit config.yaml, then set secrets in .env
echo 'VERSENTRY_TELEGRAM_TOKEN=123456:ABC-DEF' >> .env
echo 'VERSENTRY_TELEGRAM_CHAT_ID=123456789' >> .env
echo 'VERSENTRY_TELEGRAM_PROXY=socks5://user:pass@host:1080' >> .env  # optional
docker compose up -d
docker compose logs -f
```

Image: **`blackraincoat/versentry`** on Docker Hub (tags: `latest`, `1.0.0`, …). Alternative: **`ghcr.io/blackraincoat/versentry`**.

To build from source instead of pulling:

```bash
docker compose up -d --build
```

Versentry can live in the **same** `docker-compose.yml` as your other services, or in a separate stack (Portainer). Prefer central opt-out via `exclude_containers` in Versentry config; use `versentry.include` / `versentry.watch` labels on other services when you need per-service overrides from that Compose file — see [Rules](rules.md) and [Container scope](configuration.md#container-scope-opt-out).

## Multi-arch build

```bash
docker buildx build --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=1.0.0 --build-arg COMMIT=$(git rev-parse --short HEAD) \
  -t versentry:local .
```

## Verify the image

Release images (from 1.8.0) on Docker Hub and GHCR are signed with [cosign](https://docs.sigstore.dev/) (keyless, by the GitHub release workflow) and carry an SBOM and build provenance.

Check the signature — it proves the image was built by this repository's release workflow from a version tag:

```bash
cosign verify blackraincoat/versentry:1.8.0 \
  --certificate-identity-regexp '^https://github.com/BlackRaincoat/versentry/\.github/workflows/release\.yml@refs/tags/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Without cosign installed, run it from its official image:

```bash
docker run --rm ghcr.io/sigstore/cosign/cosign:v2.4.1 verify blackraincoat/versentry:1.8.0 \
  --certificate-identity-regexp '^https://github.com/BlackRaincoat/versentry/\.github/workflows/release\.yml@refs/tags/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Success prints `The code-signing certificate was verified using trusted certificate authority certificates` and a JSON whose `Subject` ends in `release.yml@refs/tags/<version>`.

The same works for `ghcr.io/blackraincoat/versentry:1.8.0`. Read the SBOM (packages in the image) and the provenance (how it was built):

```bash
docker buildx imagetools inspect blackraincoat/versentry:1.8.0 --format '{{ json .SBOM }}'
```

```bash
docker buildx imagetools inspect blackraincoat/versentry:1.8.0 --format '{{ json .Provenance }}'
```

The attestations live in the image index as extra `unknown/unknown` entries; `docker pull` ignores them.

## Container layout

| Path | Purpose |
|------|---------|
| `/var/run/docker.sock` | Read running containers (host mount, `:ro` recommended) |
| `/etc/versentry/config.yaml` | Your config (copy from `config.example.yaml`; bind-mount from host, `:ro`) |
| `/etc/versentry/hostname` | Optional: host hostname for notifications (bind mount from `/etc/hostname`) |
| `/data/state.json` | Notification state (path set by image env; internal, not user config) |
| `/data/health` | Daemon liveness stamp (heartbeat + after each successful `run` pass) |

Default image command: `versentry run` (config default `/etc/versentry/config.yaml`).

`restart: unless-stopped` is recommended.

**Invalid config + restart:** if `config.yaml` fails to parse, the process exits before the logger starts. With `restart: unless-stopped` / `always`, Docker restarts it immediately, so `docker logs` may show a batch of identical `Error: parse config: …` lines and no timestamped INFO. That is expected — fix the YAML; it is not Versentry printing the same error multiple times in one run.

## Docker socket security

Access to `docker.sock` is equivalent to root on the host. Run Versentry only on hosts you trust.

## Environment secrets

Typical `.env` / compose `environment`:

| Variable | Purpose |
|----------|---------|
| `VERSENTRY_TELEGRAM_TOKEN` | Telegram bot token |
| `VERSENTRY_TELEGRAM_CHAT_ID` | Telegram chat id |
| `VERSENTRY_TELEGRAM_PROXY` | SOCKS5/HTTP proxy for Telegram only |
| `VERSENTRY_DISCORD_WEBHOOK_URL` | Discord incoming webhook URL |
| `VERSENTRY_WEBHOOK_URL` | Generic webhook endpoint |
| `VERSENTRY_WEBHOOK_AUTHORIZATION` | `Authorization` header for webhook |
| `VERSENTRY_WEBHOOK_PROXY` | Proxy for webhook HTTP client |
| `VERSENTRY_GOTIFY_URL` | Gotify server base URL |
| `VERSENTRY_GOTIFY_TOKEN` | Gotify application token |
| `VERSENTRY_GOTIFY_PROXY` | Proxy for Gotify HTTP client |
| `VERSENTRY_NTFY_URL` | ntfy server base URL |
| `VERSENTRY_NTFY_TOPIC` | ntfy topic |
| `VERSENTRY_NTFY_TOKEN` | Optional ntfy Bearer token |
| `VERSENTRY_NTFY_PROXY` | Proxy for ntfy HTTP client |
| `VERSENTRY_REGISTRY_USERNAME` | Username for configured `oci` registries |
| `VERSENTRY_REGISTRY_TOKEN` | Token/password for configured `oci` registries |
| `VERSENTRY_REGISTRY_PROXY` | Proxy for all registry API traffic |
| `VERSENTRY_INSTANCE_NAME` | Display name in notifications |
| `VERSENTRY_STATE_FILE` | Notification state path (image default: `/data/state.json`) |
| `TZ` | Container timezone (logs); fallback for cron if `timezone` unset in config — [details](configuration.md#tz-vs-timezone) |

Full list: [Configuration — environment variables](configuration.md#environment-variables).

## Timezone

Versentry has two timezone settings — see [Configuration — TZ vs timezone](configuration.md#tz-vs-timezone) for the full table.

| Setting | Where | Purpose |
|---------|-------|---------|
| `TZ` | compose `environment` | Container-wide: **log timestamps**, process local time |
| `timezone` | config YAML | **Cron only** (`schedule`); ignored when using `interval` |

**Typical Docker setup:** always set `TZ` (e.g. `Europe/Paris`). Add `timezone` in config only when you use `schedule`; use the same zone as `TZ` unless you have a reason not to.

```yaml
environment:
  TZ: Europe/Paris
```

## State volume

Mount a volume at `/data` so container restarts do not re-notify every pending update. The image sets `VERSENTRY_STATE_FILE=/data/state.json` — no `state_file` key in config unless you need a custom path.

Upgrading from Versentry versions that used state file `version` 1 resets notification history (format change to per-container keys). A one-time re-notification of pending updates is possible; see [Configuration — notification state](configuration.md#notification-state-versentry-run).

```yaml
volumes:
  - versentry-state:/data
```

See [Configuration — notification state](configuration.md#notification-state-versentry-run).

## Healthcheck

Included in the image: verifies Docker socket reachability (`docker ping`, not a full container list) and a recent daemon liveness stamp (`/data/health` on the state volume). The stamp is refreshed on **startup**, on a **heartbeat** while `versentry run` is up (every 1–15 minutes), and after each successful scheduled pass.

The image defines `HEALTHCHECK` in the Dockerfile — you do not need a `healthcheck:` block in compose unless you want to override timing. The probe is `/usr/local/bin/versentry health` (full binary path). **Docker runs HEALTHCHECK directly; it does not prepend `ENTRYPOINT`**, so the probe must be an absolute executable path plus args, not the bare `health` subcommand.

```yaml
# Optional override (defaults come from the image):
healthcheck:
  test: ["CMD", "/usr/local/bin/versentry", "health"]
  interval: 30s
  timeout: 10s
  retries: 3
  start_period: 60s
```

For a snappier Portainer UI in dev, override `interval` / `start_period` (e.g. `10s` / `10s`).

Stamp behavior: [Configuration — health stamp](configuration.md#health-stamp).

**External alerting:** the HEALTHCHECK only changes the container status. To be alerted when Versentry stops checking (host down, container stopped, Docker socket gone, notifier broken), configure a [heartbeat](configuration.md#heartbeat-external-liveness) to Healthchecks.io or an Uptime Kuma push monitor.

## Signals

<a id="signals"></a>

Start a check without restarting the container:

```bash
docker exec versentry versentry trigger          # scheduled check now (respects state)
```

```bash
docker exec versentry versentry trigger --full   # full check now (like versentry check)
```

`trigger` sends `SIGUSR1` / `SIGUSR2` to the `versentry run` process (PID 1) from inside the container.

**Do not use `docker kill --signal=…`** (versions before 1.8.0 recommended it). Docker records any `docker kill`, whatever the signal, as a **manual stop**: a container with `restart: unless-stopped` is then **not started again** after a reboot or a Docker restart. If you used it, run `docker restart versentry` once to clear that mark.

Bare process:

```bash
kill -USR1 <pid>
kill -USR2 <pid>
```

Signal semantics: [Configuration — signals](configuration.md#signals) · [Commands](commands.md).

## Version

```bash
versentry version
```

Prints build version (also available in the Docker image).
