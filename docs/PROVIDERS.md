# MediaSwarm M1 — Provider Integration & Live Verification Status

> **Security Note:** Never commit tokens, chat IDs, Page IDs, Page names, or private credentials to this file or anywhere in the repository.

## Current Provider Status (2026-12-09)

| Provider | Package | Implementation Status | Verification Status | Notes |
|---|---|---|---|---|
| **Telegram Bot API** | `internal/provider/telegram` | Functional + Unit-tested | **Live Verified** | `getMe`, `sendMessage` (inline keyboard), `getUpdates` callback reception, and offset acknowledgement verified live against owner private chat. |
| **Google Antigravity (`agy`)** | `internal/provider/antigravity` | Functional + Unit-tested (`v1.5.27` JSON envelope) | **Live Verified** | Official `agy` (`v1.5.27`) authenticated on VPS with owner Google AI Pro session. Headless `agy -p ... --output-format json` verified live; parser handles `conversation_id`, `status`, markdown-fenced `response`, and `usage` token counters. |
| **Facebook Graph API** | `internal/provider/facebook` | Functional + Unit-tested (`v27.0` Photo, 3-step Reels, Reconcile, Insights) | **Live Verified** | Live verified on `v27.0` against owner-designated test Page: Page node probe (`?fields=id,name`), Photo upload (`/photos`), 3-step Reels upload (`/video_reels` `start` → `rupload` binary → `finish` + status reconciliation to `published`), and Insights (`post_media_view`). |
| **FFmpeg / ffprobe** | `internal/media/ffmpeg` | Functional + Unit-tested | **Live Verified** | System `ffmpeg` and `ffprobe` installed on VPS and verified generating compliant 1080x1920 H.264/AAC MP4 Reels accepted by Facebook Graph API `v27.0`. |
| **International News (RSS)** | `internal/provider/news` | Functional + Unit-tested | **Ready** | Standard RSS/Atom citation extraction and URL deduplication ready. |
| **Muse Native Go Gateway** | `internal/provider/muse` | Functional (headless Chromium CDP driver, encrypted session store, extension-compatible `/admin/accounts`) + Unit-tested | **Text-to-Image Live Verified** (Video blocked by account plan) | Session import, AES-256-GCM persistence across restarts, restart job reconciliation (`OUTCOME_UNKNOWN`), and live Text-to-Image generation (WebP `1:1` and `4:5` verified via `ffprobe`) all passed on VPS. Text-to-Video / Image-to-Video remain blocked until an account with video entitlement is connected. Upstream pinned at `e316a463756422d078cd30e493306ed86247e3a9` in `THIRD_PARTY_NOTICES.md`. |
| **Douyin Research** | `internal/provider/douyin` | Fails closed (`AUTH_REQUIRED`) + Operator URL helper | **Blocked** | No authorized automated Douyin research source configured; operator-supplied URLs supported as compliant interim input. |

## Remaining Owner Inputs to Complete M1 Acceptance

1. **Muse Live Verification:** Connect the owner's logged-in `muse.ai` session (see below), then generate one image, one text-to-video and one image-to-video clip and validate the downloaded files.
2. **Douyin Research Source (Optional / Interim Operator URLs):** Provide an authorized Douyin research feed/source if automated Douyin trend polling is required in Phase 1; otherwise Douyin remains gated behind operator-supplied reference URLs.
3. **Credential Rotation:** Rotate any previously exposed Telegram or Meta tokens before production rollout and keep live secrets strictly in unversioned environment files.

## Muse session connection (muse2api Cookie Import extension)

MediaSwarm exposes the same endpoint the extension uses, `POST {gateway}/admin/accounts`, protected by the single-owner Bearer token (`MEDIASWARM_ADMIN_TOKEN`). No Python gateway is involved.

| Extension field | Value |
|---|---|
| Gateway URL | Base URL of MediaSwarm, e.g. `http://127.0.0.1:8080` (reach a remote VPS through an SSH tunnel: `ssh -L 8080:127.0.0.1:8080 <vps>`) |
| Admin Key | `MEDIASWARM_ADMIN_TOKEN` |
| Account label | Any name; importing the same label again reconnects and replaces the session |

Behavior:

- The import is validated against `muse.ai/api/session` before it is stored; expired, missing-core-cookie or rejected sessions are refused.
- Sessions are stored AES-256-GCM encrypted (`muse-sessions.enc`, mode 0600) with a master key from `MEDIASWARM_MASTER_KEY_FILE` (auto-generated at `<data dir>/master.key`, mode 0600, when unset). Cookie values are never returned (masked) or logged.
- A keepalive renews the session every 10 minutes; an expired or rejected session reports `AUTH_REQUIRED` until the extension is run again.
- Owner verification endpoints: `GET /admin/accounts`, `POST /admin/accounts/:id/renew`, `POST /admin/muse/jobs`, `GET /admin/muse/jobs/:id`.
- Requires `chromium` on the host (`MEDIASWARM_CHROME_BIN` optional). The DevTools port is bound to `127.0.0.1` only (`MEDIASWARM_MUSE_CDP_PORT`, default 19210).
- Whether automated use of a personal `muse.ai` session is permitted by its terms is the owner's responsibility; the driver does not bypass login challenges, CAPTCHA or quota.
