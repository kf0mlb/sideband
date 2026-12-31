# Phones, Auto-Provisioning & WebRTC Softphone

Sideband supports both **hardware SIP desk phones** (via HTTP auto-provisioning, SIP PnP, and remote `check-sync`) and an **embedded browser WebRTC Softphone**.

---

## 1. Phone Provisioning Templates

Manage templates under **Admin → Settings → Templates**. Sideband ships with five built-in Go `text/template` configurations:
* **Yealink** (`T54W`)
* **Poly** (`VVX`)
* **Grandstream** (`GRP261x`)
* **Snom** (`D7xx`)
* **Fanvil** (`X4U`)

You can **Edit** any existing template or click **+ New Template** to add additional models. Templates have access to the following fields:
* `{{.MAC}}`, `{{.Vendor}}`, `{{.Model}}`
* `{{.Extension}}`, `{{.AuthID}}` (auto-generated SIP digest username; never the extension number), `{{.CallerID}}`, `{{.SIPSecret}}`
* `{{.SIPServer}}`, `{{.SIPPort}}`, `{{.TransportCode}}` (`0`=UDP, `1`=TCP, `2`=TLS)
* `{{.DirectoryURL}}` (Yealink XML directory URL)
* `{{.BLFKeys}}` (slice of `{Key, Type, Value, Label}`)

---

## 2. Provisioning a Hardware Phone

Under **Admin → Phones → + Provision Phone**:
1. Enter the phone's **MAC Address** (colons/hyphens/spaces are normalized automatically).
2. Select the **Extension** to assign.
3. Choose the **Vendor** and **Model** — options are loaded dynamically from your configured **Phone Templates**, and the matching template is linked automatically.
4. *(Optional)* Add **BLF / Line Keys** using the structured key rows:
   * **Key #:** Line key index on the desk phone
   * **Type:** `BLF`, `Speed Dial`, or `Park Orbit`
   * **Value:** Target extension or park orbit (e.g., `1002` or `701`)
   * **Label:** Display label shown next to the key

### Provisioning URLs & Zero-Touch Discovery
* **Direct Config URL:** `http(s)://<pbx-host>:8080/prov/<mac>.cfg` (also accepts `.xml`, `cfg<mac>.xml`, `spa<mac>.xml`, `snom-<mac>.xml`)
* **RPS Redirect Endpoint:** `/prov/rps?mac=<mac>` redirects to `/prov/<mac>.cfg`
* **SIP Plug-and-Play (PnP):** Phones sending `SUBSCRIBE` with `Event: ua-profile` automatically receive a `NOTIFY` containing the Sideband `/prov/` base URL.
* **Remote Directory:** Yealink phones pull internal extensions and Company Phone Book contacts from `/directory/yealink.xml`.

> **Note:** `/prov/` and `/directory/yealink.xml` remain publicly reachable without web session auth so newly booted LAN/remote phones can fetch their initial configuration.

### Remote Sync & Reboot
From **Admin → Phones**, click **Sync** or **Reboot** next to any provisioned phone to send a SIP `NOTIFY` (`Event: check-sync` or `Event: check-sync;reboot=true`) to all registered SIP devices for that extension.

---

## 3. Browser WebRTC Softphone

* **Embedded Drawer:** Click the **Softphone** button in the top bar of the Web Console (`/`). It auto-registers using the logged-in extension and opens automatically on incoming calls.
* **Standalone Page:** Open `/phone` directly for a dedicated softphone window.
* **Features:** Outbound DID selector (from the user's permitted DID pool), dialpad, incoming call modal with selectable Web Audio ringtones, US ringback (`440+480 Hz`), on-demand Call Recording toggle (when permitted), and live Parked Calls pickup list.
* **VoIP Diagnostics:** Open `/voip-test` (or *User Menu → Browser VoIP Test*) to verify WebSocket signaling, download/upload throughput, microphone permissions, STUN/TURN ICE connectivity, and two-way RTP audio echo.
