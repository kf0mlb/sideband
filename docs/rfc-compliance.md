# Standards & RFC Compliance Matrix

**Project Goal:** Ensure every protocol, media format, and network technology in Sideband that has a published IETF RFC meets specification.

This document tracks Sideband's compliance status across all implemented RFC-backed technologies, separating library-delegated behavior from Sideband's own implementation and listing concrete gaps to resolve.

---

## 1. SIP & Signaling (`internal/sip/`)

| RFC | Technology | Status | Notes & Known Gaps |
| :--- | :--- | :--- | :--- |
| **RFC 3261** | SIP Core (Registrar, B2BUA, Dialogs) | Compliant (Core) | Core parsing/transactions/dialogs delegated to `sipgo`. `handleRegister` supports per-Contact `;expires=`, `423 Interval Too Brief`, and `Date`/`Contact;expires=` in `200 OK`; `handleInvite` validates SDP before `180 Ringing` and handles in-dialog `re-INVITE`; `OnUpdate` (RFC 3311) & `OnPrack` (RFC 3262) registered; `OnOptions` returns `Allow`/`Accept`/`Supported`. |
| **RFC 2617 / 7616** | SIP Digest Authentication | Compliant | `Registrar.VerifyDigestRequest` supports `MD5` and `SHA-256`, enforces `nc` monotonicity (replay protection), `qop=="auth"`, `opaque` (when issued), `Request-URI` & `realm` matching, and single-use legacy nonces. |
| **RFC 3264 / 4566 / 8866** | SDP Offer/Answer | Compliant (Basic) | `ParseSDPAudioOffer` parses media-level `c=` precedence, `rtpmap`, `telephone-event` PT, and direction (`sendonly`/`recvonly`/`inactive`); `BuildSDPAudioAnswer` intersects codecs in offer order, echoes `telephone-event` PT, and mirrors direction per RFC 3264 §6.1. |
| **RFC 3515 / 3891 / 3892** | `REFER`, `Replaces`, `Referred-By` | Compliant (Core) | `handleRefer` sends `NOTIFY` (`Event: refer`, `message/sipfrag;version=2.0`) and honors `Refer-Sub: false` (RFC 4488); `handleInvite` supports standalone `INVITE` with `Replaces` header (RFC 3891 §3); `handleAttendedTransfer` parses `Replaces` `call-id`, `to-tag`, and `from-tag` and sends `BYE` to transferor dialogs. |
| **RFC 3581** | Symmetric Response Routing (`rport`) | Compliant (Basic) | Yealink templates enable `rport`, `sipgo` handles transport-level responses, and `resolveSourceAddr` honors `Via` `received`/`rport` parameters on `REGISTER`. |
| **RFC 4028** | Session Timers (`Session-Expires`) | Compliant (UAS) | `checkSessionTimerTooSmall` responds `422 Session Interval Too Small` (`Min-SE: 90`) when `< Min-SE`; `applySessionTimerHeaders` negotiates `Supported: timer`, `Require: timer`, and `Session-Expires` (`refresher=uas`) on `INVITE`, `re-INVITE`, and `UPDATE` `200 OK` responses. |
| **RFC 3325 / 3323** | `P-Asserted-Identity` / `Privacy` | Compliant | `handleInvite` extracts `P-Asserted-Identity` and `Privacy: id/user`; `dialSIPTrunk` emits `P-Asserted-Identity` and masks `From` as `Anonymous` + `Privacy: id` when privacy is requested. |
| **RFC 3263** | Locating SIP Servers (DNS NAPTR/SRV) | Compliant (SRV) | `resolveSIPTarget` performs `_sips._tcp`, `_sip._tcp`, and `_sip._udp` DNS SRV resolution with RFC 2782 Priority/Weight sorting (`sortSRVRecords`) for outbound trunk dialing and inbound source matching. |
| **RFC 3261 §26 / 5630** | SIPS / SIP over TLS | Compliant (Basic) | TLS listener (`:5061`) enforces `MinVersion: tls.VersionTLS12`, `respondLegASDP` preserves `sips:` scheme and `;transport=tls` `Contact`. |
| **RFC 6665 / 4235 / 3842** | `SUBSCRIBE`/`NOTIFY` (BLF & MWI) | Compliant (Basic) | `BLFManager.newDialogNotify` sends in-dialog `NOTIFY` with `From`/`To` tags, `Call-ID`, incrementing `CSeq`, `Subscription-State: active;expires=...`, and `terminated;reason=timeout` on `Expires: 0`. |

---

## 2. Media, RTP & Codecs (`internal/media/`)

| RFC | Technology | Status | Notes & Known Gaps |
| :--- | :--- | :--- | :--- |
| **RFC 3550 / 3551** | RTP / RTCP & A/V Profile | Compliant (Core) | `PlayPCMU` uses `crypto/rand` for SSRC/seq/ts; `RTPPayload` validates `V=2`, `CC`, `X` extension, and `P` padding; `OpenSIPLegA`/`B` bind odd-port (`port+1`) RTCP sockets and relay RTCP/SRTCP between legs. |
| **RFC 3711 / 4568** | SRTP & SDES-SRTP | Compliant (Core) | Crypto delegated to `pion/srtp/v3`; `ParseSDESCryptoOffer` validates `AES_CM_128_HMAC_SHA1_80`, rejects unsupported MKI requirements, echoes matched `a=crypto:` tag, and `readRTCPLoop` encrypts/decrypts SRTCP. |
| **RFC 4733 (2833)** | DTMF `telephone-event/8000` | Compliant | `ParseRFC4733DTMF` supports negotiated PT, full RTP header parsing (`RTPPayload`), and Flash (`16`); `DTMFDeduplicator` suppresses redundant `E=1` retransmissions (RFC 4733 §2.5.1.4). |
| **RFC 3551** | Audio Codecs (`PCMU`, `PCMA`, `G722`) | Compliant | `PCMU` (PT `0`), `PCMA` (PT `8`), and pure-Go ITU-T `G722` (PT `9`) are decoded/recorded/mixed via `DecodeAudioPayload`; Linux `cgo` builds also support `Opus` (PT `111`). |
| **RFC 3362** | SIP T.38 Fax (`udptl t38`) | Compliant (Pass-Through) | `ParseSDPAudioOffer` and `BuildSDPT38Answer` negotiate `m=image <port> udptl t38` and `a=T38*` attributes; `RelaySession.SetT38Mode(true)` passes UDPTL packets (`>= 2` bytes) transparently without SRTP on `re-INVITE` / `UPDATE`. |

---

## 3. WebRTC & NAT Traversal (`internal/webrtc/`, `internal/config/`)

| RFC | Technology | Status | Notes & Known Gaps |
| :--- | :--- | :--- | :--- |
| **RFC 8445 / 5764 / 5761** | ICE, DTLS-SRTP, `rtcp-mux` | Compliant (Library) | Delegated to `pion/webrtc/v4`; `Hub` buffers trickle-ICE candidates until `SetRemoteDescription` completes (`flushPendingICE`). |
| **RFC 5389 / 8489** | STUN | Compliant | Delegated to `pion/stun/v3` (`DiscoverPublicIP`) with RFC 5389 §7.2.1 exponential RTO retransmission schedule (`500ms`, `1000ms`, `2000ms`). |
| **RFC 5766 / 8656** | TURN | Compliant (Library) | Delegated to `pion/turn/v4` with both UDP4 and TCP4 listeners on `:3478`. |

---

## 4. Transport, Web, Certs & Email (`internal/notify/`, `internal/web/`, `cmd/sideband/`)

| RFC | Technology | Status | Notes & Known Gaps |
| :--- | :--- | :--- | :--- |
| **RFC 5321 / 5322 / 2045 / 2047** | SMTP & Internet Message Format | Compliant | Uses `net/smtp` (`STARTTLS`); `SendVoicemailEmail` includes `Date` and `Message-ID` headers, CRLF sanitization, RFC 2047 `Subject` encoding, and randomized MIME boundaries. |
| **RFC 8555** | ACME (Let's Encrypt HTTP-01) | Compliant (Library) | Delegated to `golang.org/x/crypto/acme/autocert` on `:80` (`HTTP-01`). |
| **RFC 6455** | WebSocket | Compliant | Delegated to `gorilla/websocket` with `checkWSOrigin` same-origin/localhost validation and `Ping`/`Pong` keepalive + 65s read deadlines. |
