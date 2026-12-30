package sip

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"sideband/internal/media"
)

// AgentStatus represents a queue agent's live availability.
type AgentStatus string

const (
	AgentAvailable AgentStatus = "available"
	AgentPaused    AgentStatus = "paused"
	AgentWrapUp    AgentStatus = "wrap_up"
	AgentOnCall    AgentStatus = "on_call"
	AgentLoggedOut AgentStatus = "logged_out"
)

// AgentStateInfo holds an agent's current state and pause reason.
type AgentStateInfo struct {
	Extension   string      `json:"extension"`
	Status      AgentStatus `json:"status"`
	PauseReason string      `json:"pause_reason,omitempty"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// QueueCallback represents a caller waiting for an automated callback.
type QueueCallback struct {
	ID           string    `json:"id"`
	QueueNumber  string    `json:"queue_number"`
	CallerNumber string    `json:"caller_number"`
	RequestedAt  time.Time `json:"requested_at"`
}

// ActiveQueueCall tracks a caller currently waiting in a queue for wallboard SLA monitoring.
type ActiveQueueCall struct {
	CallID      string    `json:"call_id"`
	QueueNumber string    `json:"queue_number"`
	FromNumber  string    `json:"from_number"`
	EnteredAt   time.Time `json:"entered_at"`
	WaitSec     int       `json:"wait_sec"`
	SLAAlert    bool      `json:"sla_alert"`
}

// WallboardSnapshot is returned by /api/wallboard for live contact-center monitoring.
type WallboardSnapshot struct {
	Agents       []AgentStateInfo  `json:"agents"`
	WaitingCalls []ActiveQueueCall `json:"waiting_calls"`
	Callbacks    []QueueCallback   `json:"callbacks"`
	HotDesks     map[string]string `json:"hot_desks"`
}

// AgentTracker manages live agent states, queue waiting calls, and callbacks.
type AgentTracker struct {
	mu           sync.RWMutex
	agents       map[string]AgentStateInfo
	waitingCalls map[string]ActiveQueueCall
	callbacks    []QueueCallback
}

// NewAgentTracker creates an AgentTracker.
func NewAgentTracker() *AgentTracker {
	return &AgentTracker{
		agents:       make(map[string]AgentStateInfo),
		waitingCalls: make(map[string]ActiveQueueCall),
	}
}

// SetAgentState updates an extension's queue agent status.
func (t *AgentTracker) SetAgentState(ext string, status AgentStatus, reason string) {
	t.mu.Lock()
	t.agents[ext] = AgentStateInfo{
		Extension:   ext,
		Status:      status,
		PauseReason: reason,
		UpdatedAt:   time.Now().UTC(),
	}
	t.mu.Unlock()
}

// IsAgentAvailable returns true if the agent is not paused, wrapped up, or logged out.
func (t *AgentTracker) IsAgentAvailable(ext string) bool {
	t.mu.RLock()
	info, ok := t.agents[ext]
	t.mu.RUnlock()
	if !ok {
		return true // default available if not explicitly paused/logged out
	}
	return info.Status == AgentAvailable
}

func (t *AgentTracker) enterQueue(callID, queueNum, fromNum string) {
	t.mu.Lock()
	t.waitingCalls[callID] = ActiveQueueCall{
		CallID:      callID,
		QueueNumber: queueNum,
		FromNumber:  fromNum,
		EnteredAt:   time.Now().UTC(),
	}
	t.mu.Unlock()
}

func (t *AgentTracker) leaveQueue(callID string) {
	t.mu.Lock()
	delete(t.waitingCalls, callID)
	t.mu.Unlock()
}

func (t *AgentTracker) addCallback(queueNum, caller string) {
	t.mu.Lock()
	t.callbacks = append(t.callbacks, QueueCallback{
		ID:           fmt.Sprintf("cb-%d", time.Now().UnixNano()),
		QueueNumber:  queueNum,
		CallerNumber: caller,
		RequestedAt:  time.Now().UTC(),
	})
	t.mu.Unlock()
}

// Snapshot returns the current wallboard state.
func (t *AgentTracker) Snapshot(hotDesks map[string]string) WallboardSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()

	agents := make([]AgentStateInfo, 0, len(t.agents))
	for _, a := range t.agents {
		agents = append(agents, a)
	}
	waiting := make([]ActiveQueueCall, 0, len(t.waitingCalls))
	now := time.Now().UTC()
	for _, w := range t.waitingCalls {
		w.WaitSec = int(now.Sub(w.EnteredAt).Seconds())
		w.SLAAlert = w.WaitSec >= 30
		waiting = append(waiting, w)
	}
	cbs := append([]QueueCallback(nil), t.callbacks...)
	return WallboardSnapshot{
		Agents:       agents,
		WaitingCalls: waiting,
		Callbacks:    cbs,
		HotDesks:     hotDesks,
	}
}

func (s *Server) processQueueCallbacksLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tryNextCallback()
		}
	}
}

func (s *Server) tryNextCallback() {
	s.tracker.mu.Lock()
	if len(s.tracker.callbacks) == 0 {
		s.tracker.mu.Unlock()
		return
	}
	cb := s.tracker.callbacks[0]
	s.tracker.callbacks = s.tracker.callbacks[1:]
	s.tracker.mu.Unlock()

	q, err := s.store.GetCallQueueByNumber(cb.QueueNumber)
	if err != nil {
		return
	}
	for _, agent := range splitCSV(q.Agents) {
		if !s.tracker.IsAgentAvailable(agent) {
			continue
		}
		go func(ag string) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			agentCall := &ActiveCall{
				ID:         fmt.Sprintf("cb-agent-%d", time.Now().UnixNano()),
				Direction:  "internal",
				FromNumber: cb.QueueNumber,
				ToNumber:   ag,
				StartedAt:  time.Now().UTC(),
				Relay:      media.NewRelaySession(s.pool),
			}
			if err := s.ringExtension(ctx, agentCall, cb.QueueNumber, ag, 0); err != nil {
				log.Printf("callback: agent %s did not answer for %s: %v", ag, cb.CallerNumber, err)
				agentCall.Relay.Close()
				return
			}
			custCall := &ActiveCall{
				ID:         fmt.Sprintf("cb-cust-%d", time.Now().UnixNano()),
				Direction:  "outbound",
				FromNumber: ag,
				ToNumber:   cb.CallerNumber,
				StartedAt:  time.Now().UTC(),
				Relay:      media.NewRelaySession(s.pool),
			}
			if err := s.connectLegB(ctx, custCall, ag, cb.CallerNumber, 0); err != nil {
				log.Printf("callback: customer %s did not answer for agent %s: %v", cb.CallerNumber, ag, err)
				s.endCall(agentCall, "missed")
				custCall.Relay.Close()
				return
			}
			// Bridge Leg B of agentCall <-> Leg B of custCall.
			agentCall.Relay.SetLegBPacketHook(func(pkt []byte) {
				custCall.Relay.SendToLegB(pkt)
			})
			custCall.Relay.SetLegBPacketHook(func(pkt []byte) {
				agentCall.Relay.SendToLegB(pkt)
			})
		}(agent)
		return
	}
}
