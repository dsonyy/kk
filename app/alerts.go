package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"
)

// alert is a notification for the user: a session that now waits for them, or a konduktor that wrote to them.
type alert struct {
	ID           string `json:"id"`
	Conversation string `json:"conversation"`
	Konduktor    bool   `json:"konduktor,omitempty"`
	Title        string `json:"title"`
	// Kind is attention, escalation, exited or message; Text is the attention, the escalation reason or the message.
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// alertState is what the user was last told about a conversation.
type alertState struct {
	waiting    bool
	attention  string
	raises     int
	escalation string
	turnEnded  time.Time
}

// bootID keeps the alert ids of one run of the server apart from those of the next.
var bootID = strconv.FormatInt(time.Now().UnixNano(), 36)

// claimFor is how long a claim on an alert is kept: long enough for every client to have answered.
const claimFor = time.Minute

// alertUser tells the clients when c starts to wait for the user or a konduktor wrote to them. The first tick only takes
// note, so a restart repeats nothing.
func (s *Server) alertUser(c Conversation, now time.Time) {
	if c.Integration != "" {
		return
	}
	s.mu.Lock()
	raises := s.raises[c.ID]
	quiet := now.Sub(s.controls[c.ID]) < controlQuiet
	s.mu.Unlock()
	cur := alertState{waiting: c.WaitingFor(s.cfg().coordinator()) == waitingUser, attention: c.Attention, raises: raises, escalation: c.Escalation, turnEnded: c.TurnEnded}
	prev := s.alerted[c.ID]
	s.alerted[c.ID] = cur
	if !cur.waiting || quiet || s.ticks == 1 || c.Attention == "" && c.Status == statusIdle && !c.TurnEnded.After(c.Launched) {
		return
	}
	a := alert{Conversation: c.ID, Konduktor: c.Role != "", Title: c.shownTitle()}
	switch {
	case c.Attention != "" && (!prev.waiting || c.Attention != prev.attention || raises > prev.raises):
		a.Kind, a.Text = "attention", c.Attention
	case c.Escalation != "" && (!prev.waiting || c.Escalation != prev.escalation):
		a.Kind, a.Text = "escalation", c.Escalation
	case c.Status == statusExited && (!prev.waiting || c.TurnEnded.After(prev.turnEnded)):
		a.Kind = "exited"
	case !prev.waiting || c.TurnEnded.After(prev.turnEnded):
		a.Kind, a.Text = "message", s.lastSaid(c)
	default:
		return
	}
	if !s.cfg().Notifications {
		return
	}
	a.Text = shorten(a.Text, 200)
	s.mu.Lock()
	s.alerts++
	a.ID = bootID + "-" + strconv.Itoa(s.alerts)
	s.mu.Unlock()
	data, _ := json.Marshal(a)
	log.Printf("notify the user about %s (%s)", c.ID, a.Kind)
	s.send(fmt.Sprintf("event: notification\ndata: %s\n\n", data))
}

// lastSaid is the last text the agent wrote.
func (s *Server) lastSaid(c Conversation) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.tails[c.ID]; t != nil {
		for i := len(t.Events) - 1; i >= 0; i-- {
			if t.Events[i].Kind == kindAssistant && t.Events[i].Text != "" {
				return t.Events[i].Text
			}
		}
	}
	return ""
}

// handleClaim lets the first client that answers an alert decide on it: one shows it, or one where the user looks at the
// session already keeps every other from showing it. Only the first gets won.
func (s *Server) handleClaim(r *http.Request) (any, error) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	_, taken := s.claims[id]
	if !taken {
		s.claims[id] = time.Now()
	}
	return map[string]bool{"won": !taken}, nil
}

func (s *Server) forgetClaims(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, at := range s.claims {
		if now.Sub(at) > claimFor {
			delete(s.claims, id)
		}
	}
}
