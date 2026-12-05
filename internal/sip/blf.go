package sip

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/google/uuid"
)

// BLFState represents RFC 4235 dialog-info state for Yealink/SIP BLF lamps.
type BLFState string

const (
	BLFIdle      BLFState = "terminated"
	BLFRinging   BLFState = "early"
	BLFBusy      BLFState = "confirmed"
)

type blfSubscription struct {
	ID         string
	Target     string
	WatcherURI sip.Uri
	LocalURI   sip.Uri
	RemoteURI  sip.Uri
	CallID     string
	FromTag    string
	ToTag      string
	CSeq       uint32
	ExpiresAt  time.Time
	Version    int
}

// BLFManager tracks SIP dialog-event and MWI (message-summary) subscriptions and sends NOTIFY updates.
type BLFManager struct {
	mu              sync.RWMutex
	subs            map[string][]*blfSubscription // keyed by watched target (ext or locID:orbit)
	mwiSubs         map[string][]*blfSubscription // keyed by extension number
	states          map[string]BLFState
	client          *sipgo.Client
	realm           string
	resolveLocation func(ext string) int64
}

// NewBLFManager creates a BLF and MWI subscription manager.
func NewBLFManager(client *sipgo.Client, realm string, resolveLoc func(string) int64) *BLFManager {
	return &BLFManager{
		subs:            make(map[string][]*blfSubscription),
		mwiSubs:         make(map[string][]*blfSubscription),
		states:          make(map[string]BLFState),
		client:          client,
		realm:           realm,
		resolveLocation: resolveLoc,
	}
}

// HandleSubscribe processes SIP SUBSCRIBE (Event: dialog or Event: message-summary) requests.
func (b *BLFManager) HandleSubscribe(req *sip.Request, tx sip.ServerTransaction) {
	ev := req.GetHeader("Event")
	evVal := ""
	if ev != nil {
		evVal = strings.ToLower(ev.Value())
	}
	isMWI := strings.Contains(evVal, "message-summary")
	isDialog := strings.Contains(evVal, "dialog")
	if !isMWI && !isDialog {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 489, "Bad Event", nil))
		return
	}

	target := req.Recipient.User
	if target == "" {
		if to := req.To(); to != nil {
			target = to.Address.User
		}
	}
	if target == "" {
		_ = tx.Respond(sip.NewResponseFromRequest(req, 404, "Not Found", nil))
		return
	}
	// Scope parking orbit BLF (701..709) to the subscribing extension's LocationID.
	if len(target) == 3 && strings.HasPrefix(target, "70") && b.resolveLocation != nil {
		if f := req.From(); f != nil {
			locID := b.resolveLocation(f.Address.User)
			target = fmt.Sprintf("%d:%s", locID, target)
		}
	}

	expires := 600
	if expHdr := req.GetHeader("Expires"); expHdr != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(expHdr.Value())); err == nil {
			expires = n
		}
	}

	var watcher sip.Uri
	if c := req.Contact(); c != nil {
		watcher = c.Address
	} else if f := req.From(); f != nil {
		watcher = f.Address
	}
	if src := req.Source(); src != "" {
		if h, pStr, err := net.SplitHostPort(src); err == nil {
			watcher.Host = h
			if p, err := strconv.Atoi(pStr); err == nil {
				watcher.Port = p
			}
		}
	}

	callID := ""
	if cid := req.CallID(); cid != nil {
		callID = cid.Value()
	}
	fromTag := ""
	var remoteURI sip.Uri
	if f := req.From(); f != nil {
		remoteURI = f.Address
		if f.Params != nil {
			fromTag, _ = f.Params.Get("tag")
		}
	}
	var localURI sip.Uri
	if t := req.To(); t != nil {
		localURI = t.Address
	}

	toTag := uuid.NewString()[:8]
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	if to := res.To(); to != nil {
		to.Params.Add("tag", toTag)
	}
	_ = tx.Respond(res)

	sub := &blfSubscription{
		ID:         uuid.NewString(),
		Target:     target,
		WatcherURI: watcher,
		LocalURI:   localURI,
		RemoteURI:  remoteURI,
		CallID:     callID,
		FromTag:    fromTag,
		ToTag:      toTag,
		CSeq:       1,
		ExpiresAt:  time.Now().Add(time.Duration(expires) * time.Second),
		Version:    1,
	}

	b.mu.Lock()
	if isMWI {
		if expires == 0 {
			delete(b.mwiSubs, target)
		} else {
			b.mwiSubs[target] = append(b.mwiSubs[target], sub)
		}
		b.mu.Unlock()
		go b.sendMWINotify(sub, 0, 0, expires == 0)
		return
	}
	if expires == 0 {
		b.removeSubLocked(target, callID)
	} else {
		b.subs[target] = append(b.subs[target], sub)
	}
	state := b.states[target]
	if state == "" {
		state = BLFIdle
	}
	b.mu.Unlock()

	go b.sendNotify(sub, state, expires == 0)
}

// PublishMWI sends SIP NOTIFY (Event: message-summary) to light/clear hardware phone voicemail lamps.
func (b *BLFManager) PublishMWI(ext string, unheard, heard int) {
	b.mu.RLock()
	list := append([]*blfSubscription(nil), b.mwiSubs[ext]...)
	b.mu.RUnlock()
	for _, sub := range list {
		go b.sendMWINotify(sub, unheard, heard, false)
	}
}

func (b *BLFManager) sendMWINotify(sub *blfSubscription, unheard, heard int, terminated bool) {
	if b.client == nil {
		return
	}
	waiting := "no"
	if unheard > 0 {
		waiting = "yes"
	}
	body := fmt.Sprintf("Messages-Waiting: %s\r\nMessage-Account: sip:%s@%s\r\nVoice-Message: %d/%d (0/0)\r\n",
		waiting, sub.Target, b.realm, unheard, heard)

	req := b.newDialogNotify(sub, "message-summary", "application/simple-message-summary", terminated, []byte(body))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = b.client.Do(ctx, req)
}

// PublishState updates a target's BLF state and notifies all active watchers.
func (b *BLFManager) PublishState(target string, state BLFState) {
	if target == "" {
		return
	}
	b.mu.Lock()
	b.states[target] = state
	now := time.Now()
	list := b.subs[target]
	active := make([]*blfSubscription, 0, len(list))
	for _, s := range list {
		if s.ExpiresAt.After(now) {
			s.Version++
			active = append(active, s)
		}
	}
	b.subs[target] = active
	b.mu.Unlock()

	for _, sub := range active {
		go b.sendNotify(sub, state, false)
	}
}

func (b *BLFManager) removeSubLocked(target, callID string) {
	list := b.subs[target]
	kept := list[:0]
	for _, s := range list {
		if s.CallID != callID {
			kept = append(kept, s)
		}
	}
	b.subs[target] = kept
}

func (b *BLFManager) sendNotify(sub *blfSubscription, state BLFState, terminated bool) {
	if b.client == nil {
		return
	}
	xmlBody := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
			`<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" version="%d" state="full" entity="sip:%s@%s">`+"\n"+
			`  <dialog id="%s">`+"\n"+
			`    <state>%s</state>`+"\n"+
			`  </dialog>`+"\n"+
			`</dialog-info>`,
		sub.Version, sub.Target, b.realm, sub.Target, string(state),
	)

	req := b.newDialogNotify(sub, "dialog", "application/dialog-info+xml", terminated, []byte(xmlBody))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = b.client.Do(ctx, req)
}

// newDialogNotify builds an RFC 6665 in-dialog NOTIFY request with From/To tags, Call-ID, CSeq, and Subscription-State.
func (b *BLFManager) newDialogNotify(sub *blfSubscription, event, contentType string, terminated bool, body []byte) *sip.Request {
	b.mu.Lock()
	sub.CSeq++
	cseq := sub.CSeq
	b.mu.Unlock()

	req := sip.NewRequest(sip.NOTIFY, sub.WatcherURI)
	if sub.LocalURI.Host != "" {
		fromHdr := &sip.FromHeader{Address: sub.LocalURI, Params: sip.NewParams()}
		if sub.ToTag != "" {
			fromHdr.Params.Add("tag", sub.ToTag)
		}
		req.AppendHeader(fromHdr)
	}
	if sub.RemoteURI.Host != "" {
		toHdr := &sip.ToHeader{Address: sub.RemoteURI, Params: sip.NewParams()}
		if sub.FromTag != "" {
			toHdr.Params.Add("tag", sub.FromTag)
		}
		req.AppendHeader(toHdr)
	}
	if sub.CallID != "" {
		cid := sip.CallIDHeader(sub.CallID)
		req.AppendHeader(&cid)
	}
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: sip.NOTIFY})
	req.AppendHeader(sip.NewHeader("Event", event))
	if terminated {
		req.AppendHeader(sip.NewHeader("Subscription-State", "terminated;reason=timeout"))
	} else {
		rem := int(time.Until(sub.ExpiresAt).Seconds())
		if rem < 1 {
			rem = 1
		}
		req.AppendHeader(sip.NewHeader("Subscription-State", fmt.Sprintf("active;expires=%d", rem)))
	}
	req.AppendHeader(sip.NewHeader("Content-Type", contentType))
	req.SetBody(body)
	return req
}
