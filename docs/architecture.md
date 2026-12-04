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

## 3. Outbound Caller ID Precedence & DID-Pinned Trunk Routing

Inbound DIDs map **1-to-1** to a single target (`Extension`, `Ring Group`, `IVR`, `Call Queue`, `Conference Room`, or `Location`), while outbound calls derive a user's permitted Caller ID pool and pin the SIP trunk to the selected DID.

### Permitted Outbound DID Pool (`ListDIDsForExtension`)
A user's selectable outbound DIDs (shown in the WebRTC softphone dropdown and **My Settings → Default Outbound DID**) automatically include:
1. Any DID directly targeting their Extension,
2. Any DID assigned to a **Ring Group** or **Call Queue** they belong to,
3. Their Extension's profile `OutboundCID` or `AssignedDID`.

### Outbound Caller ID Resolution Precedence
When an extension places an outbound call (`connectLegB` → `dialSIPTrunk`):
1. **Explicit Softphone Selection (`from_did`):** If the user selects a DID in the WebRTC softphone dropdown before dialing, Sideband validates it against their permitted DID pool and uses it.
2. **Permitted Pool / Extension Profile (`OutboundCID` → `AssignedDID`):** If no explicit `from_did` is sent (e.g., from a desk phone), Sideband uses the first DID in `ListDIDsForExtension` (if any), or falls back to `Extension.OutboundCID` and then `Extension.AssignedDID`.
3. **Location Default (`Location.DefaultCallerID`):** Used if the extension has no DID or `OutboundCID` configured.
4. **Trunk Default (`Trunk.DefaultCID`):** Final fallback if neither the extension nor its location defines a Caller ID.

### DID-Pinned Trunk Selection
* If the resolved outbound DID is configured with a `TrunkID` in **Call Handling → DIDs**, Sideband **pins** the outbound call to that DID's SIP trunk (for example, routing a Twilio subaccount's DID exclusively out that subaccount's trunk) and disables cross-trunk failover.
* If the resolved DID has no pinned `TrunkID`, Sideband routes via the matching **Outbound Route**'s fallback trunk.

## 4. Codecs & Pure-Go Strategy
* **Phase 1 (Windows & Linux Pure Go):** G.711 (`PCMU`/`PCMA`) pass-through for SIP-to-SIP and WebRTC-to-SIP, requiring zero `cgo` dependencies.
* **Linux Production Enhancement:** A `cgo`-gated `libopus` transcoder will bridge wideband Opus WebRTC streams to G.711 SIP trunks/phones.
