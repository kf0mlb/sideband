# Firewall & Port Reference

This guide lists every network port Sideband PBX uses by default (configured in `sideband.toml` and **Admin → Settings → Network & SIP**).

---

## Inbound Ports (Open on Host / Router / Cloud Firewall)

| Port | Protocol | Service | Who Needs Access | Notes |
|---|---|---|---|---|
| **8080** | TCP | Web UI, Softphone (`/phone`), Provisioning (`/prov/`), WebSocket (`/ws/phone`) | Users, Admin, Desk Phones | Serves **HTTP** by default, or **HTTPS** when `acme_domain` is set (`https://localhost:8080` uses a local self-signed fallback). Restrict admin access with `admin_allow` IP rules if exposed publicly. |
| **80** | TCP | Let's Encrypt ACME HTTP-01 | Public Internet (Let's Encrypt) | Only active and needed when `acme_domain` is configured in `sideband.toml` / **Settings → TLS & Certificates**. |
| **5060** | UDP / TCP | SIP Registrar & B2BUA | Desk Phones, SIP Softphones, SIP Trunks (non-TLS) | Standard unencrypted SIP signaling (`sip_udp_addr`, `sip_tcp_addr`). Protected by built-in auth rate limiting & scanner IP blocking. |
| **5061** | TCP | SIP over TLS (SIPS) | SIP Trunks (e.g., Twilio TLS), TLS Desk Phones | Encrypted SIP signaling (`sip_tls_addr`). Uses ACME certificate when `acme_domain` is set, or auto-generated cert. |
| **3478** | UDP / TCP | Embedded STUN / TURN | WebRTC Browsers | Used by `pion/turn/v4` (`turn_addr`) for WebRTC NAT traversal. |
| **10000–20000** | UDP | RTP / SRTP Media | Desk Phones, SIP Trunks, WebRTC | Anchored media relay (`rtp_port_min`–`rtp_port_max`). **Required** for two-way audio on SIP and trunk calls. |

---

## Outbound Ports (Allow Egress from Sideband Host)

| Port | Protocol | Destination | Purpose |
|---|---|---|---|
| **5060** / **5061** | UDP / TCP / TLS | SIP Trunk Provider (e.g. `*.pstn.twilio.com`) | Outbound trunk calls (`5061/TCP` for Twilio TLS). |
| **10000–20000+** | UDP | SIP Trunk / Remote RTP | Outbound RTP / SDES-SRTP audio streams (Twilio uses `10000–20000` UDP by default). |
| **443** | TCP | `acme-v02.api.letsencrypt.org`, S3 / DO Spaces | ACME certificate issuance/renewal and S3 backup/recording uploads. |
| **587** (or configured) | TCP | SMTP Server | Voicemail-to-email and system alert emails. |
| **19302** (or custom) | UDP | Public STUN (if `stun_server` is set & `external_ip` is blank) | Public IP discovery when behind NAT. |

---

## Twilio Elastic SIP Trunking Notes

- **Outbound-only (Termination via Credential List):**
  You only need outbound **TCP 5061** (TLS) and **UDP 10000–20000** (SRTP/RTP). Twilio does **not** need inbound port `5061` open for outbound calls.
- **Inbound DIDs (Origination):**
  1. Forward **TCP 5061** (or `5060` if UDP/TCP) and **UDP 10000–20000** to the Sideband host.
  2. Set `external_ip` (or `stun_server`) in **Settings → Network & SIP** so SDP media addresses advertise your public IP.
  3. Add Twilio's Origination IP ranges to **Origination IPs / CIDRs** on the trunk (optional IP filtering) and configure **Inbound DID Routes** or the trunk's **Unmapped DID Default** destination.

---

## Restricting Admin Access

- By default, **Admin Console** access is open to any authenticated admin user.
- To lock down the web admin interface to your office/LAN/VPN subnet, add an **`admin_allow`** rule under **Admin → Settings → Security & IP Rules** (e.g., `192.168.1.0/24` or `10.0.0.0/8`).
- Softphone (`/phone`), WebSocket (`/ws/phone`), VoIP test (`/voip-test`), and Yealink provisioning (`/prov/`, `/directory/yealink.xml`) endpoints remain accessible to remote extensions even when `admin_allow` is active.
