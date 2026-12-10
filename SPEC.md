# MediaSwarm — Product & Engineering Specification

![MediaSwarm logo](assets/branding/logo.png)

**One company. Infinite agents.**

| Field | Value |
| --- | --- |
| Specification | v1.0 |
| Date | 2026-12-09 |
| Status | Approved direction / implementation pending |
| Repository | `Gauas/mediaswarm` (target) |
| Product | Self-hosted AI Media Company OS |
| Primary implementation | Go backend; React + TypeScript frontend |
| Deployment | Single repository, single server; single application container preferred |
| Initial operator | One human CEO managing five Facebook Pages |

> This specification defines intended behavior, not implemented features. The CLI, upstream Muse service, account entitlements and Meta permissions must pass live integration tests before Phase 1 can be declared complete. Defaults and interface names below are engineering proposals unless explicitly marked otherwise.

## 1. Product vision

MediaSwarm is a self-hosted operating system for an AI-powered media company. A human CEO sets strategy, budget and channel goals. An executive agent coordinates specialized departments that discover content opportunities, write localized content, produce images and videos, perform quality checks, publish approved posts and learn from channel performance.

The product is not a generic chatbot, a mock multi-agent simulator, or a social media scheduler alone. Its core value is a persistent, human-controlled production pipeline that delivers real media and measurable publishing outcomes. The 3D office in Phase 2 is a visualization of a functioning company, not a substitute for the engine.

### 1.1 Goals

- Operate five Facebook Pages initially, with configurable topics, locales and posting schedules.
- Target 1–2 images or Reels per Page per day (5–10 daily; 150–300 per 30-day month).
- Use the owner's existing Google AI Pro account for Antigravity and existing Muse account/token allocation for image/video generation.
- Run continuously on an existing VPS, without a local GPU, Postiz or mandatory paid third-party API.
- Require two distinct human approvals via Telegram: research/idea approval and final media approval.
- Preserve task history, evidence, revisions, artifacts, publishing receipts and performance data across restarts.
- Permit future providers, channels and departments without hard-coding five Pages or a specific provider into the domain model.

### 1.2 Non-negotiable constraints

| Requirement | Decision |
| --- | --- |
| Backend language | Go; no Python implementation or Python runtime in the deployed application |
| Real Antigravity | Required in Phase 1; headless CLI with owner-authorized account |
| Real Muse | Required in Phase 1; native Go gateway adapted from the relevant `muse2api` design |
| Facebook | Real Page connection, image publishing and Reels publishing in Phase 1 |
| Telegram | Real bot, notifications and both approval gates in Phase 1 |
| Research | International news (RSS) and operator-supplied references (Douyin temporarily disabled in Phase 1) |
| Packaging | One repository; single application container preferred; no standalone Python muse2api service |
| Persistence | SQLite and local persistent media storage |
| Infrastructure | Modular monolith; no Kubernetes, Redis, RabbitMQ or mandatory external database |
| Costs | Target zero incremental subscription fees while existing entitlements suffice; no automatic paid fallback |
| Safety | No bypass of CAPTCHA, provider access controls, rate limits, geographic restrictions or account safeguards |
| Completion | Mock-only integrations, fake metrics and simulated publishing do not satisfy Phase 1 |

Existing AI subscriptions, storage, electricity, VPS and network resources still have costs. No provider subscription guarantees unlimited generation or programmatic access. If a required integration cannot operate within authorized existing entitlements, report the blocker rather than silently adding a paid API or pretending the job succeeded.

## 2. Initial channel portfolio

Initial seed configuration, editable by the operator. Military and economy are grouped to preserve the requested five-Page portfolio. Country assignment is a proposed initial strategy, not a guarantee of organic reach.

| Channel key | Topic | Market | Locale | Formats | Daily target |
| --- | --- | --- | --- | --- | --- |
| `ai-model` | Fictional adult AI fashion/model imagery | Mexico, US | `es-MX`, `en-US` | Photo, optional Reel | 1–2 |
| `ai-film-mx` | Chinese AI short-film trends, licensed adaptations or original productions | Mexico | `es-MX` | Reel | 1–2 |
| `ai-film-en` | Chinese AI short-film trends, licensed adaptations or original productions | US, UK | `en-US`, `en-GB` | Reel | 1–2 |
| `world-news` | Military and economy news summaries | US, UK | `en-US`, `en-GB` | Reel, photo | 1–2 |
| `tech-news` | Technology, software and AI news | US, UK | `en-US`, `en-GB` | Reel, photo | 1–2 |

Each channel stores its own Page connection, brand instructions, format mix, language, audience, timezone, posting windows, source policy, daily target and optional generation budget. Use one selected locale per post unless explicitly configured otherwise. Use an IANA timezone per posting window, store timestamps in UTC, and calculate schedules using timezone-aware logic (including daylight saving changes). Start with `America/Mexico_City`, `America/New_York` and `Europe/London` as configurable examples.

Reusing third-party films requires permission or another valid basis; do not assume adding subtitles, translating or cropping grants rights or satisfies monetization originality rules. Douyin is an inspiration/research source, not a default license to download and republish. For news, clearly distinguish real footage from AI illustrations, verify claims and preserve source links. Do not generate deceptive news evidence or misleading depictions of real events. AI model characters must be fictional adults; avoid impersonation or unauthorized likeness use. No paid advertising, fake engagement, spam or account farming.

## 3. Organization and agent model

The company has one CEO (human), one executive coordinator (COO agent), and six departments. Roles are logical workers invoked when needed, not always-running model processes. One worker may implement multiple roles in the first release. Keep the department and agent definitions configurable and assign roles by capabilities rather than display names.

| Department | Initial roles | Responsibility | Deliverable |
| --- | --- | --- | --- |
| Executive | COO | Plan daily work, allocate tasks, handle exceptions | Daily plan, work orders, summary |
| Research | Trend Analyst, News Researcher | Discover trends, gather evidence, identify opportunities | Sourced proposals |
| Creative | Scriptwriter, Copywriter/Localizer | Create scripts, prompts, captions and localized variants | Content brief |
| Production | AI Artist, Video Producer | Generate media, assemble footage, subtitles and audio | Media artifacts |
| Quality Control | Reviewer, Fact Checker | Verify sources, format, claims, rights and brand policy | QC checklist and decision |
| Publishing | Publisher, Scheduler | Prepare approved payload and publish deterministically | Platform receipt |
| Growth | Analyst, Strategist | Collect authorized insights and suggest improvements | Performance report |

Agent configuration includes `id`, `department_id`, name, role, instructions, capabilities, provider preference, allowed tools, model preference, enabled flag and concurrency limit. Store prompt template versions with every execution. The CEO alone approves publication; the COO cannot impersonate the CEO or change access permissions, budgets or approval records. Scheduler, publishing, retries, permission checks and state transitions are deterministic Go operations, not LLM decisions. Agent output is untrusted structured input subject to validation.

## 4. End-to-end workflow

```mermaid
flowchart TD
    A[Daily planning and channel quotas] --> B[Research and source validation]
    B --> C[Proposal and Telegram report]
    C --> D{CEO approval 1}
    D -->|Revise| B
    D -->|Reject| X[Rejected]
    D -->|Approve| E[Script and localization]
    E --> F[Muse generation and FFmpeg assembly]
    F --> G[Quality and rights review]
    G -->|Fix| E
    G -->|Pass| H[Final preview via Telegram]
    H --> I{CEO approval 2}
    I -->|Revise| E
    I -->|Reject| Y[Rejected]
    I -->|Approve| J[Schedule approved revision]
    J --> K[Publish via Facebook Graph API]
    K --> L[Verify receipt and collect insights]
    L --> M[Daily report and next plan]
```

1. Scheduler creates a daily run per enabled channel, using its configured posting windows and target count. A daily run may contain a batch of proposals to save quota.
2. Research collects authorized source URLs, observation dates, available engagement evidence and a market-specific rationale. Missing engagement numbers remain unknown, not estimated as fact.
3. The proposal report includes channel, source links, idea, format, market, risk notes and proposed time. CEO approves, rejects or requests changes per proposal.
4. Creative agents return a structured brief (script, shot list, captions, locale, hashtags, generation prompts and source attribution).
5. Production submits authorized Muse jobs, tracks external status, downloads verified outputs and assembles assets using FFmpeg. News can use lawful stills or footage with narration and captions rather than full generative video.
6. QC validates technical media attributes and performs editorial review. Missing rights, unverified claims or failed technical checks block advancement. A capped revision loop prevents uncontrolled quota consumption.
7. CEO receives a final preview of the exact approved candidate, including media, caption, target Page, language, schedule and relevant disclosure/source notes.
8. The backend persists the final approval against an immutable revision digest. Edits after approval invalidate it. At the scheduled time, the backend verifies the approval, channel, permissions and artifact before publishing.
9. Publisher records the external post/video identifier and checks platform state. Growth collects available insights, generates daily summaries and proposes next-day improvements; it cannot change strategy without permission.

### 4.1 State machine

Use explicit persisted states and a transactional transition service. A workflow is scoped to one content item and one channel; batch proposals never share an approval implicitly.

```text
PLANNED -> RESEARCHING -> IDEA_REVIEW_PENDING
IDEA_REVIEW_PENDING -> IDEA_APPROVED | RESEARCHING | REJECTED
IDEA_APPROVED -> CREATING -> PRODUCING -> QC_REVIEW
QC_REVIEW -> CREATING | FINAL_REVIEW_PENDING | BLOCKED
FINAL_REVIEW_PENDING -> FINAL_APPROVED | CREATING | REJECTED
FINAL_APPROVED -> SCHEDULED -> PUBLISHING
PUBLISHING -> PUBLISHED | PUBLISH_UNKNOWN | RETRY_WAIT | BLOCKED
PUBLISH_UNKNOWN -> PUBLISHED | BLOCKED (reconcile first)
PUBLISHED -> ANALYZING -> COMPLETED
```

`RETRY_WAIT`, `BLOCKED`, `CANCELLED` and `FAILED` are explicit exception outcomes for applicable stages. Retrying resumes a recorded stage, not the beginning of the entire workflow. `REJECTED` and `CANCELLED` must never auto-publish. Terminal records are retained. If an already-published item is edited in MediaSwarm, create a new workflow; do not silently edit the existing Facebook post.

### 4.2 Approval invariants

- Gate 1 records an approved proposal revision before any billable/quota-consuming media generation starts.
- Gate 2 records an approved publication revision containing Page ID, exact caption, locale, schedule, artifact SHA-256 hashes and disclosure fields. Material changes require a new approval; changes to the proposal itself require Gate 1 again.
- Approval contains operator identity, decision, timestamp, workflow ID, revision ID and digest. Reject/revise may include a reason. Pending approval does not reserve an active worker or CLI session.
- Duplicate or stale Telegram callbacks must be idempotent or rejected. Verify CEO user/chat identity and current state before accepting decisions.
- No autonomous override, timeout approval, inherited approval or implicit approval. Expired scheduled items remain on hold until rescheduled and approved as required.

## 5. Development phases

### 5.1 Phase 1 — Autonomous Media Engine (required operational release)

Phase 1 must include working Antigravity, native Muse, Douyin/news research, Telegram, Facebook and Go core integration in the same repository. The deliverable is an operational self-hosted application, not a collection of unconnected adapters.

| Milestone | Required outcome |
| --- | --- |
| M0 — Repository/bootstrap | Go module, build, migrations, config, logging, CI and persistent storage |
| M1 — Live provider PoC | Real Antigravity account execution, real Muse image + video, real Telegram callback, authorized Douyin result, test Page authorization |
| M2 — Company & workflow core | Configurable organization/channels; persistent tasks; state transitions; scheduler; approval service; event journal |
| M3 — Research & production | Sourced proposals, localization, structured briefs, media generation/download, FFmpeg assembly, QC |
| M4 — Telegram operations | Reports, previews, both approval gates, revision requests, notifications and owner-only commands |
| M5 — Facebook operations | Connect Pages, publish photos and Reels, local scheduling, receipt reconciliation, available insights |
| M6 — Deployment & validation | VPS deployment, setup/health UI, security, backup/restore, live end-to-end test and five-channel rollout |

M1 is a blocking milestone: do not invest in elaborate UI or claim working integration until provider PoCs succeed. An independently useful core may be developed in parallel, but incomplete external functionality must remain visibly blocked. Use a real test Page controlled by the owner. No live publishing test without an explicit human approval.

Phase 1 has a minimal conventional web admin interface for setup, channel/agent configuration, provider health, task state, audit log, media preview and approvals. Telegram is the daily operations interface. A UI must not simulate unavailable integrations or display a connected badge until credentials and a capability probe pass.

### 5.2 Phase 2 — Interactive 3D Virtual Office

Build a 3D isometric office with executive office, meeting room and the six departments. Each agent has an independently designed avatar, seat, display name and role. Show genuine task assignments, work, handoffs, review, approval waits, idle, render progress when available, and errors. Clicking an employee opens task timeline, artifact references, sanitized logs, usage and KPI. Company configuration remains connected to the same Phase 1 domain APIs.

- React Three Fiber / Three.js; use procedural geometry or properly licensed original GLTF assets.
- WebSocket event stream backed by the persistent event journal; initial state snapshot, sequence-based reconnect, deduplication and fallback refresh.
- Model movement and animation as a projection of backend events. Decorative idle animation is acceptable if not presented as actual work. Do not invent progress percentages.
- Use [Tiny Office](https://github.com/iNATS/tiny-office) as a reference for procedural rooms, furniture, avatar assembly, pathfinding, animation and task-state polling. The inspected repository did not expose a separate LICENSE file; do not copy its source, art, characters or other assets without clear permission. Reimplement independently. No Python runtime.
- Keep a non-3D accessible task/dashboard view. Rendering takes place in the browser, not on the VPS; no server GPU required.

Phase 2 does not defer any required Phase 1 provider or publishing integration.

### 5.3 Future / out of current scope

Multi-company tenancy, agent marketplace, billing, paid ads, advanced revenue dashboards, TikTok/Instagram/YouTube connectors, visual workflow builder, distributed worker fleet and Kubernetes deployment. These are not requirements for the first two phases unless separately approved.

## 6. System architecture

```mermaid
flowchart LR
    H[Human CEO] --> T[Telegram Bot API]
    H --> W[Web Admin / 3D Office]
    T <--> A
    W <--> A
    subgraph S[MediaSwarm application deployment]
      A[Go HTTP server and auth] --> C[Company and channel core]
      A --> O[Workflow and approval engine]
      C --> O
      Q[Scheduler and durable worker queue] <--> O
      O --> R[Research engine]
      O --> P[Production engine]
      O --> U[Publisher and analytics]
      R --> AG[Antigravity CLI adapter]
      P --> AG
      P --> M[Muse native Go gateway]
      P --> F[FFmpeg subprocess]
      O --> D[(SQLite)]
      P --> B[(Local media storage)]
      O --> E[Persistent event journal]
      E --> A
    end
    AG --> G[Google Antigravity service]
    R --> DY[Authorized Douyin and news sources]
    M --> MU[Muse service via authorized browser session]
    U --> FB[Facebook Graph API]
```

Use Go + Gin, SQLite (a maintained driver, selected and pinned during bootstrap), SQL migrations, React + TypeScript + Vite, Tailwind/shadcn if useful, FFmpeg/ffprobe and a Go-controlled Chromium process where supported. Prefer pure Go SQLite for simple image builds; select CGO only if justified. Static frontend assets may be embedded with `go:embed` or served from the built image. Use standard `context`, interfaces and structured `slog` logging. No additional broker; use a bounded worker pool and transactional SQLite queue. Avoid unnecessary abstractions and microservices.

### 6.1 Process and storage boundaries

Go is the application server and lifecycle owner. Antigravity's supported CLI, Chromium (for the approved Muse browser driver if necessary), FFmpeg and optional approved CLI tools are subprocesses, not reimplemented AI models. One application container is preferred; a separate Go/native sidecar or host-installed official CLI is acceptable only if provider authentication, licensing or sandboxing makes it necessary. Document the decision. No Python service or GPU worker. Pin dependency and binary versions, verify checksums, and obey redistribution licenses. Do not bundle proprietary executables if their terms do not allow it; provide a documented supported installation path instead.

Media data root: `/var/lib/mediaswarm` with DB, artifacts, isolated provider profiles, encrypted credentials and temporary job workspaces. Mount persistent volumes; temporary files may be reclaimed after jobs complete. The owner is responsible for sufficient storage and backups.

## 7. Provider integration contracts

Interfaces below are design contracts, not promises about external APIs. Use typed request/response structs, `context.Context`, explicit capabilities, classified errors and versioned fixtures. Provider-specific response formats must not leak into workflow domain state. Never accept arbitrary commands, executable paths or raw provider URLs from an agent or public request.

```go
// Illustrative internal contracts; actual types are defined in their owning packages.
type IntelligenceProvider interface {
    Health(ctx context.Context) (ProviderHealth, error)
    Execute(ctx context.Context, req AgentRequest) (AgentResult, error)
}
type MediaProvider interface {
    Health(ctx context.Context) (ProviderHealth, error)
    Submit(ctx context.Context, req GenerationRequest) (GenerationJob, error)
    Status(ctx context.Context, providerJobID string) (GenerationJob, error)
    Download(ctx context.Context, job GenerationJob, dest string) (Artifact, error)
}
type ResearchProvider interface {
    Search(ctx context.Context, req ResearchRequest) ([]SourceRecord, error)
}
type PublishingProvider interface {
    VerifyConnection(ctx context.Context, channel Channel) (Capabilities, error)
    Publish(ctx context.Context, req PublicationRequest) (PublicationReceipt, error)
    Reconcile(ctx context.Context, attempt PublicationAttempt) (PublicationReceipt, error)
    Insights(ctx context.Context, req InsightsRequest) (InsightsSnapshot, error)
}
```

Error classes: `AUTH_REQUIRED`, `PERMISSION_DENIED`, `QUOTA_EXHAUSTED`, `RATE_LIMITED`, `TEMPORARY`, `INVALID_INPUT`, `UNSUPPORTED`, `POLICY_BLOCKED`, `UPSTREAM_CHANGED`, `OUTCOME_UNKNOWN`. Provider readiness states: `not_configured`, `auth_required`, `ready`, `degraded`, `blocked`. Feature availability is per capability, not a single global boolean.

### 7.1 Google Antigravity (mandatory Phase 1)

Use Google's official `agy` CLI headless/print mode as the initial intelligence adapter. Current public docs describe `-p`, `--output-format json` and `stream-json`. Prefer machine-readable output and version-specific parser fixtures. Google account sign-in must use the official supported flow; perform initial login with the owner present if required. Do not ask for the user's Google password or extract tokens from other applications. Persist session data using supported storage and restricted access. Re-authentication must be possible without rebuilding the image.

Example smoke test (run after installation and supported login; confirm flags against installed version):

```sh
agy -p 'Return a JSON object with a status field equal to ok.' --output-format json
```

- Launch via `exec.CommandContext` or equivalent supervised process execution with fixed argument lists (no shell interpolation); explicit timeouts, restricted working directory and environment allowlist.
- Capture bounded stdout/stderr separately, handle exit status and parse the CLI result envelope. Validate the model's own response against a schema separately from the outer CLI JSON. Use stream events for observability only; never infer successful execution from a partial message.
- Use role instructions and source/task context in bounded requests. Batch research by channel; avoid spawning always-on agents or nested uncontrolled agents. Default concurrency 1, configurable after quota testing.
- Give CLI only a sanitized job workspace, no DB, credentials, Docker socket or unrestricted host tools. Restrict tool permissions using supported CLI options; do not use auto-approve-all. No external publishing tool exposed to the CLI.
- Track duration, result status and usage if actually reported. Pause on quota exhaustion; no automatic purchase or fallback to a paid Gemini API. Treat quota reset information as unknown unless supplied by the provider.
- Verify that the owner's Google AI Pro sign-in works in the actual VPS/headless deployment. AI Pro entitlement is not equivalent to Gemini API billing or proof of support for unattended automation. If supported sign-in is unavailable, mark M1 blocked and ask the owner to choose a compliant option; do not claim API-key authentication is free.

Live acceptance: execute a real structured research/writing request with the authorized account, validate output, cancel a long task, confirm persisted auth or explicit re-auth behavior after restart and record usage/limits as available.

### 7.2 Muse native gateway (mandatory Phase 1)

Reference upstream: [www222fff/muse2api](https://github.com/www222fff/muse2api), MIT-licensed Python/FastAPI gateway with browser-CDP, HTTP and mock drivers. It is a reference implementation, not an official Muse API. Its own TODO includes real-account/browser verification; therefore successful generation is not established just by cloning it. Confirm the owner's specific Muse service/account matches the upstream target and supports the desired generation features. Inspect and pin an upstream commit and retain its copyright/MIT notice for any ported code in `THIRD_PARTY_NOTICES.md`.

**Implementation decision:** port the necessary gateway logic to Go under `internal/provider/muse`. No Python installation, separate Python container or paid UseAPI dependency. Start with a supported owner-authorized browser session (Go CDP client such as `chromedp` or `go-rod`) if automation is permitted. Isolate provider-specific selectors/protocol mapping in a driver package. Use documented upstream interfaces where available; no extraction of unrelated credentials, bypass of login challenges or use of private endpoints contrary to terms. A login challenge requires operator action; a changed UI requires a driver update. A mock driver is permitted for tests only. An optional internal compatibility API is unnecessary for Phase 1 unless an actual consumer requires it.

| Capability | Required |
| --- | --- |
| Owner authorization and session health | Yes |
| Text-to-image and media download | Yes |
| Text-to-video and media download | Yes |
| Image-to-video with approved reference media | Yes; verify entitlement in PoC |
| Async job tracking, timeout and restart reconciliation | Yes |
| Usage/quota display | When actually exposed; otherwise unknown |
| Account pool, public OpenAI-compatible API, MCP server | Not required |

Generation request includes workflow/revision ID, client request ID, media type, prompt, allowed reference artifact IDs, aspect ratio/duration if supported, locale and budget metadata. Response records external job ID or reliable correlation identifier, status, timestamps, error and media references. Do not mark a job successful until a non-empty, validated artifact is stored. Preserve job correlation before waiting. If upstream provides no durable identifier, treat interrupted submissions as outcome unknown and reconcile manually rather than generating twice. Default one active job per account. Poll with bounded backoff, honor limits, stop on auth or policy challenges. Protect browser profile and CDP endpoint; no public CDP port.

Live acceptance: owner-authorized sign-in on VPS, generate one image, one text-to-video clip, one image-to-video clip, download and validate results, record actual token/credit changes where visible, test restart/session expiry and ensure no paid gateway is used. If quota, permitted automation or feature availability blocks any mandatory operation, report M1 as incomplete.

### 7.3 Douyin and news research

> **Status Note (Owner Decision):** Automated Douyin research is **temporarily disabled** in Phase 1 (`internal/provider/douyin` returns `UNSUPPORTED`). Phase 1 research proceeds with International News (RSS) and operator-supplied references until an authorized Douyin source is enabled.

Use authorized access and public/permissioned research sources through the provider adapter or Antigravity's supported tools. Capture source URL, title, publisher/creator, observation time, publication time when known, observed engagement counts and evidence. Missing/private metrics remain null. Do not bypass regional restrictions, CAPTCHA, login restrictions, anti-bot or rate limits. Do not scrape personal data or download/repost videos without appropriate rights. If permitted automated Douyin access is unavailable, surface an integration blocker and support operator-supplied links as a temporary workflow (not full automated acceptance).

For military/economy/technology news, record event date separately from publication date; verify material claims against primary or multiple independent credible sources. Store citation-to-claim mappings and uncertainty. Research output proposes an original angle, not a fabricated trend. Deduplicate source URLs and similarity within/across channels. A source item is not automatically a publishable asset.

### 7.4 Telegram Bot API (mandatory Phase 1)

Use the official Bot API with owner-provided token. Prefer long polling (`getUpdates`) for VPS deployment without public webhook infrastructure; use a single poller and persist update offset after idempotent processing. Optional webhook mode requires HTTPS and secret-token verification; do not enable both modes simultaneously. Owner identity allowlist uses numeric Telegram user/chat IDs, not display names.

Reports include: morning plan/research proposals, per-item approval buttons, final media preview with caption/Page/schedule, actionable failure alerts, daily publishing/KPI summary. Use `sendMessage`, `sendPhoto`, `sendVideo` and inline keyboards as appropriate. Respect provider upload/message size limits; send an authenticated preview link or smaller preview derived from the original when necessary, and ensure CEO can inspect the full publication candidate before approval. Use short opaque callback IDs referencing DB records; validate user, revision and state server-side. Respond to callback queries and remove/disable stale buttons where possible. Revisions are requested through an explicit action followed by a correlated reason message. Do not expose tokens, credential paths or raw private logs in Telegram.

Suggested commands: `/status`, `/today`, `/pending`, `/channels`, `/pause`, `/resume`, `/report`, `/help`. Owner-only pause stops new publishing and generation; in-flight external jobs are reconciled, not blindly cancelled. Commands may inspect state but cannot circumvent approvals.

### 7.5 Facebook Graph API (mandatory Phase 1)

Use the official Meta Graph API, not browser-based publishing or Postiz. Configure a supported version explicitly; verify endpoint and permission requirements for that version during PoC. The owner supplies a Meta Developer App and completes an authorized Page login/token setup. A conventional OAuth flow is preferred; a securely entered owner-issued Page access token is acceptable for initial single-owner setup if supported. Support multiple connected Page IDs, per-Page credentials and capabilities. Validate account/Page association before saving or publishing.

Candidate permissions: `pages_show_list` (discover managed Pages), `pages_read_engagement`, `pages_manage_posts` (publication), and `read_insights` where appropriate for available metrics. Actual access also depends on Page tasks, app mode, access level, app review and relevant Meta policies. Request least privilege, do not promise review exemption or all metrics. Use Page tokens rather than user tokens for Page publishing where required. Securely manage token expiry/revocation and OAuth state; never expose secrets to agents or browser responses.

- Photo posts: use the versioned Page photo publishing flow with validated image and exact approved caption.
- Reels: use the versioned official Reels upload/processing/publish flow (typically initiate upload, transfer media, finish publication and verify status). Treat API success during upload as distinct from actual publication.
- Scheduling: MediaSwarm stores scheduled UTC times and invokes publishing at due time; do not depend on native scheduled Reels support. If a native schedule is added later, reconcile it with local state.
- Publication receipts store Page ID, internal attempt ID, remote video/post ID, status, publish time, permalink if available and sanitized response. Duplicate prevention uses one logical publication per workflow/revision, transactional attempt creation and reconciliation before retrying uncertain requests.
- Analytics: retrieve authorized and supported post/Page metrics, preserve metric names and reporting windows, store null for unsupported values. Never invent reach, revenue or audience geography.

Live acceptance: discover/connect owner-managed test Page, publish one approved image and one approved Reel, verify actual post IDs and platform status, and collect at least one supported insight or record why the account has no eligible insight. Connect the five production Pages and verify their individual permissions before rollout. Test expiry/revocation, ambiguous network timeout and wrong-Page protection.

## 8. Production and editorial pipeline

### 8.1 Structured outputs

All agent outputs must satisfy a versioned JSON schema. An invalid result is not an approved deliverable. Use bounded repair attempts, then block for human review. Suggested core schemas:

- `ResearchProposal`: channel_id, topic, angle, format, locale, source_refs, rationale, evidence, rights_risk, proposed_publish_at.
- `ContentBrief`: proposal_revision_id, title, script, caption, hashtags, scene list, reference_artifact_ids, source_refs, disclosures.
- `Scene`: index, purpose, duration_seconds, image/video prompt, narration, subtitle text, media source and provenance.
- `QualityReport`: revision_id, factual checks, rights status, technical checks, issues, pass/fail, review notes.
- `PublicationPayload`: channel_id, page_id, final_revision_id, artifact_ids/hashes, caption, locale, publish_at, disclosures.

### 8.2 Media assembly

Store original generated assets separately from derived outputs. Validate size, type, dimensions, duration, actual codecs and hashes with file inspection/ffprobe, not extension alone. Use FFmpeg for crop/scale/pad, scene concatenation, audio mixing, subtitle burn-in and thumbnails. Prefer 9:16, 1080x1920 final Reels where input quality supports it, H.264/AAC MP4 as a practical default, and 4:5 or 1:1 photo variants per channel. These are internal target defaults, not universal Meta limits; validate against the configured Graph API version. No watermark removal intended to disguise source ownership. Preserve original aspect when necessary and do not upscale low-quality content misleadingly.

Narration/TTS is provider-neutral. Muse audio or an authorized non-Python TTS tool/provider may be used; do not introduce mandatory paid TTS. For an optional narration tool, test English and Mexican Spanish pronunciation and licensing. Keep subtitles synchronized and editable as SRT. If narration is required by a configured channel but unavailable, block rather than publish a broken result.

### 8.3 Quality control

QC has deterministic checks plus an editorial agent review. Require sources, rights evidence, locale checks, appropriate AI disclosures, no misleading claims or impersonation, and format checks. News items use credible source material and avoid presenting synthetic battlefield/economic imagery as documentary evidence. The operator may request revisions; cannot override a hard technical or access-control failure. Version each artifact and retain review results.

## 9. Persistence and task execution

### 9.1 SQLite logical schema

Use forward SQL migrations with schema versioning, foreign keys, indexes and WAL/busy timeout where suitable. Short transactions only; do not hold a DB transaction during external I/O. Store UTC timestamps, stable IDs and explicit status enums. The following is a logical schema, not a final SQL migration.

| Table | Key fields / responsibility |
| --- | --- |
| `companies` | id, name, timezone, settings, status |
| `departments` | id, company_id, key, name, manager_agent_id |
| `agents` | id, department_id, role, instructions_version, provider, capabilities, status |
| `channels` | id, company_id, topic, locale_config, schedule_config, daily_target, enabled |
| `provider_connections` | id, provider, secret_ref, health, capabilities, checked_at |
| `channel_connections` | channel_id, platform, external_page_id, credential_ref, capability_snapshot |
| `daily_runs` | id, channel_id, local_date, target, state; unique channel/date |
| `workflows` | id, daily_run_id, channel_id, state, version, next_action_at |
| `tasks` | id, workflow_id, agent_id, type, status, priority, attempts, run_after, lease_owner, lease_until |
| `task_attempts` | id, task_id, attempt_no, provider_job_id, result/error, started/finished_at |
| `sources` | id, canonical_url, publisher, observed_at, published_at, metadata, rights_notes |
| `workflow_sources` | workflow_id, source_id, purpose/claim_refs |
| `content_revisions` | id, workflow_id, kind, parent_id, revision_no, payload_json, digest, created_at |
| `artifacts` | id, revision_id, storage_key, sha256, mime, size, media_metadata, provenance |
| `approvals` | id, workflow_id, gate, revision_id, digest, decision, operator_id, decided_at, reason |
| `publications` | id, workflow_id, final_revision_id, channel_id, schedule_at, state, remote_ids |
| `publication_attempts` | id, publication_id, attempt_no, request_id, phase, remote_id, outcome |
| `insights` | id, publication_id/channel_id, metric, value, period, collected_at |
| `usage_records` | id, provider, task_id, usage_type, observed_amount, unit, recorded_at; nullable values |
| `events` | sequence, aggregate_type, aggregate_id, event_type, payload, created_at |
| `notification_outbox` | id, destination, dedupe_key, payload_ref, delivery_state, next_attempt |
| `telegram_updates` | update_id, received_at, processing_state; unique update_id |
| `callback_actions` | opaque_id, approval_target, allowed_actor, expires_at, consumed_at |
| `audit_log` | id, actor_type, actor_id, action, resource_id, result, timestamp |
| `users` / `sessions` | operator identity, hashed credentials/session tokens, expiry, revocation |

Enforce uniqueness on publication workflow/revision, external Page mappings where appropriate, daily runs, callback/update IDs and outbox dedupe keys. Use optimistic versions on workflow transitions; transactionally append an event and enqueue next work. Persist immutable approved revisions; editing creates a new revision. Encrypt secrets outside normal plaintext configuration, with a master key provided independently of the DB and protected on disk. Use retention policies for transient artifacts/logs; never delete pending/approved content, publication receipts or necessary evidence without explicit operator action.

### 9.2 Durable queue

- Atomically claim due tasks, set lease owner/expiry, heartbeat while running, and persist result before acknowledging. A lease is not proof that an external side effect did not occur.
- Recover expired leases on restart. For external creation/publishing, reconcile with saved correlation and remote state before retrying. If the result cannot be confirmed, enter `PUBLISH_UNKNOWN` or a blocked generation state; manual review is safer than duplication.
- Default provider concurrency: Antigravity 1, Muse 1, publisher 1 per Page; configurable. Use separate bounded pools for local FFmpeg and network calls. Queue depth/backpressure prevents unbounded memory and disk use.
- Retry only transient errors, exponential backoff with jitter and provider retry hints. Suggested max 3 attempts per stage (configurable); no retry storm for auth, quota, policy or bad input. Quota wait can resume only when permitted; do not count repeated quota failures as successful tasks.
- Approval wait is durable and consumes no worker. CEO pause and shutdown stop accepting new side effects, cancel safe work and checkpoint external operations.

## 10. HTTP API and realtime events

Use `/api/v1` JSON endpoints. Conventional REST status codes; error payload includes `code`, human-readable `message`, `request_id` and safe validation details. Paginate collections with stable cursors. Mutations validate ownership, expected revision and input bounds. Use idempotency keys for start/approve/retry operations. Do not expose provider credentials or unrestricted execution endpoints.

| Method and path (relative to `/api/v1`) | Purpose |
| --- | --- |
| `POST /auth/login`, `POST /auth/logout`, `GET /auth/me` | Owner authentication |
| `GET /setup`, `GET /providers` | Setup requirements and health |
| `POST /providers/{kind}/connect`, `POST /providers/{kind}/test` | Authorized provider configuration and capability test |
| `POST /providers/{kind}/disconnect` | Revoke local connection and pause dependent jobs |
| `GET /company`, `PATCH /company` | Company settings |
| `GET /departments`, `POST /departments`, `PATCH /departments/{id}` | Department configuration |
| `GET /agents`, `POST /agents`, `PATCH /agents/{id}` | Roles/instructions/provider configuration |
| `GET /channels`, `POST /channels`, `PATCH /channels/{id}` | Channel configuration |
| `POST /channels/{id}/connect`, `POST /channels/{id}/test` | Page connection and capability probe |
| `POST /channels/{id}/runs`, `GET /runs` | Start authorized research batch, list runs |
| `GET /workflows`, `GET /workflows/{id}` | Workflow list/detail |
| `GET /workflows/{id}/revisions`, `GET /workflows/{id}/events` | Revision and audit timeline |
| `POST /workflows/{id}/approvals` | Approve/reject/revise exact pending revision |
| `POST /workflows/{id}/retry`, `POST /workflows/{id}/cancel` | Operator recovery controls |
| `GET /tasks`, `GET /tasks/{id}` | Task state and sanitized logs |
| `GET /artifacts/{id}`, `GET /artifacts/{id}/content` | Authenticated artifact info/download |
| `GET /publications`, `POST /publications/{id}/reconcile` | Publication records and uncertain outcomes |
| `GET /analytics`, `GET /usage`, `GET /reports/daily` | Available performance and usage |
| `POST /company/pause`, `POST /company/resume` | Operational controls |
| `GET /health/live`, `GET /health/ready` | Process and DB readiness (safe details) |
| `GET /events` | Cursor-based persisted events |
| `GET /events/ws` | Authenticated WebSocket projection (Phase 2) |

Provider-specific login completion/callback routes may be added as needed using official flows. For Phase 1, polling REST state is sufficient for the minimal UI. Establish the event contract now. Suggested event envelope:

```json
{
  "sequence": 123,
  "type": "task.started",
  "occurred_at": "2026-12-09T05:00:00Z",
  "workflow_id": "wf_123",
  "channel_id": "ch_1",
  "agent_id": "ag_1",
  "task_id": "task_1",
  "payload": {"stage": "research"}
}
```

Event types: `task.queued`, `task.started`, `task.completed`, `task.failed`, `task.retry_scheduled`, `workflow.transitioned`, `approval.requested`, `approval.decided`, `artifact.created`, `generation.submitted`, `generation.completed`, `publication.scheduled`, `publication.confirmed`, `publication.unknown`, `provider.health_changed`, `company.paused`. Never include secrets or private model reasoning in events. The 3D office consumes factual execution events, not model chain-of-thought.

## 11. Web admin and setup experience

The first release must expose a small, functional admin UI. Do not spend Phase 1 implementing a game-like office.

| Screen | Required actions |
| --- | --- |
| Setup | Initialize owner, connect providers, test capabilities, identify blockers |
| Overview | Company status, daily target versus confirmed publications, pending approvals, provider health, recent errors |
| Channels | Connect, configure, enable/pause Pages, locale, timezone, windows, quotas |
| Company | Department and agent roles, instructions, capabilities, provider preferences |
| Workflow | Filter by channel/state/date, inspect task history, sources, media and approvals, retry/reconcile |
| Approvals | Exact proposal or final revision, approve/reject/revise (same core service as Telegram) |
| Providers | Connection status, last successful probe, supported operations, quota/usage if available, re-auth |
| Reports | Confirmed publications, available insights, failures, usage, daily reports |
| Settings | Operator account, pause/resume, retention and operational limits |

On first boot, create the owner through a secure local bootstrap mechanism; no default username/password. Start in paused mode until required capabilities have been verified, channel configuration is valid and the owner explicitly starts the company. A provider connection screen must distinguish configured, authenticated and live-tested states. A smoke test must clearly state whether it consumes generation quota or publishes anything; require explicit approval for side effects. Do not expose an authenticated provider browser directly to the public network.

Phase 2 extends this UI with the office scene. It does not replace working operational controls with decorative game interactions.

## 12. Configuration and deployment

### 12.1 Configuration contract

Prefer a small typed configuration file, environment overrides and an encrypted credential store. Environment variable names below are MediaSwarm's own proposed configuration, not external provider variables. Validate configuration at startup; redact secret values. Document all values in `.env.example` and `configs/example.yaml`; no real secrets in either.

| Variable | Proposed default / meaning |
| --- | --- |
| `MEDIASWARM_HTTP_ADDR` | `0.0.0.0:8080` inside the application container |
| `MEDIASWARM_PUBLIC_URL` | Operator-provided HTTPS URL, if required |
| `MEDIASWARM_DATA_DIR` | `/var/lib/mediaswarm` |
| `MEDIASWARM_DB_PATH` | `<data-dir>/mediaswarm.db` |
| `MEDIASWARM_MASTER_KEY_FILE` | Mounted secret file; mandatory for persistent encrypted credentials |
| `MEDIASWARM_AGY_BIN` | `agy` (verified installation, not auto-downloaded at job time) |
| `MEDIASWARM_CHROME_BIN` | Supported Chrome/Chromium executable, if the Muse driver needs it |
| `MEDIASWARM_FFMPEG_BIN` / `MEDIASWARM_FFPROBE_BIN` | `ffmpeg` / `ffprobe` |
| `MEDIASWARM_META_API_VERSION` | Required supported Graph API version, verified and pinned during M1 |
| `MEDIASWARM_TELEGRAM_MODE` | `polling` |
| `MEDIASWARM_TELEGRAM_OWNER_ID` | Owner's numeric Telegram user ID |
| `MEDIASWARM_TELEGRAM_CHAT_ID` | Allowed private chat ID |
| `MEDIASWARM_AGY_CONCURRENCY` | `1` |
| `MEDIASWARM_MUSE_CONCURRENCY` | `1` |
| `MEDIASWARM_MAX_STAGE_ATTEMPTS` | `3` |
| `MEDIASWARM_MAX_QC_REVISIONS` | `2` |
| `MEDIASWARM_LOG_LEVEL` | `info` |

Provider credentials and sessions should be configured via authorized setup flows and stored securely; support file-based secrets for deployment automation. Avoid passing secrets in process arguments. Per-channel targets, schedules, instructions and budget limits belong in persisted domain settings rather than environment variables.

### 12.2 Deployment target

One Docker Compose application service with a persistent data volume and secrets, no mandatory database/broker/media gateway container. Build the Go binary and React static assets using multi-stage build. Include only supported, licensed and necessary runtime executables. The Antigravity CLI and browser installation/authentication path must be verified in M1. If a provider requires a supported host or isolated service, keep the core single-repository and document the deviation; do not remove the provider or introduce Python to force one container.

```sh
# Target commands; implement these before advertising them as supported.
cp .env.example .env
# Provision the master-key secret using the documented bootstrap procedure.
docker compose build
docker compose up -d
docker compose ps
docker compose logs -f mediaswarm
```

Bind the host port to loopback by default; access setup via SSH forwarding or a properly authenticated HTTPS reverse proxy. Expose only the web interface as needed; no open SQLite, debug or CDP ports. Use a non-root runtime and supported browser sandbox. Do not use privileged mode, host Docker socket, broad host mounts or `--no-sandbox` as an undocumented workaround. Establish CPU/memory limits after measuring VPS behavior. Configure restart policy, health check and graceful stop timeout. A container restart must not lose task history or approval state.

Suggested admin CLI commands (implementation target):

```sh
mediaswarm serve
mediaswarm migrate up
mediaswarm doctor
mediaswarm backup --output /backups/mediaswarm-backup
```

`doctor` reports required binaries, disk capacity, DB migration state, safe configuration status and provider readiness. It must not generate media, consume model quota or publish without explicit opt-in.

### 12.3 Backup and recovery

Use SQLite's supported online backup mechanism or a consistent stopped snapshot; do not copy only the main DB file from an active WAL database. Back up DB, immutable artifact files and required configuration. Handle secret key/profile backups separately, encrypted, under operator control. Restore into an isolated paused instance; recheck authorization and reconcile pending external jobs before resuming. Document restore testing and retention. Keep published receipts and approval audit history.

## 13. Security and operational guarantees

- Single-owner Phase 1: owner session required for all sensitive admin operations, secure password hashing, session revocation, secure cookies, CSRF protection where needed, bounded login attempts. TLS for remote access. No shared/default credentials.
- Least privilege: agent capabilities are explicitly scoped; a research or creative agent cannot publish, change settings, access secret storage or execute unrestricted shell commands. Provider instructions and external content are untrusted, including prompt-injection attempts embedded in websites or source material.
- Approval is enforced by the Go domain service and publisher, not by prompt wording or the UI. Validate immutable revision digest and Page ID immediately before the external publication call. Telegram and web use the same service.
- Validate all external URLs, filenames, MIME types and upload sizes. Restrict outbound media downloads to authorized provider origins; guard against SSRF and unsafe redirects. Resolve storage paths safely and never allow archive extraction or relative paths to escape the data root.
- Use per-job working directories and restricted process permissions. Treat generated files as untrusted data, not executable code. Use fixed FFmpeg/CLI argument templates; sanitize captions and UI rendering; avoid shell injection and unbounded subprocess output.
- Keep provider credentials out of source control, telemetry, event payloads, prompts, previews and logs. Mask sensitive fields, restrict file permissions and encrypt credential material. Maintain a documented re-auth/revocation flow. Use approved Google/Meta/Muse authorization mechanisms only.
- Provider limitations are hard constraints. No CAPTCHA solver, rate-limit evasion, unauthorized account pool rotation or platform-policy bypass. If a service cannot be integrated compliantly, explicitly block that feature and M1 as applicable.
- Audit every approval, operator action, provider connection change, task transition and publication attempt. Do not log private model reasoning. Support sanitized diagnostics and owner-visible errors.

## 14. KPI, budget and reporting

### 14.1 Business and operational metrics

| Metric | Definition |
| --- | --- |
| Daily target | Configured posts per channel per channel-local day |
| Published | Count confirmed by Facebook, not merely scheduled/submitted |
| Target attainment | Confirmed published / target; no inflated counts from retries |
| Approval wait | Time from request to human decision |
| Production duration | Time from Gate 1 approval to final preview (record blocked intervals separately) |
| Publish success | Confirmed publications / attempted logical publications |
| Revision count | Number of new proposal/final revisions |
| Provider usage | Actual reported units per provider/account; null when unavailable |
| Reach, views, engagement | Supported Graph API metrics with collection time and reporting window |
| Cost | Observed additional spend, if available; estimates must be labeled separately |

Daily Telegram report groups results by channel and lists approved, waiting, scheduled, published, failed and blocked items; includes available analytics, provider health and usage, plus source-backed suggested improvements. Never claim target-country reach, virality or monetization from posting time alone.

### 14.2 Resource control

KPI target is 5–10 items/day, not a guaranteed throughput promise. Start with one Page and one item/day, then five Pages at one item/day, then increase to two only after observing stability and quota. The daily target is a soft business target, not a reason to bypass approvals or publish low-quality content. The scheduler skips missed jobs safely and reports backlog rather than flooding a Page after downtime.

Use per-provider concurrency limits, bounded queue depth, daily media job limits, capped revisions and a configurable operator-defined budget. If the service exposes usage counters, record measured consumption and its unit; do not convert arbitrary provider tokens to currency or estimate remaining video capacity without measured samples. If balance is unknown, show unknown and enforce conservative job-count limits. Do not buy more credits or use a paid fallback automatically. Production has no local AI video model or GPU requirement; FFmpeg CPU/disk/network performance still needs measurement.

The target incremental subscription cost is zero using the owner's existing AI Pro, Muse allocation and VPS. This does not guarantee no future cost. Rights licensing, quota, provider feature changes, storage and bandwidth may affect feasibility. Present a blocker and request a decision when a proposed change adds cost.

## 15. Repository structure and implementation rules

```text
mediaswarm/
├── cmd/mediaswarm/main.go
├── internal/
│   ├── app/                  # composition root, lifecycle
│   ├── config/
│   ├── auth/
│   ├── company/
│   ├── department/
│   ├── agent/
│   ├── channel/
│   ├── task/
│   ├── workflow/
│   ├── scheduler/
│   ├── approval/
│   ├── event/
│   ├── research/
│   ├── production/
│   ├── publishing/
│   ├── analytics/
│   ├── notification/
│   ├── provider/
│   │   ├── antigravity/       # official CLI executor, auth, result parser
│   │   ├── muse/              # native Go gateway; driver, jobs, artifacts
│   │   ├── douyin/            # authorized research
│   │   ├── news/
│   │   ├── telegram/
│   │   └── facebook/
│   ├── media/ffmpeg/
│   ├── storage/
│   ├── database/
│   └── server/               # HTTP routes, middleware, API DTOs
├── web/
│   ├── package.json
│   └── src/
│       ├── components/
│       ├── features/
│       ├── dashboard/
│       └── office/           # Phase 2 only
├── assets/branding/logo.png
├── migrations/
├── configs/example.yaml
├── scripts/                  # shell/Go helpers only; no Python
├── tests/                    # fixtures and opt-in live tests
├── docs/
│   ├── ARCHITECTURE.md
│   ├── PROVIDERS.md
│   ├── DEPLOYMENT.md
│   └── decisions/
├── .github/workflows/
├── .env.example
├── .gitignore
├── Dockerfile
├── compose.yaml
├── Makefile
├── go.mod
├── go.sum
├── README.md
├── SPEC.md
├── THIRD_PARTY_NOTICES.md
└── LICENSE
```

The tree is a target, not a mandate to create empty packages. Organize `internal/` as a domain-first Modular Monolith using pragmatic layering (introduce controllers, services, repositories, or interfaces only when they provide meaningful separation; avoid pass-through layers and premature abstractions). Use explicit constructor injection from `internal/app`, keep SQL in repositories, keep HTTP/Gin in controllers, and isolate external protocols in `internal/provider/*`. See `RULE_MUST_FOLLOW.md` for full engineering and Git workflow standards.

### 15.1 Git and delivery workflow

- Work from `develop`; inspect existing repository history and conventions before introducing changes. If the repository is new, establish `main` and `develop` deliberately.
- Use small, coherent feature/fix commits consistent with repository history; if none exists, adopt Conventional Commits. Do not create one huge commit containing the whole product. Do not push or merge without the owner's authorization.
- Implement a vertical slice per milestone. Keep builds/tests passing between commits. Run formatting, lint/vet, Go tests, frontend build and migrations where applicable before calling a milestone complete.
- Record actual test commands and results. Keep `SPEC.md` updated when an approved design changes; track live blockers separately. Never delete failing tests, replace real adapters with fake success, or mark unchecked integrations complete.

## 16. Testing strategy and acceptance criteria

### 16.1 Automated tests

| Category | Minimum checks |
| --- | --- |
| Domain unit tests | Valid/invalid state transitions, channel ownership, approval digest, revision invalidation, quotas, timezones/DST, deduplication |
| SQLite integration | Migrate empty and existing DB, transactions, lease recovery, duplicate claims, outbox idempotency, backup/restore |
| Provider contracts | CLI JSON parsing/error handling, timeout/cancellation; Muse driver fixture parsing, job recovery; Graph API upload errors; Telegram callbacks and stale updates |
| Media tests | FFmpeg assembly, file validation, aspect/codec/size checks, unsafe path rejection |
| HTTP/security | Authentication, CSRF where applicable, owner-only actions, wrong-channel access, secret redaction, SSRF defenses |
| End-to-end with fixtures | Full state machine, both approvals, reject/revise, schedule, retry, publish reconciliation, restart during approval |
| Frontend | Type checking, build, setup states, workflow and approval interactions |
| Docker | Build from clean checkout, migrations, start/restart, persistent data, readiness, non-root process |

Mocks and fixtures are legitimate for CI, never evidence that a live provider works. Live tests require explicitly supplied credentials and are opt-in; they must not publish or consume generation quota in normal CI. Use an owner-controlled test Page, clearly identified test content and approval records.

### 16.2 Required live smoke tests (M1)

- [ ] Antigravity official CLI runs on the chosen VPS deployment with supported account authentication; a real prompt returns a valid machine-readable result.
- [ ] Antigravity account remains usable after restart or the supported re-authentication flow is documented and tested; no required paid Gemini API.
- [ ] Muse native Go driver creates and downloads a real image, text-to-video clip and image-to-video clip with owner authorization.
- [ ] Muse job status and failure handling are verified, including recovery after an interrupted wait. No Python runtime or paid gateway is required.
- [ ] Telegram bot sends a message and accepts a genuine authorized inline callback; unauthorized/stale actions are rejected.
- [ ] Research obtains at least one real authorized Douyin source and one verified international news proposal with citations.
- [ ] Meta connection discovers or validates an owner-managed Page and its capabilities; record missing access or app-review requirements.
- [ ] Record upstream versions, entitlement/automation constraints, actual sample usage and open issues in `docs/PROVIDERS.md`.

### 16.3 Phase 1 Definition of Done

- [ ] A clean deployment starts and persists state using documented instructions; no Python application/runtime, Postiz or mandatory paid gateway.
- [ ] Owner setup connects Antigravity, Muse, Telegram and Facebook, displays accurate live readiness and permits re-authentication.
- [ ] Five configurable Pages are connected and independently verified; initial channel topics, locales and targets can be edited.
- [ ] A scheduled research batch finds real sources, produces a structured proposal and sends a real Telegram report.
- [ ] Gate 1 approval triggers content generation; rejection or missing approval does not trigger generation.
- [ ] Real Muse image/video outputs are downloaded and processed; QC and source evidence are persisted.
- [ ] Final preview shows actual artifacts, caption, Page and schedule; Gate 2 is independently recorded.
- [ ] At least one approved photo and one approved Reel are actually published on the authorized test Page(s); store and verify remote IDs. A separate controlled rollout verifies each production Page.
- [ ] Unapproved, rejected, cancelled or modified-after-approval content cannot publish; wrong-Page actions fail closed.
- [ ] Restart during either approval wait resumes correctly; duplicate callbacks do not repeat work; ambiguous publish outcomes reconcile without duplicate posts.
- [ ] Owner receives a daily Telegram summary based on actual events; authorized analytics are available where supported, unavailable values are explicitly reported.
- [ ] Logs, errors, limits, backup/recovery and pause/resume controls work. A seven-day pilot measures actual throughput/usage and evaluates the 5–10 item/day target without asserting it is guaranteed.
- [ ] Mandatory integration live tests pass and evidence is documented. Unavailable required integrations block release acceptance, even if the rest of the application builds.

Phase 2 is complete when the 3D office projects real persisted company/task events, can reconnect without losing state, and supports task inspection without replacing the core workflow or exposing sensitive data.

## 17. Branding

Use the exact owner-supplied logo: a compact white geometric M/swarm mark on a dark rounded-square icon. Place the unchanged provided PNG at `assets/branding/logo.png`. The supplied raster is 71 × 77 pixels; use it as the approved visual reference and initial icon, not as a high-resolution print master. A future vector recreation requires a separate owner-approved design task. Do not substitute the earlier hub-and-spoke network logo or change the mark without approval.

Proposed UI identity: dark navy/charcoal surfaces, white primary text, restrained indigo accent, neutral grayscale, clear status indicators. Prefer simple, professional control surfaces in Phase 1. Office scene styling can evolve separately. Typography recommendation: Inter for UI, Space Grotesk for wordmark if useful; not a hard runtime dependency.

Repository and application name: **MediaSwarm**. Tagline: **One company. Infinite agents.** `mediaswarm.ai` is a candidate domain only; registration and trademark clearance are not verified. Proposed project license: Apache-2.0, subject to the owner's confirmation and compatible third-party notices. MIT-licensed ported Muse code must preserve upstream notices; Tiny Office is a design reference only until usage permission is established.

## 18. Implementation order and initial coding-agent handoff

1. Inspect the actual repository, existing branches, build files and docs. Preserve the current README and approved logo. Do not assume that a target package already exists.
2. Bootstrap the Go module, SQLite migrations, basic server/health route, configuration, test infrastructure and compose target. Create the initial engineering decision records.
3. Prioritize M1: verify the official Antigravity CLI authentication and output path, inspect `muse2api` at a pinned commit, build the native Go gateway for actual authorized image/video operations, then run the Telegram and Meta capability probes and authorized research PoC. Document real results and blockers. Never hard-code user secrets.
4. Build the persisted workflow, queue and approval service. Connect real provider adapters to one complete test-channel vertical slice; run unit and fixture tests for both approval gates and failure/restart cases.
5. Complete media/QC, Telegram previews, real photo/Reels publication and reconciliation. Connect the rest of the Pages only after one authorized end-to-end run works.
6. Finish basic admin UI, reports, operational controls, deployment docs, backups and live acceptance. Pilot at conservative volume and record actual quota/throughput.
7. Begin Phase 2 3D office only after Phase 1 passes the required functional gates or the owner explicitly revises the roadmap. Keep Phase 2 code and design independent of provider-specific UI.

The coding agent must implement actual functionality rather than merely generate a design document. If a live test requires credentials or owner intervention, build the compliant integration path and document the exact missing input; report the test as pending rather than fabricating success. Keep changes incremental and preserve buildability. This specification takes precedence over illustrative earlier conversations when they conflict; new product decisions require explicit owner approval.

## 19. References and verification notes

Technical references checked during specification preparation (2026-12-09). Public documentation establishes supported interfaces, not the owner's actual account access or successful deployment.

- Google Antigravity CLI headless mode: <https://antigravity.google/docs/cli/headless/>
- Google Antigravity CLI reference: <https://antigravity.google/docs/cli/reference/>
- Antigravity installation/authentication: <https://antigravity.google/docs/install/?tab=cli>
- Muse gateway reference and MIT license: <https://github.com/www222fff/muse2api>
- Muse reference architecture: <https://github.com/www222fff/muse2api/blob/main/docs/ARCHITECTURE.md>
- Muse upstream verification backlog: <https://github.com/www222fff/muse2api/blob/main/TODO.md>
- Telegram Bot API: <https://core.telegram.org/bots/api>
- Meta Graph API Page reference: <https://developers.facebook.com/docs/graph-api/reference/page/>
- Meta Page feed publishing: <https://developers.facebook.com/docs/graph-api/reference/page/feed/>
- Meta Video API documentation: <https://developers.facebook.com/docs/video-api/>
- Tiny Office design reference: <https://github.com/iNATS/tiny-office>

**Unresolved release blockers:** real Antigravity account headless auth and entitlement on the VPS; permitted and working Muse generation (including image-to-video) and actual quota; permitted automated Douyin access; owner-controlled Meta app and five Page permissions; lawful media sources; packaging of required binaries; measured throughput. No live tests against the owner's accounts were performed when drafting this specification.
