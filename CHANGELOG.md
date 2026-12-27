# Changelog

All notable changes to Versentry are documented here.

Format follows [Keep a Changelog](https://keepachangelog.com/). Versioning follows [SemVer](https://semver.org/).

## [Unreleased]

## [1.9.0] - 2026-12-28

### Added

- `version_from` (`rules[]` and the label `versentry.version_from`): where an image without a usable version label keeps its version, `env:NAME` or `label:KEY` (e.g. `env:MONGO_VERSION`, `env:NGINX_VERSION`). Digest updates of such images then show versions instead of digests, and `ignore_rebuilds` can tell a rebuild from a release. No extra registry requests.
- `message_thread_id` for the Telegram notifier: send to a topic of a group with topics.

### Changed

- `min_age` now also delays images without a build timestamp. Some reproducible builds (distroless, some ko and nix images) set `created` to 1970 (or a bogus future date), and such images used to be notified at once. Their age is now counted from the first scheduled check that found the update, kept in the state file (`first_seen`, the file stays version 2) so a restart does not reset it. After upgrading, updates of such images that were not notified yet wait `min_age` once; already notified ones are not re-sent. `versentry check` and `SIGUSR2` never start the count.

### Fixed

- Telegram: a digest over Telegram's 4096-character limit (roughly 35–50 updates with the default templates) was sent as one message, which Telegram rejects, so none of the updates arrived and every next check failed the same way. Long digests are now split between updates into several messages.
- ntfy: the same for digests over ntfy's 4096-byte message limit. Such a digest arrived as a file attachment. Servers without attachments (and any server when the request was over 8 KB) rejected it, so none of the updates arrived.
- `min_age`: an image releasing more than 5 versions within `min_age` (e.g. daily releases with `min_age: 7d`) could stay `pending` forever, because every check looked only at the same 5 newest versions. Versions known to be too young are now remembered between checks, so the next checks reach the older ones. This also stops repeating the same Docker Hub pulls for pending containers.
- `ignore_rebuilds`: a new release could be silently skipped as a rebuild when the image inherits its version label from the base image (`mongo:latest` and `rabbitmq:latest` carry Ubuntu's `26.04` on every release). A version label contradicted by the image manifest's own version annotation is no longer used, neither for `ignore_rebuilds` nor in the notification text.

## [1.8.1] - 2026-12-13

### Changed

- Docs: verify the image signature without installing cosign, via its official container (`docker run --rm ghcr.io/sigstore/cosign/cosign:v2.4.1 verify …`).

### Security

- Update `golang.org/x/net` to v0.64.0 and build images with Go 1.27.5 for [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) (excessive CPU in `httputil.ReverseProxy` with many trailers). Versentry does not run a reverse proxy; govulncheck reached the HTTP/2 client code the fix touches.

## [1.8.0] - 2026-11-29

### Added

- `versentry trigger [--full]`: start a check in the running `versentry run` from inside its container — `docker exec versentry versentry trigger`. Replaces `docker kill --signal=SIGUSR1/SIGUSR2` in the docs.
- Release images are signed with cosign (keyless, GitHub release workflow) and carry an SBOM and build provenance (`provenance: mode=max`). How to verify: [Deployment — Verify the image](docs/deployment.md#verify-the-image).
- `headers` for the ntfy notifier, as for webhook — e.g. for an auth proxy in front of ntfy (Cloudflare Access). Values may use `${ENV_VAR}` and are never logged. `Content-Type` cannot be overridden; `Authorization` only without `token`.
- A major tag update also names the newest tag still in the running major: `16.4 → 18.1 (major), in 16.x: 16.6`, so patches in your line are not hidden behind a new major. Same `include` / `exclude` and `min_age` as the main update; a new tag in the line is a new notification. Templates: `{{.SameMajorTag}}`; webhook JSON: `same_major_tag`. Semver tags only; not for bare major tags (`postgres:16`).

### Fixed

- After a reboot or a Docker restart, a Versentry container with `restart: unless-stopped` stayed stopped if checks had ever been started with `docker kill --signal=SIGUSR1/SIGUSR2`, as the docs recommended since 1.0: Docker records any `docker kill` as a manual stop. The docs now use `versentry trigger` via `docker exec`; if you used `docker kill`, run `docker restart versentry` once (recreating the container to upgrade, e.g. `docker compose up -d` after a pull, clears the mark too). The image also sets `STOPSIGNAL SIGTERM`, so a `docker kill` with another signal no longer disables the restart policy for the container's next exit.
- A setting written beside `type` instead of under `config:` (e.g. `- type: ntfy` then `url:`) was dropped silently, so the error read `url is required`. Such keys in `notifiers`, `registries` and `provider` entries now log a startup WARN naming the entry and the keys; they are still ignored, so an existing config keeps starting.
- Dependencies: OpenTelemetry (pulled in by the Docker client) updated to 1.47.0 for GO-2026-6974 (attribute length limit bypass in the tracing SDK). Versentry does not export traces; govulncheck flagged the reachable code path.

## [1.7.0] - 2026-11-23

### Added

- `ignore_rebuilds` (global, `rules[]`, label `versentry.ignore_rebuilds`): with digest tracking, a new image whose `org.opencontainers.image.version` equals the running one's is not reported — a rebuild without a release. Images without the label are reported as before. One lookup (a Docker Hub pull) per moved tag, at most 5 per check, remembered while the tag points to that image.
- Digest updates whose versions are both semver get a `bump` (`major` / `minor` / `patch`, also in webhook JSON and `{{.Bump}}`) like tag updates, and a new major is marked: `2.9.1 → 3.0.0 (major)`.

### Changed

- `update pending` (min_age) also says when the update becomes available: `reason="1.4.3 is 1d4h old, min_age 3d, eligible 2026-11-22 09:15"`.
- Outbound requests identify as Versentry: `User-Agent: versentry/<version>` for notifiers and heartbeat, `versentry/<version> go-containerregistry/<version>` for registries (previously the Go and library defaults). No host or instance name is included.

### Fixed

- Digest tracking no longer reports an update when a multi-arch tag moved only because the publisher rebuilt another architecture or attached an attestation. When the index digest changes, the layers of the running image are compared with this platform's image in the registry; identical layers are not an update. The lookup is one Docker Hub pull, capped at 5 per check and remembered while the tag points to that image; if it fails, the change is reported as before. A configuration-only change (labels, command) on identical layers is no longer reported.
- A container whose image was pulled again without recreating it (`docker pull` / `docker compose pull` without `up -d`) is checked again. Docker then lists it by image ID instead of the image name, and Versentry skipped it silently — no notifications or reminders for exactly the container still running the old image. The image name is now taken from the container's configuration. A container really started by image ID is still skipped.
- Log values containing invisible or control characters (bidirectional overrides such as U+202E, zero-width characters, DEL, C1 controls) are now quoted and escaped, so a container or label value cannot reverse or hide part of a log line. Printable non-ASCII text (e.g. Cyrillic) stays unquoted.

## [1.6.1] - 2026-11-20

### Security

- Update `github.com/klauspost/compress` to v1.20.2 ([GO-2026-6865](https://pkg.go.dev/vuln/GO-2026-6865): panic on malformed zstd frames), a dependency of `go-containerregistry`. Versentry reads only manifests and config blobs, not image layers, but the vulnerable code is linked into the binary.
- Update `golang.org/x/net` to v0.62.0 (GO-2026-6603, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6617, GO-2026-6860, GO-2026-6866). govulncheck found no path from Versentry's code to them.
- Images are built with Go 1.27 (latest patch at build time) instead of 1.25, which no longer receives security fixes. Building from source now needs Go 1.26 or newer.

## [1.6.0] - 2026-11-20

### Added

- Digest updates show versions instead of hashes when the image carries the OCI `org.opencontainers.image.version` label: `2.3.1 → 2.4.0 (built 3 days ago)`, `2.3.1 rebuilt`. The new version and build time are read from the new image in the registry — free with `min_age`, otherwise one request (a Docker Hub pull) per update actually sent, at most 5 per check. Templates: `{{.CurrentVersion}}`, `{{.LatestVersion}}`, `{{.Built}}`; webhook JSON: `current_version`, `latest_version`, `latest_created`. Tag updates also show the build time when `min_age` already looked it up. Images without the label show digests as before.
- `heartbeat` (`versentry run`): ping an external dead-man's-switch (Healthchecks.io, Uptime Kuma push monitor, …) after each scheduled check — `url` on success, optional `fail_url` when the check could not run or any notifier failed — with a one-line summary as the POST body. A ping that times out or hits a network or 5xx error is retried once. Env: `VERSENTRY_HEARTBEAT_URL`, `VERSENTRY_HEARTBEAT_FAIL_URL`.
- `jitter` (`versentry run`): delay each scheduled check by a random time in `[0, jitter)` so hosts on the same schedule do not query registries at once. The initial check and `SIGUSR1` / `SIGUSR2` are not delayed; `SIGUSR1` cancels a pending delayed check. With `interval`, `jitter` must be shorter than `interval`.
- `exclude` in `rules[]` and label `versentry.exclude`: drop registry tags matching a regex from the candidates (after `include`, if both are set) — e.g. `-(rc|beta)` or a major line you are not ready for. The running tag is not filtered; nothing left → container skipped; ignored with a WARN under digest tracking.

### Fixed

- `min_age`: an image whose build timestamp is more than a day in the future (broken build clock) is treated as of unknown age and no longer stays pending until that date. Up to a day ahead still counts as brand new.
- Digest tracking compares the local image against the digest recorded for the **same registry**. An image pulled from more than one registry under the same path (e.g. `docker.io/acme/app` and `ghcr.io/acme/app`) could be compared with the other registry's digest, giving a false update or a missed one. A container whose image has no digest from its own registry (pulled elsewhere and re-tagged) is now skipped as "no local digest".
- Notifier error logs no longer double-escape the endpoint: `error="request: Post https://ntfy.sh: …"` instead of `error="request: Post \"https://ntfy.sh\": …"`.
- `versentry run` start line logs only the active trigger: `schedule=…` with cron, `interval=…` otherwise. It used to print `interval` even under `schedule`, where it is ignored.

## [1.5.0] - 2026-10-05

### Added

- `apprise` notifier: send through your own [Apprise API](https://github.com/caronc/apprise-api) server to email, Slack, Pushover, Matrix, Teams and 100+ other services. Stateful (`key` + optional `tag`) or stateless (`urls`), optional Basic Auth, markdown templates like ntfy/Gotify, message type `warning` for major bumps and reminders. An apprise-api `424` (some destinations failed) counts as delivered with a WARN, so working destinations are not re-sent duplicates every pass. Env: `VERSENTRY_APPRISE_*`.
- `min_age` (global and per `rules[]` entry, `0` = off): notify only when the new image is at least that old in the registry (`created` of the config blob). Semver/numeric fall back to the newest newer version that is old enough (up to 5 lookups per container per pass); otherwise the container is **pending** — no notification, no state write, re-checked next pass (INFO `update pending`, `pending=N` in `check complete`). Unknown build time (zeroed `created`) is not delayed. Each lookup costs one Docker Hub pull and runs only for found updates.
- `remind_after` (`versentry run`): re-send a still-pending update once its last notification is at least that old, marked ` (reminder)` in the change text (`{{.Reminder}}` in templates, `"reminder": true` in webhook JSON). Off by default (notify once). Uses the existing `notified_at` in the state file; enabling it sends one round of reminders for updates already older than the window.
- `watch_by_default: false` (opt-in): check only containers named in the new `watch_containers` list or labeled `versentry.watch=true`; everything else, including newly started containers, is ignored. Exclusion (`exclude_containers`, `versentry.watch=false`) still wins; a name in both lists is a config error. Default `true` keeps today's opt-out behavior (`watch_containers` is then ignored with a WARN).
- Labels `versentry.track=auto` (cancel a config `track: digest` for one container) and `versentry.min_age` (`3d`, `0` = off) — every per-image rule field can now be overridden per container.
- Config durations accept a day count: `3d`, `1d12h`.
- Floating-tag hint: containers on a moving semver tag (`postgres:16`, `redis:7-alpine`, `nginx:1.27`) get a one-time INFO when the registry has more specific tags for that line (`line_tag=16.10`) — semver reports newer versions but not rebuilds of the running tag; use `track: digest` for rebuild alerts. `versentry links` shows MODE `semver(floating)` for bare-major tags. Detection and state are unchanged.
- `versentry notify-test`: sends a sample batch (one semver update with a GitHub releases link, one digest update) through every configured notifier to verify credentials and templates. No Docker/registry calls, no state; exits non-zero if any notifier fails.

### Changed

- **Notification state is tracked per notifier.** If one notifier fails (expired webhook, dead token), only that notifier gets the update again on the next scheduled pass; notifiers that already delivered it are no longer sent a duplicate every pass until the broken one is fixed. Reminders are timed per notifier. Existing state counts as delivered to all notifiers (nothing is re-sent on upgrade; file version unchanged, still readable by 1.4.x). A notifier added later receives the currently pending updates once. Notifiers get an ID — `type`, then `type#2`, … — or an explicit optional `name:`, used in logs and state.
- **Rule precedence:** a config `rules[]` entry is now the base for an image and a container's `versentry.include` / `versentry.track` labels **override it field by field** for that container (other fields, e.g. `min_age`, are inherited). Previously a config rule replaced labels wholesale and they were silently ignored. **Migration:** only affects containers that have both a config rule for their image and such labels — those labels now take effect; a one-time INFO `container labels override config rule` lists them. If a label switches detection (semver ↔ digest), that container may be notified once.
- `versentry.*` labels baked into an image by its publisher (Dockerfile `LABEL`) are ignored; only labels set on the container (Compose / `docker run`) count, so a third-party image cannot override central rules or opt itself in under `watch_by_default: false`.
- Digest-mode checks (`latest`, other floating names, `track: digest`) resolve the tag digest with `HEAD` instead of `GET` on `/manifests/`. Docker Hub counts manifest `GET` as a pull against the anonymous per-IP rate limit shared with the host's own `docker pull`; `HEAD` is not counted. Same `Accept` list, so the compared digest (index for multi-arch) is unchanged — no re-notification. Falls back to `GET` only when a registry answers `HEAD` with 400/405/501 or without `Docker-Content-Digest` / `Content-Type` / `Content-Length` (DEBUG `tag_digest head fallback`); 404/401/403/429, timeouts and cancel do not fall back. Semver/numeric paths (`tags/list`) are unaffected.

### Security

- Notifier network errors (dial, TLS, timeout) no longer log the full request URL. Go's `*url.Error` prints the whole URL, so the Discord webhook token (`/api/webhooks/<id>/<token>`) and secrets in generic `webhook` paths or queries (`/services/…`, `?token=`) leaked into `notify failed`, the retry `attempt failed, retrying` WARN, and `notifier failed`. The shared HTTP retry now keeps only `scheme://host` plus the cause (e.g. `Post "https://discord.com": dial tcp …: connection refused`); retry and timeout behavior are unchanged. This also covers Telegram's retry WARN, which ran before its token masking.

## [1.4.1] - 2026-08-25

### Changed

- CI: `setup-go` `check-latest: true`; image builds `pull: true` so the floating Go 1.25 pin follows the current patch instead of a cached toolchain or a stale `golang:1.25-alpine` layer.

### Fixed

- Containers started from a bare image digest (`sha256:<64 hex>`, no repository name — e.g. a buildx builder) are skipped at DEBUG instead of being parsed as Docker Hub `library/sha256` and warned as a non-semver tag. Named pins (`nginx@sha256:…`) are unchanged.
- Log attribute values that are not valid UTF-8 are quoted, so stray bytes from Docker metadata cannot scramble the next log line in a terminal.

## [1.4.0] - 2026-08-17

### Added

- DEBUG `list_tags` diagnostics via `Puller.Lister`: on success `pages` / `tags` / `duration` / `page_max_ms` / `page_avg_ms`; on timeout or error `list_tags incomplete` with pages/tags collected so far. INFO/WARN and overall registry timeout semantics unchanged.
- Event field `Bump` (`major`/`minor`/`patch`) on semver/numeric updates for templates (`{{.Bump}}`) and webhook JSON (`bump`); digest updates leave it empty.
- OCI registry HTTP dial, TLS, and response-header timeouts (separate from `timeouts.registry`), so a stuck dial or TLS handshake cannot wait out the full ceiling.
- DEBUG `registry_http` traces per registry RoundTrip (`phase` = connect/tls/waiting_headers, `reused`, duration); `list_tags incomplete` adds `http_trips` / `last_phase` / `last_ms` to show whether a hang died on the parent ctx or inside a transport attempt.

### Changed

- Semver/numeric selection is notify-oriented: no silent same-major filter (newest suitable tag; cross-major marked `2.8.1 → 3.2.0 (major)` / `Bump=major`; pin a line with `include`, e.g. `^2\.` — works when the **current** tag is ordinary semver/numeric, not digest). As the companion half of that change, bare integer tags (`^v?\d+$`, e.g. CI `8400`) are excluded as **candidates** only — they would otherwise win as false majors once same-major no longer hid them; current bare majors (`postgres:16`) stay on the semver path. **DEBUG** only when an omitted bare would have beaten the selected tag (e.g. `8400` vs `1.29.1`); silent when selected already covers it (`3` under `3.2.1`). **WARN** if the next major exists solely as a bare tag (`17` with no `17.x`). **Migration:** first pass after upgrade may notify about majors that same-major previously hid; that burst is expected.
- DEBUG registry errors no longer show Go-quoted URLs (`Get \"https://…\"`); logged as `Get https://…: cause`.

### Fixed

- On OCI `timeout awaiting response headers`, close that HTTP connection so go-containerregistry's retry dials fresh instead of reusing a live mux with a stuck stream. Fleet: one hang + `reused=false` + shorter duration. Eviction does not help when Hub stalls on an expensive `tags/list?n=1000` for a large repo: the same connection can immediately serve ping and small tag lists while that one request never gets headers; gcr retries until `timeouts.registry` skips the image this pass. Dial/TLS timeouts, 429, and cancel/SIGTERM do not evict. DEBUG `evicted hung http2 connection`.

## [1.3.0] - 2026-07-24

### Added

- Strict dotted **numeric** tags (e.g. `v0.63.1.3`) that Masterminds semver rejects are compared segment-by-segment (`^v?\d+(\.\d+)+$` only). Same-major filter and `include` work like the semver path. `versentry links` MODE shows `numeric`.
- Diagnostic WARN (once per process) when a tag is not semver/numeric and Versentry falls back to digest tracking — newer version tags will not be detected (`tag=…`, `image=…`).
- Diagnostic WARN (once per process) when an `include` rule is ignored because the container is tracked by digest (`digest=rule` for explicit `track: digest`, or `digest=auto` for non-version tags).
- `versentry links` MODE column distinguishes `digest(rule)` (explicit `track: digest`) from `digest(auto)` (neither semver nor strict numeric); `semver` / `numeric` unchanged for their paths.

### Changed

- Digest-auto diagnostic WARN is not emitted for the exact tag `latest` (Docker’s well-known floating default). `versentry links` still shows `digest(auto)`.

### Fixed

- Skip reason `no registry configured for host …` no longer wraps the hostname in Go `%q` quotes, so compact logs no longer show `host \"git.example.com\"` escaping inside `reason="…"`.

## [1.2.3] - 2026-07-19

### Added

- Config `exclude_containers` — flat list of exact Docker container names to skip. Complements label `versentry.watch=false` (either source excludes; no force-include). Missing names among the running fleet log WARN; duplicate list entries are deduped (optional WARN). See docs: image axis (`rules[]`) vs container opt-out (`exclude_containers`).

### Changed

- Default `-c` / `--config` path is `/etc/versentry/config.yaml` (image mount point) instead of `config.yaml` in the current working directory. `docker exec … versentry check` works without `-c`. Local runs from a repo checkout need an explicit path (e.g. `-c ./config.yaml`).

## [1.2.2] - 2026-07-18

### Security

- Bump transitive `github.com/docker/cli` `v27.5.0` → `v29.6.2` (via `go-containerregistry` → `cli/config` for registry credentials). Clears Docker Scout’s CVE-2025-15558 finding. That advisory is **Windows-only** (unprivileged write to `C:\ProgramData\Docker\cli-plugins`); Versentry never invokes Docker CLI plugins and runs as a Linux image — false positive by reachability; bump is scanner hygiene only.
- Final image stage is now `scratch` (no Alpine/BusyBox). Removes OS-layer scanner surface (e.g. CVE-2025-60876 BusyBox wget and similar). Runtime needs: static binary, copied CA bundle, embedded `time/tzdata`.

### Changed

- Embed IANA timezone database via `import _ "time/tzdata"` instead of the Alpine `tzdata` package. Cron `timezone:` / `TZ` (e.g. `Europe/Paris`) keep working without zoneinfo files. **Trade-off:** zoneinfo freezes at the Go toolchain version used to build; updates only on rebuild (unlike `apk upgrade tzdata`).
- Docker HEALTHCHECK calls `/usr/local/bin/versentry health` directly (no `/usr/local/bin/health` shell wrapper). Compose overrides should use the same exec form.

## [1.2.1] - 2026-07-17

### Security

- Replace deprecated `github.com/docker/docker` with `github.com/moby/moby/client` (Docker Engine API client for 29.x). Removes the old SDK from the image Go SBOM so Docker Scout stops flagging **daemon-only** Moby findings (e.g. CVE-2026-34040 AuthZ bypass, CVE-2026-41567/41568/42306 `docker cp` / related, CVE-2025-54410 firewalld/iptables). Those affect the Engine process, not the client Versentry uses against the socket — this is scanner hygiene, not a Versentry exploit fix. Alpine/BusyBox base CVEs are unchanged (planned separately).

## [1.2.0] - 2026-07-17

### Changed

- Rules / labels: `mode: digest` renamed to **`track: digest`** (`rules[].track`, label `versentry.track`) to avoid collision with notifier `config.mode: digest|simple`. The old names still work with a **WARN** and will be removed in a future major release.

### Added

- Gotify notifier (`type: gotify`) — self-hosted push via `POST /message` + `X-Gotify-Key`; `priority` (default 5), markdown body, `mode: digest|simple`, optional proxy, `item_template` / `digest_template` (Telegram-shaped); env `VERSENTRY_GOTIFY_URL` / `_TOKEN` / `_PROXY`
- ntfy notifier (`type: ntfy`) — public or self-hosted push via JSON `POST` to server base (`topic` in body); `priority` 1–5 (default 3), `tags` (default `package`), markdown body, optional Bearer `token`, `click` in `simple` only, `item_template` / `digest_template` (Gotify-shaped); env `VERSENTRY_NTFY_URL` / `_TOPIC` / `_TOKEN` / `_PROXY`
- `versentry run` / `check` log binary identity at start: `versentry starting version=… commit=…` (ldflags; local builds show `version=dev`, `commit=unknown`)

### Fixed

- Deterministic semver tag choice when several tags coerce to the same version (e.g. `8.3` vs `8.3.0`): prefer the form of the running tag (v-prefix, then numeric component count, then suffix), not registry `ListTags` order. Existing installs may get a **one-time** re-notification if state stored a different spelling of the same version.

## [1.1.0] - 2026-07-15

### Added

- Rules / labels: `mode: digest` forces digest detection for floating tags that still parse as semver (e.g. `valkey/valkey:9-alpine`)
- `versentry links` — print notification URLs for monitored containers without registry calls

### Changed

- Docs: document notification URL limits (OCI `source` label, wrapper repos, semver `/releases` vs digest registry pages)
- Notification image links prefer reliable pages: GitHub `{source}/releases` (semver), registry tag views for digest; no more `/releases/tag/{docker-tag}` guesses
- `versentry run` / `check` load the config file once (no second parse during app init)
- Notification state is keyed per **container** (`{name}|{host}/{repo}`), not per image — independent suppression for containers sharing an image; state file `version` 2 uses JSON `entries` (was `images`)
- Upgrading from state `version` 1 resets history (cannot convert old keys); a one-time re-notification of pending updates is possible

### Fixed

- Registry timeout/network error for one image no longer aborts the check pass or crashes `versentry run` (image skipped; pass continues; default `timeouts.registry` unchanged at 30s)
- `versentry run` exits cleanly on SIGINT/SIGTERM (no `Error: context canceled` or cobra usage dump)

## [1.0.2] - 2026-07-07

### Fixed

- GitHub release links in Versentry self-update notifications align with registry tags (`1.0.2`, not `v1.0.2`)
- `SIGUSR2` no longer resets the `interval` ticker in `versentry run` (ad-hoc full checks do not delay the next scheduled tick)
- `rules.image` accepts Docker Hub short names (`postgres`, `caddy`, …) as in compose, not only `library/<name>`

### Changed

- Git release tags use `X.Y.Z` without a `v` prefix (aligned with Docker Hub / GHCR); applies from this version onward (`v1.0.0` / `v1.0.1` remain on GitHub)
- Document `interval` vs cron behavior for scheduled ticks, **SIGUSR1**, and **SIGUSR2**

## [1.0.1] - 2026-07-06

### Fixed

- `versentry run` now performs an initial check when the state file is missing, then follows `interval` or cron `schedule` (previously waited until the first tick/slot)

### Changed

- `config.example.yaml`: comment out optional empty `provider.config` block

## [1.0.0] - 2026-07-06

First public release.

### Added

- Notify-only Docker image update monitor (semver tags and digest drift on floating tags)
- Docker provider; OCI registries (Docker Hub, GHCR, Quay, GitLab, private/self-hosted)
- Notifiers: Telegram, Discord, webhook, stdout; optional HTTP/SOCKS proxy
- Delivery modes: `simple` and `digest`; Go `text/template` overrides
- Scheduling: fixed interval or cron with timezone
- Per-container rules via `versentry.include` labels; global `rules:` in config
- Instance/host name in notifications
- State file to suppress repeat alerts
- `versentry health` and Docker HEALTHCHECK support
- Multi-arch Docker image (amd64, arm64)
- `VERSENTRY_*` environment variable overrides for secrets and paths

[1.9.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.9.0
[1.8.1]: https://github.com/BlackRaincoat/versentry/releases/tag/1.8.1
[1.8.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.8.0
[1.7.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.7.0
[1.6.1]: https://github.com/BlackRaincoat/versentry/releases/tag/1.6.1
[1.6.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.6.0
[1.5.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.5.0
[1.4.1]: https://github.com/BlackRaincoat/versentry/releases/tag/1.4.1
[1.4.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.4.0
[1.3.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.3.0
[1.2.3]: https://github.com/BlackRaincoat/versentry/releases/tag/1.2.3
[1.2.2]: https://github.com/BlackRaincoat/versentry/releases/tag/1.2.2
[1.2.1]: https://github.com/BlackRaincoat/versentry/releases/tag/1.2.1
[1.2.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.2.0
[1.1.0]: https://github.com/BlackRaincoat/versentry/releases/tag/1.1.0
[1.0.2]: https://github.com/BlackRaincoat/versentry/releases/tag/1.0.2
[1.0.1]: https://github.com/BlackRaincoat/versentry/releases/tag/v1.0.1
[1.0.0]: https://github.com/BlackRaincoat/versentry/releases/tag/v1.0.0
