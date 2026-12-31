package media

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

func TestSDPOfferAnswerCompliance(t *testing.T) {
	offerSDP := []byte(
		"v=0\r\n" +
			"o=alice 1 1 IN IP4 192.0.2.10\r\n" +
			"s=Test\r\n" +
			"c=IN IP4 192.0.2.10\r\n" +
			"t=0 0\r\n" +
			"m=audio 4000 RTP/AVP 8 0 96\r\n" +
			"c=IN IP4 198.51.100.20\r\n" +
			"a=rtpmap:8 PCMA/8000\r\n" +
			"a=rtpmap:0 PCMU/8000\r\n" +
			"a=rtpmap:96 telephone-event/8000\r\n" +
			"a=sendonly\r\n",
	)
	offer, err := ParseSDPAudioOffer(offerSDP)
	if err != nil {
		t.Fatalf("ParseSDPAudioOffer failed: %v", err)
	}
	if offer.IP != "198.51.100.20" || offer.Port != 4000 {
		t.Fatalf("expected media-level c= 198.51.100.20:4000, got %s:%d", offer.IP, offer.Port)
	}
	if offer.DTMFPT != 96 {
		t.Fatalf("expected DTMFPT=96, got %d", offer.DTMFPT)
	}
	if offer.Direction != "sendonly" {
		t.Fatalf("expected sendonly, got %q", offer.Direction)
	}

	ans := string(BuildSDPAudioAnswer("203.0.113.5", 10000, 42, []string{"PCMU", "PCMA"}, &offer))
	if !strings.Contains(ans, "m=audio 10000 RTP/AVP 8 0 96\r\n") {
		t.Fatalf("expected offerer codec order & PT 96 in answer, got:\n%s", ans)
	}
	if !strings.Contains(ans, "a=recvonly\r\n") {
		t.Fatalf("expected a=recvonly in answer to sendonly offer, got:\n%s", ans)
	}
}

func TestParseSDESCryptoOfferValidatesSuiteAndTag(t *testing.T) {
	key := make([]byte, 30)
	for i := range key {
		key[i] = byte(i + 1)
	}
	b64 := base64.StdEncoding.EncodeToString(key)
	sdp := []byte(
		"v=0\r\n" +
			"m=audio 5000 RTP/SAVP 0\r\n" +
			"a=crypto:1 AES_256_CM_HMAC_SHA1_80 inline:" + b64 + "\r\n" +
			"a=crypto:7 AES_CM_128_HMAC_SHA1_80 inline:" + b64 + "|2^31\r\n",
	)
	tag, gotKey, err := ParseSDESCryptoOffer(sdp)
	if err != nil {
		t.Fatalf("ParseSDESCryptoOffer failed: %v", err)
	}
	if tag != "7" || len(gotKey) != 30 {
		t.Fatalf("expected tag 7 with 30-byte key, got tag=%q len=%d", tag, len(gotKey))
	}
}

func TestRTPPayloadAndDTMFDeduplicator(t *testing.T) {
	// RTPv2 with 1 CSRC (CC=1), extension (X=1, 1 word), and 2-byte padding (P=1)
	pkt := make([]byte, 12+4+8+4+2)
	pkt[0] = 0xB1 // V=2, P=1, X=1, CC=1
	pkt[1] = 96   // PT=96
	binary.BigEndian.PutUint32(pkt[4:8], 1600)
	binary.BigEndian.PutUint16(pkt[16:18], 0xBEDE)
	binary.BigEndian.PutUint16(pkt[18:20], 1) // 1 extension word (4 bytes)
	// DTMF event=16 (Flash), E=1
	pkt[24] = 16
	pkt[25] = 0x80
	// Padding length = 2
	pkt[len(pkt)-1] = 2

	var dedup DTMFDeduplicator
	d, ok := dedup.Accept(pkt, 96)
	if !ok || d != "!" {
		t.Fatalf("expected Flash '!' on first E=1 packet, got %q ok=%v", d, ok)
	}
	// Redundant E=1 retransmission with same timestamp must be suppressed.
	if d2, ok2 := dedup.Accept(pkt, 96); ok2 {
		t.Fatalf("expected redundant E=1 packet to be suppressed, got %q", d2)
	}
}

func TestBuildRFC4733DTMFPacketsRoundTrip(t *testing.T) {
	var dedup DTMFDeduplicator
	var got []string
	var seq uint16 = 10
	var ts uint32 = 1600
	ssrc := RandomRTPSSRC()

	for _, d := range []string{"1", "1", "*", "#"} {
		pkts, nextSeq, ok := BuildRFC4733DTMFPackets(d, 101, ssrc, seq, ts)
		if !ok || len(pkts) != 4 {
			t.Fatalf("BuildRFC4733DTMFPackets(%q) failed: ok=%v len=%d", d, ok, len(pkts))
		}
		seq = nextSeq
		ts += 1600
		for _, pkt := range pkts {
			if parsed, accepted := dedup.Accept(pkt, 101); accepted {
				got = append(got, parsed)
			}
		}
	}
	if strings.Join(got, "") != "11*#" {
		t.Fatalf("expected round-tripped digits %q, got %q", "11*#", strings.Join(got, ""))
	}
	if _, _, ok := BuildRFC4733DTMFPackets("Z", 101, ssrc, seq, ts); ok {
		t.Fatalf("expected invalid DTMF digit to be rejected")
	}
}

func TestPCMAALawAndMKIRejection(t *testing.T) {
	alaw := Linear16ToALaw(4000)
	samples, ok := DecodeAudioPayload(8, []byte{alaw})
	if !ok || len(samples) != 1 || samples[0] <= 0 {
		t.Fatalf("expected valid positive PCMA decoded sample, got ok=%v samples=%v", ok, samples)
	}

	key := make([]byte, 30)
	b64 := base64.StdEncoding.EncodeToString(key)
	sdpMKIOnly := []byte("v=0\r\nm=audio 5000 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:" + b64 + "|1:4\r\n")
	if _, _, err := ParseSDESCryptoOffer(sdpMKIOnly); err == nil {
		t.Fatalf("expected MKI-requiring crypto line to be rejected when no non-MKI fallback exists")
	}
}

func TestT38SDPOfferAnswer(t *testing.T) {
	t38Offer := []byte(
		"v=0\r\n" +
			"o=fax 1 2 IN IP4 192.0.2.50\r\n" +
			"s=Fax\r\n" +
			"c=IN IP4 192.0.2.50\r\n" +
			"t=0 0\r\n" +
			"m=image 49170 udptl t38\r\n" +
			"a=T38FaxVersion:0\r\n" +
			"a=T38MaxBitRate:14400\r\n" +
			"a=T38FaxUdpEC:t38UDPRedundancy\r\n",
	)
	offer, err := ParseSDPAudioOffer(t38Offer)
	if err != nil {
		t.Fatalf("ParseSDPAudioOffer(T.38) failed: %v", err)
	}
	if !offer.IsT38 || offer.Port != 49170 || len(offer.T38Attributes) != 3 {
		t.Fatalf("unexpected T.38 offer parse: %+v", offer)
	}
	ans := string(BuildSDPAudioAnswer("203.0.113.5", 10002, 99, nil, &offer))
	if !strings.Contains(ans, "m=image 10002 udptl t38\r\n") || !strings.Contains(ans, "a=T38FaxUdpEC:t38UDPRedundancy\r\n") {
		t.Fatalf("unexpected T.38 SDP answer:\n%s", ans)
	}
}
