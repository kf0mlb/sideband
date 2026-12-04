# Hardware Profiles & Sizing Reference

This document records estimated capacity and operational notes for specific reference hardware platforms running **Sideband**.

---

## ZimaBoard 1 (Model 832) + SATA SSD

### Hardware Specifications
* **CPU:** Intel Celeron N3450 (4 cores / 4 threads, 1.1 GHz base / 2.2 GHz burst, 6W TDP, passive cooling)
* **RAM:** 8 GB LPDDR4
* **Storage:** SATA SSD (recommended over onboard eMMC for SQLite WAL writes, logs, and temporary recording buffers)
* **Network:** 2× Gigabit Ethernet (GbE)

### Estimated Capacity
On this platform, **CPU** is the primary limiting factor well before RAM, SATA SSD I/O, or Gigabit Ethernet.

* **Registered Extensions / Idle Users:** **200–300+ users**
  SIP registrations, WebSocket presence, and SQLite WAL lookups on a SATA SSD are lightweight, and 8 GB RAM provides ample headroom.
* **Concurrent Active Calls:**
  * **SIP Desk Phones ↔ SIP Trunk (no transcoding, no SRTP):** **~40–60 concurrent calls**
  * **WebRTC Softphones ↔ SIP Trunk (DTLS-SRTP + TURN + call recording):** **~15–25 concurrent calls** comfortably without risking audio jitter from CPU spikes
* **Typical Office Rule of Thumb** (assuming ~10–15% peak concurrency):
  * **Heavy WebRTC + call recording team:** **~100–150 users**
  * **Mostly SIP desk phones / light call volume:** **~200–300 users**

### Bottlenecks & Operational Notes
1. **Zero-Transcoding Advantage:** Sideband bridges `PCMU`/`PCMA`/`G722` directly without transcoding, keeping plain SIP-to-SIP packet forwarding very cheap.
2. **Primary CPU Workloads:**
   * **WebRTC (`pion/webrtc`):** DTLS-SRTP encryption/decryption every 20 ms per audio stream, plus ICE/TURN relaying for clients behind strict NATs.
   * **Call Recording & S3 Uploads:** Continuous audio capture and TLS upload overhead.
   * **Local TTS (`espeak-ng`):** Generating dynamic spoken prompts causes brief CPU spikes.
3. **SATA SSD Benefit:** Running the database and media/temp files on a SATA SSD avoids eMMC wear and I/O stalls during SQLite WAL commits, CDR writes, and voicemail/recording buffering.
4. **Thermals:** The ZimaBoard 832 uses passive cooling (6W TDP). Under sustained concurrent WebRTC or recording load, place it in a well-ventilated location (or add a small USB fan) to prevent thermal throttling from 2.2 GHz burst down to 1.1 GHz base.
5. **WAN Bandwidth & Jitter:** At ~200 kbps per bridged call (2 legs), 25 concurrent calls only require ~5 Mbps symmetrical. Internet uplink **latency and jitter** matter significantly more than raw throughput.
