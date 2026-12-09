# Workspace Rules (MUST FOLLOW)

## 1. Git Branch & Pull Request Workflow
- Do **not** commit directly to `develop`, `master`, or `main`.
- Always create a working branch from `develop`:
  - Feature: `feat/<short-name>`
  - Bugfix: `fix/<short-name>`
- Push the branch to `origin` and open a Pull Request targeting `develop`:
  - PR title format: `[Feat] <Description>` or `[Fix] <Description>`
- Merge into `develop` only after **build** and **test** checks succeed on GitHub Actions.

## 2. Git Commit Convention
- Strictly follow **Conventional Commits** (`feat:`, `fix:`, `docs:`, `refactor:`, `chore:`, `test:`), lowercase subject, concise and accurate.
  - Example: `fix: distinguish unverified accounts after password validation`
- Keep commits atomic and scoped to a single logical milestone.
- For small PRs with closely related small changes, prefer **1 PR = 1 commit**.

## 3. Build & CI/CD
- Build, test, and trace verification are handled by **GitHub Actions**; avoid unnecessary local builds when CI covers it.

## 4. Clean Code Standards
- **Spacing:** Leave blank lines between logical code blocks and between functions for readability.
- **Layering:** Place functions, types, and variables in their proper architectural layer (`controller/`, `service/`, `repository/`, `model/`, `middleware/`, `packages/`, `publisher/`, `config/`). Do not mix business logic into controllers or HTTP concerns into services/repositories.
- **Helpers:** Put project-wide reusable helpers in `/packages/<package-name>` (e.g., `packages/crypto`, `packages/validate`). Put layer-specific helpers in `<layer>/helper/` (e.g., `controller/helper`, `service/helper`).
- **Control Flow:** Avoid nested `if` blocks — use early returns and guard clauses.
- **No Workarounds / No Duplication:** Never use hacks or workarounds, never spam temporary variables, and never duplicate business logic across functions. Extract shared helpers where logic repeats.
