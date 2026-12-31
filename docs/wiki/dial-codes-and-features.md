# Feature Codes, Voicemail, Recording & Operations

---

## 1. Feature & Dial Codes Reference

| Dial Code | Feature | Description |
| :--- | :--- | :--- |
| `*97` | Voicemail Retrieval | Enter your mailbox PIN to listen to, navigate, save, or delete voicemails. |
| `*98` | Record VM Greeting | Record a custom voicemail greeting (up to 60s) and assign it to your mailbox. |
| `*70` / `700` | Park Call | Transfer an active call to `*70` or `700` to park it in the next free local orbit (`701`–`709`). |
| `*701`–`*709` | Local Park Pickup | Retrieve a parked call from orbit `701`–`709` at your Primary Location. |
| `*70<site><n>` | Cross-Site Park Pickup | Retrieve orbit `70<n>` at another site (e.g., `*70021` for site `02`, orbit `701`; requires Multi-Location Access). |
| `*800`–`*809` | Conference Rooms | Dial into a PIN-protected conference bridge. |
| `*8` | Group Call Pickup | Pick up any currently ringing call. |
| `*20<ext>` | Directed Call Pickup | Pick up a ringing call on a specific 4-digit extension (e.g., `*201002`). |
| `*72<target>` | Enable Call Forward | Forward unanswered calls to `<target>` (extension or external number). |
| `*73` | Disable Call Forward | Clear call forwarding on your extension. |
| `*90<ext>` | Intercom | Auto-answer intercom call to a 4-digit SIP desk phone (`Call-Info: answer-after=0`). |
| `*91<rg>` | Paging Group | Auto-answer page to all members of Ring Group `<rg>`. |
| `*55<ext>` | Call Barge | Join an active call on `<ext>` with two-way audio (requires `supervisor`+ role). |
| `*56<ext>` | Call Whisper | Coach `<ext>` on an active call without the remote caller hearing (requires `supervisor`+ role). |
| `*45` | Queue Agent Login/Out | Toggle your Call Queue agent status between Available and Logged Out. |
| `*46` | Queue Agent Pause | Toggle your Call Queue agent status between Available and Paused. |
| `*77<ext>` | Hot-Desk Login | Log into a shared desk phone as 4-digit extension `<ext>` (outbound calls/CID use `<ext>`). |
| `*78` | Hot-Desk Logout | Log out of a hot-desked phone and revert to its native extension. |
| `*<code>` | Speed Dial | Dial any personal or system-wide speed-dial code configured in **Settings → Speed Dials**. |

---

## 2. Standalone Voicemail Boxes & Transcription (STT)

Voicemail boxes are independent entities that can be attached to an **Extension**, **Ring Group**, **Call Queue**, or **IVR** without consuming extension numbers.

* **Email Delivery (`[smtp]`):** Configure SMTP in **Admin → Settings → Network / SMTP** and customize templates under **Templates → Email Templates**. Mailboxes support `none`, `notify_only`, `attach_keep`, and `attach_delete`.
* **Voicemail Transcription (`[stt]`):** Configure any OpenAI Whisper-compatible endpoint (`stt_url`, `stt_api_key`, `stt_model`) in **Admin → Settings**. New voicemails are automatically transcribed and included in the Web UI and voicemail notification emails.

---

## 3. Call Recording, S3 Storage & Backups

* **S3-Compatible Object Storage:** Configure AWS S3, DigitalOcean Spaces, or Cloudflare R2 under **Admin → Settings → Storage**. Sideband uses pure-Go SigV4 signing with no external SDKs.
* **Call Recording:**
  * System-wide recording requires S3 storage to be configured.
  * Audio streams to temporary files on disk during the call (preventing unbounded RAM growth) and uploads to S3 on hangup.
  * Per-extension policy (`Off`, `All Calls`, `External Calls Only`) controls whether users can toggle recording on demand or whether it is locked on.
* **Backups & Retention:**
  * **Run Backup** creates a consistent, WAL-safe SQLite snapshot via `VACUUM INTO` in `backups/` and uploads it (along with `sideband.toml`) to S3 when configured.
  * **Data Retention** prunes CDRs, Audit Logs, and Event Logs older than the configured retention window (default `90` days).

---

## 4. Security & Access Control

* **SIP Protection:** Per-IP auth rate limiting (`auth_rate_limit_per_min`), automatic blocking of known toll-fraud scanner User-Agents (`friendly-scanner`, `sipvicious`, etc.), and IP allow/block rules under **Admin → Security**.
* **Web Console Protection:**
  * `admin_allow` IP rules restrict Web Console access by CIDR (loopback is always allowed).
  * Login brute-force rate limiting (10 failures per 5-minute window per IP).
  * Bcrypt web passwords (`POST /api/me/password`) and TOTP 2FA (`POST /api/me/totp/*`).
  * `HttpOnly`, `SameSite=Lax`, and automatic `Secure` session cookies under HTTPS/ACME.
* **Offline Self-Hosting:** All Web Console assets (including Alpine.js) are embedded directly inside the Go binary with zero runtime CDN dependencies.
