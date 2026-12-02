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
* [ ] User extensions & non-user/location destinations, each assignable to **Standalone Voicemail Boxes**
* [ ] **Twilio Elastic SIP Trunking** + **Yealink SBC / Router-Mode** trunk support *(Note: Sideband's built-in STUN/TURN + TLS/SRTP + symmetric RTP also allows remote Yealink phones to register directly without a local SBC)*
* [ ] Outbound routes & rules, **E.164 normalization**, and **allowed/blocked country codes**
* [ ] **Inbound CID rules** & **inbound CID blacklist/rejection**
* [ ] **Codec selection & ordering** (G.711 PCMU/PCMA, G.722, and Linux `cgo` `libopus` bridge)
* [ ] Network configuration (static public IP vs. STUN discovery, interface binding)

## Milestone 2: Call Routing, Audio & Mid-Call Features
* [ ] **Departments** & **Office Hours / Holidays** (location-aware schedules)
* [ ] **Audio Prompts** library & **Music on Hold (MOH)**
* [ ] **Ring Groups** (simultaneous & hunt strategies, timeout, overflow to standalone VM)
* [ ] **Digital Receptionist / IVR** (DTMF menus, prompt playback, invalid/timeout routing)
* [ ] **Call Queues** (FIFO/round-robin, agent login/pause/wrap-up, overflow)
* [ ] **Mid-Call Controls:** Blind/attended **Transfer** (`REFER`), **Call Parking**, **Call Conferencing**, **Dial-in Conference Rooms**, **Whisper & Barge**
* [ ] **Dial Codes & System Parameters** (`*97` voicemail, park orbits, forward toggles)

## Milestone 3: Provisioning, Templates & Directory
* [ ] **Yealink SIP Phone Auto-Provisioning** + **Phone Templates** (supporting T54W and other models)
* [ ] **Provider Templates** (Twilio, etc.), **Gateway Templates** (Yealink SBC), and **Email Templates**
* [ ] **Company Phone Books** (Yealink XML/remote directory + WebRTC softphone lookup)

## Milestone 4: Hardening, Access Control & Certificates
* [ ] Automated **ACME / Let's Encrypt** certificates for SIPS (TLS) & WSS (WebRTC)
* [ ] **IP Blacklist / Whitelist** & **SIP anti-hacking protections** (scanner detection, auto-ban)
* [ ] **Admin Console IP restriction**

## Milestone 5: Recording, S3 Storage, Reporting & Operations
* [ ] **S3-Compatible Storage (DigitalOcean Spaces / Cloudflare R2):**
  * Call Recording offload
  * Automated System Backups (SQLite DB + configs + audio prompts)
  * Data Retention policies (offload CDRs, audit logs, event logs)
* [ ] **Reporting & Analytics:** Inbound/outbound logs, extension stats, ring group stats, call queue stats, agent stats
* [ ] **Operations:** Audit Logs, Event Logs, Email Alerts, System Monitoring

## Milestone 6: Integrations & Specialized Add-ons
* [ ] **Microsoft 365 (M365):**
  * Entra ID SSO
  * Group-filtered user-to-extension sync (auto-create users, exclude Servicing/specific Entra groups + manual exclusion overrides)
  * Microsoft Teams presence sync
* [ ] **Faxing:** Inbound/outbound faxing via programmable Fax API (e.g., Twilio Fax) to consolidate legacy fax vendors
