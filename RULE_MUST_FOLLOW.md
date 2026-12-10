# MediaSwarm — Engineering & Contribution Rules (MUST FOLLOW)

## 1. Architecture & Package Organization
- **Modular Monolith (Domain-first):** Organize packages under `internal/` by business capability (`company`, `workflow`, `task`, `research`, `production`, `publishing`, `analytics`, `media`, `provider/*`).
- **Pragmatic Layering:** Introduce controllers, services, repositories, models, or interfaces only when they provide meaningful separation of responsibilities. A simple module does not need every layer. Avoid pass-through services, unnecessary interfaces, generic repositories, and premature abstractions.
- **Layer Boundaries:**
  - **Controllers:** HTTP transport, request binding/validation, response mapping only. Never execute SQL or expose raw internal errors.
  - **Services:** Business rules, transaction orchestration, provider coordination. Never contain direct SQL or depend on Gin/HTTP contexts.
  - **Repositories:** Database queries and mutations only. Explicitly scope mutations (`WHERE id = ?`) and validate `RowsAffected()` when ownership or concurrency depends on it.
  - **Providers:** Encapsulate external APIs, CLI execution, and browser sessions. Never decide workflow states or approvals.
  - **App (`internal/app`):** Composition root with explicit constructor injection and graceful shutdown.

## 2. Clean Code & Essential Security
- **Priorities:** Correctness → Simplicity → Readability → Maintainability → Extensibility (KISS, YAGNI, DRY, pragmatic SOLID).
- **Control Flow & Errors:** Use early returns and guard clauses; wrap errors with `fmt.Errorf("...: %w", err)`; fail fast on malformed configuration.
- **Single-Owner Security:** Protect admin endpoints with `MEDIASWARM_ADMIN_TOKEN`; never fall back to an unauthenticated operator identity; validate Telegram owner/chat IDs; prevent unsafe filesystem paths; never leak credentials or raw SQL errors.

## 3. Git & Pull Request Workflow
- Do **not** commit directly to `develop`, `master`, or `main`.
- Always branch from `develop` using `feat/<name>`, `fix/<name>`, `refactor/<name>`, or `docs/<name>`.
- Follow **Conventional Commits** (`feat:`, `fix:`, `refactor:`, `docs:`, `chore:`, `test:`) with lowercase subjects.
- Keep PRs small and focused; for small PRs, prefer **1 PR = 1 commit**.
- Open PRs targeting `develop` with title format `[Feat] ...`, `[Fix] ...`, `[Refactor] ...`, or `[Docs] ...`.
- Merge into `develop` only after `gofmt`, `go vet ./...`, `go test -race ./...`, and `go build` pass on GitHub Actions.
