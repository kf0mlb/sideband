# Users, Extensions, Roles & Locations

Sideband models people and physical offices around **Extensions** (dialable endpoints) and **Locations** (physical branches/sites).

---

## 1. Extensions

An **Extension** is a 4+ digit dialable endpoint (e.g., `1001`) that represents a person and supports **multi-device forking**—up to `max_contacts` (default `5`) simultaneous SIP desk phones plus an active browser WebRTC softphone. When an extension is called, all registered devices ring simultaneously; the first to answer wins and the remaining legs are canceled.

### Key Extension Settings
* **Credentials:**
  * `SIP Secret`: Used by SIP desk phones and the WebRTC softphone to authenticate.
  * **Web Password** (*My Settings → Security*): Optional bcrypt-hashed password for logging into the Web Console. If not set, web login falls back to `SIP Secret`.
  * **Two-Factor Authentication (TOTP):** Users can enable 6-digit authenticator app 2FA in *My Settings → Security*.
* **Presence & Status Options (`Available`, `Away`, `Do Not Disturb`, `Exceptions`):**
  * Each status defines how unanswered, busy, external, and internal calls are routed (voicemail, another extension, mobile, external number, or busy/drop), whether to ring mobile simultaneously, whether to log out of queues, and whether to accept Ring Group calls.
  * **Caller Exceptions** override normal handling for specific caller patterns during all day, office hours, out-of-office, or custom time windows.
* **Voicemail:** Each extension can link to a personal or shared **Standalone Voicemail Box** (with PIN, email delivery mode, and TTS or recorded `*98` greeting).
* **Call Recording Policy:** `Off` (user-controlled on-demand), `All Calls` (policy-enforced, locked), or `External Calls Only` (enforced on inbound/outbound trunk calls).

---

## 2. Locations

A **Location** represents a physical office or branch site. Each location has:
* **Name & Site Code** (e.g., `HQ` / `01`, `Branch West` / `02`)
* **Timezone** (IANA format, e.g., `America/Chicago`)
* **Default Caller ID** (fallback outbound CID for extensions at this site)
* **Emergency CID (E911)** (outbound CID forced on 911/933/112 calls from this site)
* **Assigned DIDs** (main office numbers routed through the location's schedule)
* **Office Hours, Break Hours, Holidays & State Routing** (`Open`, `Closed`, `Break`, `Holiday` destinations with optional TTS/prompt announcements)

### What Assigning a Primary Location to an Extension Controls

Assigning a **Primary Location** to an extension ties that user to their physical office for six behaviors:

1. **Emergency 911 Caller ID & Alerts**
   * When the user dials `911`, `933`, or `112`, Sideband overrides the outbound trunk Caller ID with their location's **Emergency CID** (falling back to **Default Caller ID**), logs a warning event, and emails admins/receptionists with the user's extension and location name.
2. **Default Outbound Caller ID Fallback**
   * If an extension has no explicit **Outbound CID** and no **Assigned DID** (or team/queue DID), outbound trunk calls automatically present their Primary Location's **Default Caller ID**.
3. **Office Hours & Timezone Inheritance**
   * By default, an extension's **Schedule** mode is set to inherit its Primary Location's timezone, office hours, break hours, and holidays. Users can optionally switch to a custom personal schedule in *Edit Extension → Schedule* or *My Settings*.
4. **Location-Scoped Call Parking & BLF (`701`–`709`)**
   * Call parking orbits (`701`–`709`) are partitioned per location so Branch A's Park 1 (`701`) does not collide with Branch B's Park 1 (`701`).
   * Parking a call (`*70`), picking up a local parked call (`*701`–`*709`), and subscribing to park BLF keys on desk phones all scope automatically to the extension's Primary Location.
5. **Team Directory Grouping & Filtering**
   * The end-user **Team** tab displays each user's location and allows filtering colleagues by site.
6. **Inbound Call Attribution**
   * Inbound calls routed to a location's DID (or directly to an extension at that location) tag the active call with that `LocationID`, ensuring subsequent parking and reporting attribute the call to the right site.

---

## 3. Roles & Permissions

Every extension has an access role in the unified Web Console:

| Role | Softphone & Presence | Call Ops (Park/Pickup/Agent State) | Whisper / Barge | Reports, CDRs & Recordings | Routing (RG/IVR/Queue/Conf) | Users, Locations & Phonebook | Trunks, DIDs & Filters | Security (IP Rules) | System Settings, Phones, Templates & Backups |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| `user` | Yes | — | — | — | — | — | — | — | — |
| `receptionist` | Yes | Yes | — | — | — | — | — | — | — |
| `supervisor` | Yes | Yes | Yes | Yes | — | — | — | — | — |
| `location_admin` | Yes | Yes | Yes | Yes | Yes | Yes | — | — | — |
| `system_admin` | Yes | Yes | Yes | Yes | Yes | Yes | Yes | Yes | — |
| `system_owner` | Yes | Yes | Yes | Yes | Yes | Yes | Yes | Yes | Yes |

> **Hierarchy enforcement:** Admins cannot create, modify, or delete extensions with a higher privilege role than their own, nor assign a role higher than their own.

---

## 4. Multi-Location Receptionists & Assignments

In multi-branch organizations, receptionists may cover all sites, a subset of branches, or a shared pool with overlapping coverage.

### Location-Driven Receptionist Setup
Each **Location** has a **Receptionist** field (**Admin → Locations → Edit**) that can be set to:
* A single **User Extension** (dedicated receptionist for that site),
* A **Ring Group** (simultaneous/hunt pool of receptionists), or
* A **Call Queue** (queued pool of receptionists).

When a Location's Receptionist is configured:
1. **Automatic Coverage Derivation:** Every extension assigned directly or as a member of that Ring Group / Call Queue automatically gains access to the Location's parked calls in the WebRTC Softphone, `/api/parked`, and cross-site park pickup (`*70<site_code><orbit_digit>`, e.g., `*70021`).
2. **Schedule Routing:** A Location's `Open`, `Closed`, `Break`, or `Holiday` destination can route directly to **Location Receptionist** (or independently to an IVR while still granting the Receptionist operational coverage for that branch).
3. **Branch Caller ID Prefix:** Inbound calls routed through a Location automatically prefix `[Location Name]` to the caller display name on both SIP desk phones and the WebRTC softphone so receptionists immediately know which branch is ringing.

### "Assignments" (Where Used) Tab
**Edit Extension**, **Edit Ring Group**, **Edit Call Queue**, and **Edit IVR** each include a read-only **Assignments** tab showing every Location (Primary, Receptionist, or schedule destination), Ring Group, Call Queue, DID, IVR option, and Inbound CID Rule referencing that entity.
