# MediaSwarm M1 — Provider Integration & Live Verification Status

> **Security Note:** Never commit tokens, chat IDs, Page IDs, or private credentials to this file or anywhere in the repository.

## Current Provider Status (2026-12-09)

| Provider | Package | Implementation Status | Verification Status | Notes |
|---|---|---|---|---|
| **Telegram Bot API** | `internal/provider/telegram` | Functional + Unit-tested | **Live Verified** | `getMe`, `sendMessage` (inline keyboard), `getUpdates` callback reception, and offset acknowledgement verified live against owner private chat. |
| **Facebook Graph API** | `internal/provider/facebook` | Functional (Photo + Capability Probe, `v27.0`) | **Live Connection Verified** (Publish pending owner approval) | Token permissions (`pages_show_list`, `pages_read_engagement`, `pages_manage_posts`, `read_insights`) and Page node (`?fields=id,name` on `v27.0`) verified live. Reels upload & live test-post publish remain pending explicit owner approval. |
| **Google Antigravity (`agy`)** | `internal/provider/antigravity` | Functional + Unit-tested | **Installed (`v1.5.27`), Live Auth Pending** | Official `agy` CLI installed on VPS; headless invocation verified to prompt Remote SSH OAuth (`Authentication required`). Requires owner interactive `agy` login. |
| **FFmpeg / ffprobe** | `internal/media/ffmpeg` | Functional + Unit-tested | **Installed on VPS** | System `ffmpeg` and `ffprobe` installed for real media probing and 9:16 Reel assembly. |
| **Muse Native Go Gateway** | `internal/provider/muse` | Contract + Safe Download + Unit-tested | **Blocked / Pending Upstream Driver** | Upstream `www222fff/muse2api` pinned at `e316a463756422d078cd30e493306ed86247e3a9` in `THIRD_PARTY_NOTICES.md`. Concrete production driver awaits owner confirmation of Muse service URL & login session. |
| **International News (RSS)** | `internal/provider/news` | Functional + Unit-tested | **Ready** | Standard RSS/Atom citation extraction and URL deduplication ready. |
| **Douyin Research** | `internal/provider/douyin` | Fails closed (`AUTH_REQUIRED`) + Operator URL helper | **Blocked** | No authorized automated Douyin source configured; operator-supplied URLs supported as compliant interim input. |

## Remaining Owner Actions to Complete M1 Acceptance

1. **Antigravity CLI Login:** SSH into the VPS and run `agy` once to complete the Remote SSH OAuth code exchange with the Google AI Pro account, then run:
   ```sh
   agy -p 'Return a JSON object with a status field equal to ok.' --output-format json
   ```
2. **Muse Service Confirmation:** Confirm the target Muse service URL and authorized login method so the native Go driver can be completed and live-tested for text-to-image, text-to-video, and image-to-video.
3. **Facebook Live Publish Test:** Select the designated test Page and explicitly authorize one test photo + one test Reel publish.
4. **Credential Rotation:** Rotate any previously exposed Telegram or Meta tokens before production rollout and store new values strictly in unversioned `.env` / secret files.
