# MediaSwarm M1 — Provider Integration & Live Smoke-Test Status

## Implemented Provider Contracts & Adapters

| Provider | Package | Status | Live M1 Acceptance |
|---|---|---|---|
| Google Antigravity (`agy`) | `internal/provider/antigravity` | Adapter + unit tests complete | Pending owner `agy` login on VPS |
| Muse Native Go Gateway | `internal/provider/muse` | Contract, origin allowlist, SHA-256 download + tests complete | Pending upstream `muse2api` pin + owner Muse session |
| Telegram Bot API | `internal/provider/telegram` | `getMe`, `sendMessage`, `getUpdates`, owner-only callback validation + tests complete | Pending Bot Token + Owner/Chat numeric IDs |
| Facebook Graph API | `internal/provider/facebook` | Page capability probe, photo upload, insights, error classification + tests complete | Pending Meta App + Test Page ID & token |
| International News (RSS) | `internal/provider/news` | RSS fetcher, citation metadata, URL deduplication + tests complete | Ready for configured RSS feeds |
| Douyin Research | `internal/provider/douyin` | Fails closed with `AUTH_REQUIRED` if unconfigured; supports operator-supplied URLs | Pending authorized Douyin source |

## Required Inputs for Live M1 Smoke Tests

1. **Antigravity:** Run `agy` login on the VPS with the owner's Google AI Pro account and verify `agy -p 'Return a JSON object with a status field equal to ok.' --output-format json`.
2. **Muse:** Confirm authorized browser/HTTP session credentials and pin the upstream `www222fff/muse2api` commit in `THIRD_PARTY_NOTICES.md`.
3. **Telegram:** Provide `MEDIASWARM_TELEGRAM_BOT_TOKEN`, `MEDIASWARM_TELEGRAM_OWNER_ID`, and `MEDIASWARM_TELEGRAM_CHAT_ID`.
4. **Facebook:** Provide a Meta Developer App, test Page ID, and Page access token (`pages_show_list`, `pages_read_engagement`, `pages_manage_posts`, `read_insights`).
