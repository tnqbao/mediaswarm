# MediaSwarm — Self-Hosted VPS Deployment & Operations Guide

MediaSwarm runs as a single Go binary backed by SQLite with no Python runtime, Redis, RabbitMQ, or Kubernetes dependency.

## 1. Prerequisites

- Linux VPS (x86_64/arm64), 2+ vCPU, 2+ GB RAM
- `ffmpeg` and `ffprobe` installed in `PATH`
- Authorized `agy` CLI installed and authenticated with the owner's Google AI Pro account
- Chromium/Chrome binary available locally for the native Go Muse CDP driver (when using Muse media generation)

## 2. Configuration & Security Defaults

1. Copy `.env.example` to `/etc/mediaswarm/env` (or `~/.config/mediaswarm/env`) with mode `0600`.
2. Generate a strong random `MEDIASWARM_ADMIN_TOKEN` (32+ bytes).
3. Keep `MEDIASWARM_HTTP_ADDR=127.0.0.1:8080` so the admin API and embedded web UI are **never exposed directly** to the public internet.
4. For remote access to the Admin UI (`http://127.0.0.1:8080/`), use either:
   - An SSH tunnel: `ssh -L 8080:127.0.0.1:8080 user@your-vps`, or
   - A TLS reverse proxy (Caddy/Nginx) with IP allowlisting / WireGuard / Tailscale.
5. Optional cost optimization for Antigravity CLI:
   ```env
   MEDIASWARM_AGY_MODEL=gemini-4-hydrogen-low
   MEDIASWARM_AGY_EFFORT=low
   ```

## 3. Running with systemd (Recommended on VPS)

```bash
go build -trimpath -ldflags="-s -w" -o /usr/local/bin/mediaswarm ./cmd/mediaswarm
sudo cp deploy/mediaswarm.service /etc/systemd/system/mediaswarm.service
sudo systemctl daemon-reload
sudo systemctl enable --now mediaswarm
sudo journalctl -u mediaswarm -f
```

## 4. Running with Docker Compose

```bash
cp .env.example .env
chmod 600 .env
docker compose up -d --build
```

Note: Because `agy` and Chromium sessions live on the host or mounted volume, mount any required host binaries/profiles explicitly if running inside a container.

## 5. Health Checks & Admin UI

- Liveness: `GET http://127.0.0.1:8080/api/v1/health/live`
- Readiness (SQLite ping): `GET http://127.0.0.1:8080/api/v1/health/ready`
- Live Provider Probes (owner Bearer token required): `GET http://127.0.0.1:8080/api/v1/health/providers`
- Operations Overview (owner Bearer token required): `GET http://127.0.0.1:8080/api/v1/ops/overview`
- Embedded Admin & Health Web UI: `http://127.0.0.1:8080/`
- CLI diagnostics: `mediaswarm doctor`

## 6. Online Backup & Restore

MediaSwarm uses SQLite `VACUUM INTO` to take a crash-consistent snapshot without stopping the service, bundling `mediaswarm.db`, `master.key`, and `muse-sessions.enc` with SHA-256 verification.

```bash
# Create an online backup archive
mediaswarm backup /var/backups/mediaswarm/backup-$(date -u +%Y%m%dT%H%M%SZ).tar.gz

# Verify archive integrity without modifying disk (dry-run)
mediaswarm restore /var/backups/mediaswarm/backup.tar.gz --verify

# Restore into MEDIASWARM_DATA_DIR (stop the service before restoring in-place)
sudo systemctl stop mediaswarm
mediaswarm restore /var/backups/mediaswarm/backup.tar.gz
sudo systemctl start mediaswarm
```

## 7. Rolling Out from 1 Pilot Channel to 5 Channels

1. Start with `MEDIASWARM_INITIAL_CHANNELS=main` and verify one full image workflow (`Research/Creative -> Gate 1 -> Muse -> QC -> Gate 2 -> Facebook -> Insights`).
2. Add additional channels via the Admin UI or `POST /api/v1/channels` with independent `content_mode` (`research` or `creative`), `topic`, `editorial_prompt`, `tone`, `locale`, `media_type`, `timezone`, `publishing_mode` (`immediate` or `scheduled`), `posting_times`, and `source_urls`.
3. Connect each channel's Facebook Page via `POST /api/v1/publishing/pages`.
4. Pause/resume the entire company safely via Telegram (`/pause`, `/resume`) or the Admin UI; in-flight Facebook reconciliation continues safely while paused.

## 8. Known External Limitations

- **Muse Video (`text_to_video` / `image_to_video`):** Blocked on accounts without video entitlement; image-only (`image`) workflow is live verified.
- **Douyin Research:** Temporarily disabled (`blocked` / `UNSUPPORTED`) until an authorized research source is configured.
