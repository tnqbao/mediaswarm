# MediaSwarm

**One company. Infinite agents.**

Self-hosted, single-owner AI Media Company Operating System built as a native Go + SQLite modular monolith (zero Python, Redis, RabbitMQ, or Kubernetes dependencies). See [SPEC.md](SPEC.md), [RULE_MUST_FOLLOW.md](RULE_MUST_FOLLOW.md), [docs/PROVIDERS.md](docs/PROVIDERS.md), and [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md).

## Current Status (Phase 1 — `v1.0.0` + Track A Hardening Complete)

| Component | Verification Status | Notes |
| --- | --- | --- |
| Core modular monolith, SQLite migrations (`000001`–`000002`), task queue & scheduler | Unit + SQLite integration + `-race` tested | Atomic transitions, crash-safe checkpoints, graceful shutdown |
| Per-channel configuration (`research` & `creative` modes, schedules, timezones) | Unit + SQLite integration tested | Independent channels via `POST/PATCH /api/v1/channels` |
| Antigravity CLI (`agy`) runtime | Live verified (Google AI Pro) | Configurable `MEDIASWARM_AGY_MODEL` / `MEDIASWARM_AGY_EFFORT` |
| Native Go Muse Gateway (Text-to-Image) | Live verified (WebP + `ffprobe` QC) | Encrypted session store, Chromium CDP driver, durable job resume |
| Native Go Muse Gateway (Text-to-Video / Image-to-Video) | **Blocked (external entitlement)** | Current account lacks video entitlement; never substituted with images |
| Douyin Research | **Temporarily disabled (`UNSUPPORTED`)** | Disabled until an authorized research source is configured |
| Telegram Operations (Gate 1 & Gate 2 approvals, revise flows, commands) | Live verified | Atomic callback consumption + stage handoff |
| Facebook Graph API `v27.0` (Photo publish, Reconciliation, `post_media_view` Insights) | Live verified (1 authorized pilot Page) | Immutable Gate 2 manifest, crash-safe intent/receipt persistence |
| Online Backup/Restore CLI & Embedded Admin/Health Web UI (`GET /`) | Live verified on VPS | SQLite `VACUUM INTO` + SHA-256 manifest, loopback-only default |

### Pilot Scope
- Start with **1 authorized Facebook test Page**, then expand to **2 configurable channels** (~2 items/day total) before scaling further.
- Phase 2 (Interactive 3D Virtual Office) is deferred until Phase 1 operational acceptance is complete.

## Quick Start

```sh
cp .env.example .env
chmod 600 .env
go run ./cmd/mediaswarm doctor
go run ./cmd/mediaswarm migrate up
go run ./cmd/mediaswarm serve
```

Access the embedded Admin & Health UI via `http://127.0.0.1:8080/` (use an SSH tunnel for remote VPS access — see [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)).

## CLI Commands

- `mediaswarm serve` — start HTTP API, embedded Admin UI, Telegram poller, persistent workers, and daily planner.
- `mediaswarm migrate up` — apply pending forward-only SQLite migrations.
- `mediaswarm doctor` — inspect database and external binary readiness (`agy`, `ffmpeg`, `ffprobe`).
- `mediaswarm backup <dest.tar.gz>` — create a crash-consistent online backup archive with SHA-256 manifest.
- `mediaswarm restore <src.tar.gz> [--verify]` — verify checksums (dry-run) or restore files safely.
