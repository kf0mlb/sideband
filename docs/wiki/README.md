# Sideband PBX Wiki

Welcome to the Sideband PBX Administrator & User Guide. These articles explain how Sideband's core concepts, call routing, phone provisioning, and day-to-day features work.

## Articles

* **[Users, Extensions, Roles & Locations](users-and-locations.md)**
  * How extensions, roles, and permissions work
  * What assigning a Primary Location controls (911 E911 CID, outbound CID fallback, office hours/timezone, scoped park orbits, team grouping)
  * Status options, personal schedules, and Multi-Location Access for receptionists
* **[Trunks, DIDs, Call Routing & Filters](call-routing-and-trunks.md)**
  * SIP Trunks (Twilio, Branch SBCs, SRTP/TLS)
  * 1-to-1 DIDs, DID-pinned trunk routing, and Outbound Caller ID precedence
  * Ring Groups, Digital Receptionists (IVRs), Call Queues, Conference Rooms, and CID/Country Filters
* **[Phones, Auto-Provisioning & WebRTC Softphone](phones-and-provisioning.md)**
  * Managing vendor templates (Yealink, Poly, Grandstream, Cisco MPP, Snom, Fanvil)
  * Provisioning hardware phones, BLF/Line Keys, SIP PnP, RPS, and remote Sync/Reboot
  * Browser WebRTC Softphone and `/voip-test` diagnostics
* **[Feature Codes, Voicemail, Recording & Operations](dial-codes-and-features.md)**
  * Complete dial-code reference (`*97`, `*98`, `*70`, `*800`, `*55`/`*56`, `*8`/`*20`, `*72`/`*73`, `*77`/`*78`, `*45`/`*46`, `*90`/`*91`, speed dials)
  * Standalone Voicemail Boxes, email delivery, and Whisper-compatible STT transcription
  * Call recording, S3 storage, WAL-safe backups, retention, 2FA (TOTP), and IP security rules

## Technical References

* [Architecture Overview](../architecture.md)
* [Technical Requirements](../requirements.md)
* [RFC & Standards Compliance Matrix](../rfc-compliance.md)
* [Hardware Profiles & Sizing](../hardware-profiles.md)
* [Firewall & Port Reference](../firewall-ports.md)
* [Feature Roadmap](../roadmap.md)
