# Technical Requirements & Expectations

This document outlines the software, codec, network, and hardware requirements for building, deploying, and operating **Sideband**.

---

## Software Requirements

### Runtime (Production Server)
* **Operating System:** Windows or Linux (`amd64` / `arm64`). Sideband compiles to a single pure-Go binary with no `cgo` or external runtime dependencies.
* **Database:** Embedded SQLite in WAL mode (`modernc.org/sqlite`). No external database server is required.
* **Client Browser (Web Softphone & Admin UI):** A modern WebRTC-capable browser (Chrome, Edge, Firefox, or Safari).
* **Optional External Services & Integrations:**
  * **Local Text-to-Speech (TTS):** Uses `System.Speech` on Windows, or `espeak-ng` / `espeak` / `say` on Linux/macOS when generating spoken prompts locally.
  * **S3-Compatible Object Storage:** Required for **Call Recording**; optional for **Voicemails** and **Backups**.
  * **SMTP Server:** Optional, for email notifications and voicemail-to-email delivery.
  * **Let's Encrypt (ACME HTTP-01):** Requires inbound `80/TCP` reachable from the internet if automatic TLS certificates are enabled.

### Build-Time (From Source)
* **Go `1.27+`** (matching `go 1.27.4` in `go.mod`; pure-Go build with no `gcc`/`cgo` required).

---

## Audio Codecs

* **Active Codecs:**
  * `PCMU` (G.711 u-law, Payload Type `0`, 8 kHz)
  * `PCMA` (G.711 A-law, Payload Type `8`, 8 kHz)
  * `G722` (Payload Type `9`)
  * `telephone-event/8000` (RFC 2833 DTMF)
* **WebRTC Bridging:** WebRTC endpoints negotiate `PCMU` / `PCMA` for zero-transcoding RTP bridging with SIP trunks and phones.
* **Not Currently Supported:** `Opus` and `G.729` are not active.

---

## Network & Firewall Ports

Sideband requires SIP signaling, RTP media, STUN/TURN, and HTTP/HTTPS ports to be reachable according to your deployment topology. See the [Firewall & Port Reference](firewall-ports.md) for the full port table and NAT guidance:

* `8080/TCP` — Admin UI, Web Softphone, and REST/WebSocket API
* `80/TCP` — Let's Encrypt ACME HTTP-01 challenge (if enabled)
* `5060/UDP` & `5060/TCP` — SIP signaling (UDP/TCP)
* `5061/TCP` — SIP over TLS (SIPS)
* `3478/UDP` & `3478/TCP` — Built-in STUN/TURN server
* `10000–20000/UDP` — RTP/SRTP media streams

---

## Hardware Sizing Expectations

Because Sideband bridges RTP media directly without heavy transcoding (`PCMU`/`PCMA`/`G722`), CPU and memory usage stay modest even under concurrent call load.

| Tier | Typical Scale | CPU | RAM | Disk (SSD) | Network |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Small Office / Dev** | Up to ~25–50 extensions, ~10–15 concurrent calls | 2 vCPUs | 1–2 GB | 10–20 GB | ~100 kbps per call leg (~200 kbps per bridged call) |
| **Medium / Production** | 50–250+ extensions, ~25–75 concurrent calls (with WebRTC + SRTP + recording) | 4 vCPUs | 4 GB | 20–40 GB | Low-latency symmetrical broadband or datacenter uplink |

For device-specific benchmarks and capacity estimates (e.g., ZimaBoard 832), see [Hardware Profiles](hardware-profiles.md).
