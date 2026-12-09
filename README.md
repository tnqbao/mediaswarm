# MediaSwarm

**One company. Infinite agents.**

Self-hosted AI Media Company OS built in Go + SQLite + React/TypeScript. See [SPEC.md](SPEC.md) for the full product and engineering specification.

## Current Status (M0 — Repository Bootstrap)

- Go module (`github.com/tnqbao/mediaswarm`) with Gin HTTP server and structured `slog` logging.
- Embedded SQLite schema migrations (`migrations/000001_init.up.sql`) using pure-Go `modernc.org/sqlite` (WAL, foreign keys, busy timeout).
- CLI commands: `mediaswarm serve`, `mediaswarm migrate up`, `mediaswarm doctor`.
- Health endpoints: `GET /api/v1/health/live`, `GET /api/v1/health/ready`.
- Multi-stage non-root `Dockerfile`, `compose.yaml`, and GitHub Actions CI.

## Quick Start

```sh
cp .env.example .env
go run ./cmd/mediaswarm doctor
go run ./cmd/mediaswarm migrate up
go run ./cmd/mediaswarm serve
```
