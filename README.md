# Sideband PBX

**Sideband** is an open, self-hosted IP PBX built from scratch in **Go**, designed as a clean, single-binary alternative to 3CX for organizations running multi-location extensions, desk phones, SIP trunks, and browser WebRTC clients.

## Why Sideband?
* **Single-binary Go codebase:** B2BUA call control, SIP registrar, media relay, dialplan, STUN/TURN, and web UI all run in one pure-Go executable—no external Asterisk/FreeSWITCH config generation.
* **Standalone Voicemail Boxes:** Voicemail boxes are independent entities that attach to Users, Ring Groups, Call Queues, or IVRs without burning dummy extension numbers.
* **Zero Node/npm bloat:** The End-User Workspace, Admin Console, and WebRTC Softphone are embedded directly in the Go binary (`//go:embed` + Alpine.js + native browser WebRTC).

## Features
* **End-User Workspace & Softphone:**
  * Left app rail with **Team** (location filter & click-to-call), **Calls** (personal CDR history & callback), **Panel** (live calls & agent status with Whisper/Barge), **Contacts** (personal & company phone book), **Voicemail** (browser audio playback & delete), and **Settings** (profile, VM PIN, call forwarding, and ringtone audition).
  * **Auto-registering WebRTC Softphone** flyout drawer that opens automatically on incoming calls, with US ringback (`440+480 Hz`) and selectable Web Audio ringtones.
  * **Watermelon Sorbet Dark / Light Theme** with color-blind accessible status shapes.
* **SIP Server, Registrar & B2BUA:**
  * UDP, TCP (`:5060`), and TLS (`:5061`) via `sipgo` with MD5 Digest auth, multi-device contact forking, and per-IP rate limiting / scanner blocking.
  * Anchored RTP & SDES-SRTP media relay, plus embedded `pion/turn/v4` STUN/TURN (`:3478`).
* **Call Handling & Routing:**
  * **SIP Trunks** (Twilio Elastic SIP Trunking UDP/TLS/SRTP presets, Yealink/Branch SBC gateways, and Unmapped DID Default fallback to Extension/Ring Group/IVR/Queue).
  * **Outbound Routes** (prefix pattern, exact length, extension filter, strip/prepend, priority, and fallback trunk; automatically overridden by DID-pinned trunks when calling from a trunk-pinned DID).
  * **Ring Groups**, **Digital Receptionists (IVRs)**, **Call Queues**, **Conference Rooms** (weekly auto-rotating PINs), **1-to-1 DIDs** (with team outbound DID inheritance and trunk pinning), **Locations** (timezone, office/break/holiday schedules, and time-based DID routing), and **Filters** (CID Blacklist, CID Redirection, and grouped International Dialing Rules).
* **Provisioning, Reports & Operations:**
  * Yealink auto-provisioning (`/prov/<mac>.cfg`) and XML directory (`/directory/yealink.xml`).
  * Role-based access control (`system_owner`, `system_admin`, `location_admin`, `supervisor`, `receptionist`, `user`).
  * Call statistics, call recordings, live wallboard, audit/event logs, SQLite WAL persistence, and local/S3 backups.

## Quick Start

### Prerequisites
* **Go 1.27+** (pure-Go build on Windows or Linux; no `gcc`/`cgo` required).

### Build & Run
```powershell
go build ./cmd/sideband
.\sideband.exe
```

On first launch, Sideband creates `sideband.db` and `sideband.toml`, and seeds:
* Location: `HQ` (`01`)
* Standalone Voicemail Box: `General Reception VM` (PIN `1234`)
* Extensions: `1001` (`system_owner`, secret `secret1001`) and `1002` (`user`, secret `secret1002`)

Open:
* **Workspace & Admin Console:** `http://localhost:8080` (or `https://localhost:8080` when `acme_domain` is configured)
* **Standalone WebRTC Softphone:** `/phone`

## Configuration
Sideband stores settings in `sideband.toml` (auto-created on first launch and editable from **Admin → Settings**). Pass `-config path/to/sideband.toml` to use a custom config path.

## Documentation
* **[Sideband PBX Wiki (Admin & User Guide)](docs/wiki/README.md)**
  * [Users, Extensions, Roles & Locations](docs/wiki/users-and-locations.md)
  * [Trunks, DIDs, Call Routing & Filters](docs/wiki/call-routing-and-trunks.md)
  * [Phones, Auto-Provisioning & WebRTC Softphone](docs/wiki/phones-and-provisioning.md)
  * [Feature Codes, Voicemail, Recording & Operations](docs/wiki/dial-codes-and-features.md)
* [Technical Requirements & Expectations](docs/requirements.md)
* [RFC & Standards Compliance Matrix](docs/rfc-compliance.md)
* [Hardware Profiles & Sizing Reference](docs/hardware-profiles.md)
* [Firewall & Port Reference](docs/firewall-ports.md)
* [Architecture Overview](docs/architecture.md)
* [Feature Roadmap](docs/roadmap.md)
