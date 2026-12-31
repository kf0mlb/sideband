# Trunks, DIDs, Call Routing & Filters

Sideband's call engine is a full **SIP B2BUA** (Back-to-Back User Agent) with anchored RTP/SRTP media. Every external call terminates on Sideband as Leg A and originates a new Leg B.

---

## 1. SIP Trunks

Configure SIP trunks under **Admin → Call Handling → Trunks**. Built-in presets are provided for:
* **Twilio Elastic SIP Trunk** (UDP `:5060` or TLS `:5061` with SDES-SRTP)
* **Yealink / Branch SBC Gateway** (TCP `:5060`, `is_sbc_gateway=true`)

### Key Trunk Fields
* **Origination CIDRs:** Comma-separated IPs/CIDRs trusted for inbound trunk calls (e.g., Twilio signaling IP ranges).
* **Secure RTP (SDES-SRTP):** Enables `RTP/SAVP` with `a=crypto` negotiation on trunk legs.
* **Default CID:** Final fallback Caller ID if neither the calling extension nor its Location specifies one.
* **Unmapped DID Default (`Default Dest Type` / `ID`):** Fallback destination (`Extension`, `Ring Group`, `IVR`, `Call Queue`) when an inbound call arrives on a DID not mapped in **DIDs** or **Inbound Routes**.

---

## 2. DIDs (Direct Inward Dialing)

DIDs map external phone numbers **1-to-1** to a single inbound target:
* `Extension`
* `Ring Group`
* `IVR (Digital Receptionist)`
* `Call Queue`
* `Conference Room`
* `Location` (evaluates the location's Open / Break / Closed / Holiday schedule before routing)

### Outbound Caller ID Pool & Precedence
Users automatically inherit a permitted outbound DID pool consisting of:
1. DIDs directly assigned to their Extension,
2. DIDs assigned to any **Ring Group** or **Call Queue** they belong to,
3. Their Extension's `OutboundCID` or `AssignedDID`.

When placing an outbound call, Sideband resolves Caller ID in this order:
1. **Explicit Softphone Selection** (`from_did` chosen in the WebRTC Softphone dropdown, validated against the user's permitted pool)
2. **Permitted Pool / Extension `OutboundCID` → `AssignedDID`**
3. **Primary Location `DefaultCallerID`**
4. **Trunk `DefaultCID`**

*(Emergency calls `911`/`933`/`112` bypass this order and always use `Location.EmergencyCID`.)*

### DID-Pinned Trunk Routing
If the resolved outbound DID has a **Trunk** pinned in **Call Handling → DIDs**, Sideband routes the call exclusively through that trunk (disabling cross-trunk failover). Otherwise, Sideband evaluates **Outbound Routes** by priority.

---

## 3. Outbound Routes

Under **Admin → Call Handling → Outbound Routes**, routes are evaluated in ascending `Priority` order and match on:
* **Prefix Pattern** (e.g., `1`, `011`, or `*`)
* **Number Length** (optional exact digit count, e.g., `10` or `11`)
* **From Extensions** (optional comma-separated extension filter)

Each route can **strip** leading digits, **prepend** a prefix, select a **Primary Trunk**, and optionally specify a **Failover Trunk** if the primary trunk fails.

---

## 4. Call Handling Entities

* **Ring Groups:** Ring multiple member extensions using `simultaneous` or `hunt` (sequential) strategies with a configurable ring timeout, optional entry announcement/TTS, and overflow to a **Standalone Voicemail Box**.
* **Digital Receptionists (IVRs):** Play an audio prompt or TTS greeting, collect a DTMF digit (`0`–`9`), and route to an extension, ring group, queue, IVR, conference room, voicemail box, or hangup. Unanswered menus fall through to the configured timeout destination.
* **Call Queues:** Hold callers with Music on Hold (MOH) and distribute calls to available agents (`ring_all` or `round_robin`) with max wait timeout, optional forced call recording, and **DTMF `1` Queue Callback** opt-in.
* **Conference Rooms:** Dial-in audio bridges (`*800`–`*809` or assigned DID) with a 6-digit PIN that auto-rotates weekly (or on demand via **Rotate PIN**).

---

## 5. Filters (Security & Toll-Fraud Prevention)

Under **Admin → Call Handling → Filters**:
* **CID Blacklist:** Rejects inbound trunk calls matching blocked caller ID patterns with SIP `603 Decline` and logs a `blocked` CDR.
* **Inbound CID Rules:** Redirects calls from specific caller IDs (and optional DIDs) directly to a chosen destination, bypassing normal DID/IVR routing.
* **International Dialing (Country Rules):** Allow-list of permitted destination country codes (e.g., `+1` US/Canada) evaluated against E.164-normalized outbound numbers to prevent toll fraud.
