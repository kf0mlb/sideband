# Sideband Architecture

## High-Level Components

```text
  [Yealink / SIP Phones] ──SIP (UDP/TCP/TLS)──┐
                                              ├──▶ [SIP B2BUA & Registrar] ◀──▶ [SQLite (WAL)]
  [Twilio SIP Trunk] ──────SIP (UDP/TCP/TLS)──┘              │
                                                             ▼
  [Browser WebRTC] ──WSS/JSON──▶ [WebRTC Hub] ──────▶ [Anchored RTP Relay]
                                 (pion/webrtc)        (Symmetric RTP / NAT)
                                      ▲
                                      │ ICE/STUN/TURN
                                 [pion/turn]
```

## 1. Full B2BUA with Anchored RTP
Every call terminates on Sideband as a **Leg A** dialog and originates a separate **Leg B** dialog:
* **Topology Hiding & NAT:** Internal phone IPs are never exposed to external SIP trunks. Symmetric RTP locks onto the actual NATed source `IP:Port` of incoming media packets.
* **Multi-Device Forking:** Calling an extension rings all registered SIP contacts and any connected WebRTC browser session simultaneously; the first leg to answer wins and the remaining branches are canceled.
* **WebRTC ↔ SIP Bridging:** Browser softphones connect over WebSocket (`/ws/phone`) using a lightweight JSON signaling protocol (`register`, `call`, `answer`, `reject`, `hangup`, `ice_candidate`), avoiding heavy client-side SIP-over-WS libraries.

## 2. Domain Model
* **Users & Extensions:** `User → Extension (with Location) → Multiple Devices`.
* **Locations:** Store site-specific timezone, default Caller ID, and E911 emergency Caller ID.
* **Standalone Voicemail Boxes:** Decoupled from user extensions so Ring Groups, Call Queues, and IVRs can route directly to a shared mailbox without consuming extension numbers.

## 3. Codecs & Pure-Go Strategy
* **Phase 1 (Windows & Linux Pure Go):** G.711 (`PCMU`/`PCMA`) pass-through for SIP-to-SIP and WebRTC-to-SIP, requiring zero `cgo` dependencies.
* **Linux Production Enhancement:** A `cgo`-gated `libopus` transcoder will bridge wideband Opus WebRTC streams to G.711 SIP trunks/phones.
