# Sideband Roadmap

## Phase 1: MVP — Making & Taking Calls (Complete)
- [x] Go project scaffold, config loader, and pure-Go SQLite (WAL) store
- [x] SIP Registrar (UDP/TCP/TLS), MD5 Digest auth, multi-contact binding, per-IP auth rate limiter
- [x] B2BUA call engine with multi-device forking and CDR logging
- [x] Anchored RTP relay with symmetric RTP NAT traversal
- [x] Embedded STUN/TURN server (`pion/turn/v4`)
- [x] Browser WebRTC softphone (`/phone`) over JSON-WebSocket
- [x] Admin Console (`/`) for Extensions, Trunks, Inbound/Outbound Routes, Locations, and Standalone Voicemail Boxes

---

## Milestone 1: Core Calling, Trunking & Numbering
* [x] User extensions & non-user/location destinations, each assignable to **Standalone Voicemail Boxes**
* [x] **Twilio Elastic SIP Trunking** + **Yealink SBC / Router-Mode** trunk support *(Note: Sideband's built-in STUN/TURN + TLS/SRTP + symmetric RTP also allows remote Yealink phones to register directly without a local SBC)*
* [x] Outbound routes & rules, **E.164 normalization**, and **allowed/blocked country codes**
* [x] **Inbound CID rules** & **inbound CID blacklist/rejection**
* [x] **Codec selection & ordering** (G.711 PCMU/PCMA, G.722 pass-through; *Opus & G.722 transcoding tracked in Priority 3 below*)
* [x] Network configuration (static public IP vs. STUN discovery, interface binding)

## Milestone 2: Call Routing, Audio & Mid-Call Features
* [x] **Departments** & **Office Hours / Holidays** (location-aware schedules)
* [x] **Audio Prompts** library & **Music on Hold (MOH)**
* [x] **Ring Groups** (simultaneous & hunt strategies, timeout, overflow to standalone VM)
* [x] **Digital Receptionist / IVR** (DTMF menus, prompt playback, invalid/timeout routing)
* [x] **Call Queues** (FIFO/round-robin, agent login/pause/wrap-up, overflow)
* [x] **Mid-Call Controls (Transfer):** Blind & Attended **Transfer** (`REFER` / `Replaces`)
* [x] **Mid-Call Controls (Advanced):** **Call Parking** (`*70`/`*701`-`*709`), **Call Conferencing / Dial-in Conference Rooms** (`*800`-`*809`), **Whisper & Barge** (`*56`/`*55`)
* [x] **Dial Codes & System Parameters** (`*97` voicemail retrieval, `*70` park, `*800`-`*809` conf, `*55`/`*56` barge/whisper)

## Milestone 3: Provisioning, Templates & Directory
* [x] **Yealink SIP Phone Auto-Provisioning** + **Phone Templates** (supporting T54W and other models, `/prov/{mac}.cfg`)
* [x] **Provider Templates** (Twilio, etc.), **Gateway Templates** (Yealink SBC), and **Email Templates**
* [x] **Company Phone Books** (Yealink XML/remote directory `/directory/yealink.xml` + `/api/phonebook`)

## Milestone 4: Hardening, Access Control & Certificates
* [x] Automated **ACME / Let's Encrypt** certificates for SIPS (TLS) & WSS (WebRTC)
* [x] **IP Blacklist / Whitelist** & **SIP anti-hacking protections** (scanner detection, auto-ban)
* [x] **Admin Console IP restriction**

## Milestone 5: Recording, S3 Storage, Reporting & Operations
* [x] **S3-Compatible Storage (DigitalOcean Spaces / Cloudflare R2):**
  * Call Recording metadata & pure-Go SigV4 S3 uploader
  * Automated System Backups (SQLite DB to local/S3)
  * Data Retention policies (prune old CDRs, audit logs, event logs)
* [x] **Reporting & Analytics:** 30-day call stats (inbound/outbound/internal, answered/missed/blocked, avg duration)
* [x] **Operations:** Audit Logs, Event Logs, and **Browser VoIP / WebRTC Connectivity & Echo Test** (`/voip-test`)
* [x] **Unified Role-Based Interface:** Combine the WebRTC Softphone and Admin Console into a single unified UI with **Roles & Permission Levels** (`system_owner`, `system_admin`, `location_admin`, `supervisor`, `receptionist`, `user`) scoping which admin functions are visible

## Milestone 6: Integrations & Specialized Add-ons
* [ ] **Microsoft 365 (M365):**
  * Entra ID SSO
  * Group-filtered user-to-extension sync (auto-create users, exclude Servicing/specific Entra groups + manual exclusion overrides)
  * Microsoft Teams presence sync
* [ ] **Faxing:** Consolidate legacy fax vendors *(Note: Twilio retired Programmable Fax; options to evaluate later include Telnyx / Sinch / Bandwidth / Phaxio Fax APIs or native SIP T.38 UDPTL per RFC 3362)*

---

## Cross-Cutting Goal: IETF RFC & Standards Compliance
* [x] Ensure core protocols, media formats, and network technologies with a published RFC meet specification (see [RFC Compliance Matrix](rfc-compliance.md) — remaining partial item: `RFC 3551` G.722 transcoding)

---

## Prioritized Remediation & Feature Backlog

### Priority 1: Security & Auth Hardening
* [x] Wrap unauthenticated mutating/data web routes (`/phones/create`, `/phones/delete`, `/templates/phone/create`, `/templates/email/create`, `/phonebook/create`, `/phonebook/delete`, `/api/status`, `/api/parked`, `/api/parked/pickup`, `/api/phonebook`) with `requireAuth` / `requirePerm`
* [x] Separate hashed web passwords (`bcrypt`/`argon2`) from `SIPSecret` and use constant-time comparison
* [x] Add HTTP `/login` brute-force rate limiting
* [x] Set `Secure: true` on `sideband_session` cookie when HTTPS/ACME is active
* [x] Add 2FA/MFA (TOTP / WebAuthn) for web login

### Priority 2: Core Call Handling & Logic Fixes
* [x] **Emergency 911:** Detect emergency patterns, override outbound trunk CID with `Location.EmergencyCID`, and send admin/receptionist emergency alerts
* [x] **Hold Music (MOH):** Play MOH to the held party on SIP `re-INVITE` / `UPDATE` (`sendonly`/`inactive`)
* [x] **Early Media:** Relay `183 Session Progress` SDP/RTP from Leg B to Leg A
* [x] **Call Queues & Callbacks:** Implement `ring_all` strategy in `executeCallQueue`, fix `tryNextCallback` two-leg bridging, and use negotiated `call.LegAOffer.DTMFPT` for callback DTMF opt-in
* [x] **Voicemail & Email Templates:** Add `*97` PIN prompt, DTMF menu (next/prev/delete/save), and multi-message playback; support `PCMA` in `executeVoicemail`; wire `EmailTemplate` rendering (`voicemail`)
* [x] **Hot-Desking Outbound:** Use the logged-in hot-desk user's extension/CID for outbound calls from a hot-desked phone
* [x] **Additional PBX Dial Features:** Directed call pickup (`*8`/`*20<ext>`), intercom/paging (`*90`/`*91`), unconditional forward toggle (`*72`/`*73`), dialable speed-dial codes (`/api/speeddials`, `*<code >`), and Whisper-compatible voicemail transcription (`[stt]`)

### Priority 3: Media & Codecs (Circle Back)
* [x] Implement `libopus` (`cgo` on Linux) / Opus codec negotiation & bridging (`opus_linux.go` + `!cgo` stub)
* [x] Add pure-Go `G.722` (ITU-T G.722 SB-ADPCM) decoding/encoding for IVR prompts, voicemail recording, call recording, and conference mixing
* [x] Add stereo dual-channel (Leg A/B) call recording (`SaveStereoWAV`) and compressed G.711 WAV (`SaveCompressedG711WAV`)

### Priority 4: Provisioning, Integrations & Operations (Later)
* [x] Add vendor phone templates (Poly, Grandstream, Cisco MPP, Snom, Fanvil), SIP PnP (`Event: ua-profile`) + `/prov/rps`, and SIP `NOTIFY check-sync` remote reboot/re-provision (`/phones/sync`)
* [ ] Add CRM integrations, outbound call-event webhooks, and API-key authenticated REST API *(On hold)*
* [ ] Add mobile softphone push notifications (APNs / FCM) *(On hold)*
* [ ] Add multi-node clustering / HA failover / shared state store *(On hold)*
