// Package sensor watches the BGP sessions of a router over a gNMI subscription and
// reports every change of state.
package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
)

// sessionStatePath is the state of every BGP session of the default network instance in
// the SR Linux data model. The values are idle, connect, active, opensent, openconfirm
// and established.
const sessionStatePath = "/network-instance[name=default]/protocols/bgp/neighbor[peer-address=*]/session-state"

// StateEstablished is the state of a session that is up.
const StateEstablished = "established"

// Event is one change of state of a BGP session.
type Event struct {
	// Target is the name of the router that reported the change.
	Target string `json:"target"`

	// Peer is the address of the neighbor.
	Peer string `json:"peer"`

	// Previous is the state before the change. It is empty for a neighbor that was
	// configured while the sensor was running.
	Previous string `json:"previous_state"`

	// State is the state after the change. It is empty when the neighbor was removed from
	// the router.
	State string `json:"state"`

	// Time is when the router recorded the change. For a neighbor that was removed while
	// no stream was open, the router reports no time: it is when the sensor found out.
	Time time.Time `json:"time"`
}

// SessionLost reports whether the event is a session that was up and no longer is.
func (e Event) SessionLost() bool {
	return e.Previous == StateEstablished && e.State != StateEstablished
}

// BGPSessionSensor reports the changes of state of the BGP sessions of one router.
type BGPSessionSensor struct {
	logger *slog.Logger
	gnmi   gnmiclient.Config
	target string

	// The wait before a new subscription grows from minBackoff to maxBackoff while the
	// router cannot be reached.
	minBackoff time.Duration
	maxBackoff time.Duration

	mu sync.Mutex

	// states is the last state seen for each peer. It outlives a subscription, so a
	// change that happened while the stream was down is reported when it comes back.
	states map[string]string

	// synced is set once the first subscription has delivered its initial values. Until
	// then a state is recorded without an event: it is not a change.
	synced bool

	// initial holds the peers that the current subscription has reported so far. It is nil
	// once the subscription has delivered its initial values.
	initial map[string]struct{}
}

// NewBGPSessionSensor returns a sensor for the router named target, reached with cfg.
func NewBGPSessionSensor(logger *slog.Logger, cfg gnmiclient.Config, target string) *BGPSessionSensor {
	return &BGPSessionSensor{
		logger:     logger.With(slog.String("target", target)),
		gnmi:       cfg,
		target:     target,
		minBackoff: time.Second,
		maxBackoff: 30 * time.Second,
		states:     make(map[string]string),
	}
}

// Sessions returns the last state the sensor has seen for each peer.
func (s *BGPSessionSensor) Sessions() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.states)
}

// Start subscribes to the session states and sends an event for every change until ctx is
// done. When the stream breaks it subscribes again, after a wait that grows while the
// router stays out of reach. It returns the error of ctx, or the error of a
// configuration that cannot work.
func (s *BGPSessionSensor) Start(ctx context.Context, events chan<- Event) error {
	client, err := gnmiclient.Dial(s.gnmi, s.target)
	if err != nil {
		return err
	}
	defer client.Close()

	backoff := s.minBackoff
	for {
		received := false
		s.beginSubscription()
		err := client.Subscribe(ctx, []string{sessionStatePath}, func(notification gnmiclient.Notification) error {
			received = true
			for _, event := range s.record(ctx, notification) {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case events <- event:
				}
			}
			return nil
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// A stream that delivered something was working: start the waits over.
		if received {
			backoff = s.minBackoff
		}
		s.logger.WarnContext(ctx, "subscription lost, subscribing again",
			slog.String("error", err.Error()),
			slog.String("wait", backoff.String()),
		)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.maxBackoff)
	}
}

// beginSubscription starts the list of the peers that a new stream reports before the
// marker that ends its initial values.
func (s *BGPSessionSensor) beginSubscription() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initial = make(map[string]struct{})
}

// endOfInitialValues handles the marker that ends the initial values of a stream. On the
// first stream it notes that the sensor now knows every session. On a later stream, a
// peer that the sensor knew and the router did not report again was removed while no
// stream was open. No delete comes for it, so it is reported here. The caller holds the
// lock.
func (s *BGPSessionSensor) endOfInitialValues(ctx context.Context) []Event {
	reported := s.initial
	s.initial = nil

	if !s.synced {
		s.synced = true
		s.logger.InfoContext(ctx, "watching BGP sessions", slog.Int("sessions", len(s.states)))
		return nil
	}
	if reported == nil {
		return nil
	}

	var gone []string
	for peer := range s.states {
		if _, again := reported[peer]; !again {
			gone = append(gone, peer)
		}
	}
	sort.Strings(gone)

	now := time.Now().UTC()
	events := make([]Event, 0, len(gone))
	for _, peer := range gone {
		events = append(events, Event{Target: s.target, Peer: peer, Previous: s.states[peer], Time: now})
		delete(s.states, peer)
	}
	return events
}

// record updates the known states with one notification and returns the changes.
func (s *BGPSessionSensor) record(ctx context.Context, notification gnmiclient.Notification) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()

	if notification.Sync {
		return s.endOfInitialValues(ctx)
	}

	var events []Event
	for _, update := range notification.Updates {
		peer, state, err := sessionState(update)
		if err != nil {
			s.logger.WarnContext(ctx, "update ignored", slog.String("path", update.Path), slog.String("error", err.Error()))
			continue
		}

		previous, known := s.states[peer]
		s.states[peer] = state
		if s.initial != nil {
			s.initial[peer] = struct{}{}
		}
		// SR Linux repeats a state it has already sent: only a difference is a change.
		if previous == state || (!known && !s.synced) {
			continue
		}
		events = append(events, Event{Target: s.target, Peer: peer, Previous: previous, State: state, Time: notification.Time})
	}

	for _, deleted := range notification.Deletes {
		for _, peer := range s.removedPeers(deleted) {
			events = append(events, Event{Target: s.target, Peer: peer, Previous: s.states[peer], Time: notification.Time})
			delete(s.states, peer)
		}
	}
	return events
}

// sessionState reads the peer and its state out of one update.
//
// SR Linux was seen to answer in two shapes. A subscription reports the leaf under the
// path of the neighbor, as the object {"session-state": "active"}. A Get of the leaf
// reports it under its own path, as the string "active". Both are read.
func sessionState(update gnmiclient.Update) (peer, state string, err error) {
	path, err := gnmiclient.ParsePath(update.Path)
	if err != nil {
		return "", "", err
	}

	elems := path.GetElem()
	for i, elem := range elems {
		if elem.GetName() != "neighbor" {
			continue
		}
		peer = elem.GetKey()["peer-address"]
		if peer == "" {
			break
		}

		switch {
		case i == len(elems)-1:
			var neighbor struct {
				State *string `json:"session-state"`
			}
			if err := json.Unmarshal(update.Value, &neighbor); err != nil {
				return "", "", err
			}
			if neighbor.State == nil {
				return "", "", fmt.Errorf("no session-state in %s", update.Value)
			}
			return peer, *neighbor.State, nil

		case i == len(elems)-2 && elems[i+1].GetName() == "session-state":
			if err := json.Unmarshal(update.Value, &state); err != nil {
				return "", "", err
			}
			return peer, state, nil
		}
		break
	}
	return "", "", errors.New("not the session state of a neighbor")
}

// removedPeers returns the known peers that a deleted path takes away: one neighbor when
// the path names it, and every neighbor when the path is above the list. The caller holds
// the lock.
func (s *BGPSessionSensor) removedPeers(deleted string) []string {
	path, err := gnmiclient.ParsePath(deleted)
	if err != nil {
		return nil
	}
	for _, elem := range path.GetElem() {
		if elem.GetName() != "neighbor" {
			continue
		}
		if peer := elem.GetKey()["peer-address"]; peer != "" && peer != "*" {
			if _, known := s.states[peer]; known {
				return []string{peer}
			}
			return nil
		}
	}

	peers := make([]string, 0, len(s.states))
	for peer := range s.states {
		peers = append(peers, peer)
	}
	sort.Strings(peers)
	return peers
}
