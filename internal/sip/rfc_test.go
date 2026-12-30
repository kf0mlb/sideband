package sip

import (
	"net"
	"testing"

	"github.com/emiago/sipgo/sip"
)

func TestParseReplacesValue(t *testing.T) {
	callID, toTag, fromTag := parseReplacesValue("abc-123%40host%3Bto-tag%3Dtag1%3Bfrom-tag%3Dtag2")
	if callID != "abc-123@host" || toTag != "tag1" || fromTag != "tag2" {
		t.Fatalf("unexpected Replaces parse: callID=%q toTag=%q fromTag=%q", callID, toTag, fromTag)
	}
}

func TestCheckSessionTimerTooSmall(t *testing.T) {
	req := sip.NewRequest(sip.INVITE, sip.Uri{User: "1002", Host: "sideband.local"})
	req.AppendHeader(sip.NewHeader("Session-Expires", "45;refresher=uac"))
	minSE, tooSmall := checkSessionTimerTooSmall(req)
	if !tooSmall || minSE != 90 {
		t.Fatalf("expected 45s Session-Expires to trigger 422 with Min-SE=90, got tooSmall=%v minSE=%d", tooSmall, minSE)
	}

	reqOK := sip.NewRequest(sip.INVITE, sip.Uri{User: "1002", Host: "sideband.local"})
	reqOK.AppendHeader(sip.NewHeader("Session-Expires", "1800"))
	if _, tooSmall2 := checkSessionTimerTooSmall(reqOK); tooSmall2 {
		t.Fatalf("expected 1800s Session-Expires to be accepted")
	}
}

func TestSortSRVRecords(t *testing.T) {
	records := []*net.SRV{
		{Target: "b.example.com.", Port: 5060, Priority: 20, Weight: 10},
		{Target: "a-low.example.com.", Port: 5060, Priority: 10, Weight: 5},
		{Target: "a-high.example.com.", Port: 5060, Priority: 10, Weight: 50},
	}
	sortSRVRecords(records)
	if records[0].Target != "a-high.example.com." || records[1].Target != "a-low.example.com." || records[2].Target != "b.example.com." {
		t.Fatalf("unexpected SRV sort order: %+v", records)
	}
}

func TestIsEmergencyNumber(t *testing.T) {
	for _, n := range []string{"911", "933", "112", "999", "+1911"} {
		if !isEmergencyNumber(n) {
			t.Fatalf("expected %q to be recognized as emergency", n)
		}
	}
	for _, n := range []string{"1001", "18005551212"} {
		if isEmergencyNumber(n) {
			t.Fatalf("did not expect %q to be recognized as emergency", n)
		}
	}
}
