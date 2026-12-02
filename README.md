# Sideband PBX

**Sideband** is an open, self-hosted IP PBX built from scratch in **Go**, designed as a clean, single-binary alternative to 3CX for organizations running 1,000+ extensions, multiple locations, desk phones, and browser WebRTC clients.

## Why Sideband?
* **Single-system codebase:** No wrapping or patching external PBX config files—all B2BUA call control, registration, dialplan, and routing live in one Go binary.
* **No wasted extensions:** Voicemail boxes are standalone entities that attach directly to Users, Ring Groups, Call Queues, or IVRs without burning dummy extension numbers.
* **Zero Node/npm bloat:** The Admin Console and WebRTC Softphone are embedded directly into the Go binary using standard templates, Alpine.js, and native browser WebRTC.

## Current Status (Phase 1 MVP)
* **SIP Server & Registrar:** UDP, TCP, and TLS (`sipgo`) with MD5 Digest authentication, multi-device contact forking, and per-IP failed-auth rate limiting.
* **Full B2BUA + Anchored RTP:** Bridges SIP-to-SIP (G.711 PCMU/PCMA pass-through), WebRTC-to-SIP, and SIP trunks (e.g., Twilio) with symmetric RTP NAT handling.
* **Built-in STUN/TURN:** Embedded `pion/turn/v4` server for WebRTC NAT traversal.
* **Embedded SQLite (WAL):** Pure-Go `modernc.org/sqlite` persistence for extensions, locations, standalone voicemail boxes, trunks, routes, and CDRs.
* **Web Admin & Softphone:** Built-in web UI at `/` and browser WebRTC phone at `/phone`.

## Quick Start

### Prerequisites
* **Go 1.24+** (pure-Go build on Windows or Linux; no `gcc`/`cgo` required for Phase 1).

### Build & Run
```powershell
go build ./cmd/sideband
.\sideband.exe
```

On first launch, Sideband creates `sideband.db` and seeds:
* Location: `HQ`
* Standalone Voicemail Box: `General Reception VM`
* Extensions: `1001` (secret `secret1001`) and `1002` (secret `secret1002`)

Open:
* **Admin Console:** `http://localhost:8080`
* **WebRTC Softphone:** `http://localhost:8080/phone`

You can test a call immediately by opening `/phone` in two browser tabs (registering `1001` and `1002`), or by pointing a SIP softphone (e.g., MicroSIP) at `127.0.0.1:5060`.

## Configuration
Sideband reads an optional `sideband.json` file (or `-config path`) and supports environment variable overrides:

| Env Variable | Default | Description |
| :--- | :--- | :--- |
| `SIDEBAND_HTTP_ADDR` | `:8080` | Admin UI & WebRTC WebSocket listen address |
| `SIDEBAND_SIP_UDP_ADDR` | `:5060` | SIP UDP listen address |
| `SIDEBAND_SIP_TCP_ADDR` | `:5060` | SIP TCP listen address |
| `SIDEBAND_SIP_TLS_ADDR` | `:5061` | SIP TLS listen address |
| `SIDEBAND_EXTERNAL_IP` | *(auto)* | Public IP advertised in SIP/SDP when behind NAT |
| `SIDEBAND_TURN_ADDR` | `:3478` | Embedded STUN/TURN UDP listen address |
| `SIDEBAND_DB_PATH` | `sideband.db` | SQLite database file path |
| `SIDEBAND_AUTH_RATE_LIMIT` | `30` | Failed SIP auth attempts/min before 5-min IP block |

## Documentation
* [Architecture Overview](docs/architecture.md)
* [Feature Roadmap](docs/roadmap.md)
