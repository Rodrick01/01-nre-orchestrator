package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient/gnmitest"
)

// The tests in this file run the sensor against a gNMI server in the same process, which
// streams the session states in the shape SR Linux uses. None of them reaches a router.

const (
	neighbors = "/network-instance[name=default]/protocols/bgp/neighbor"
	leaf1     = "192.168.11.1"
	leaf2     = "192.168.12.1"
)

func neighborPath(peer string) string {
	return neighbors + "[peer-address=" + peer + "]"
}

func statePath(peer string) string {
	return neighborPath(peer) + "/session-state"
}

// run starts a sensor for the server and returns the channel of its events. The sensor
// is stopped when the test ends.
func run(t *testing.T, server *gnmitest.Server) <-chan Event {
	t.Helper()
	_, events := runSensor(t, server)
	return events
}

func runSensor(t *testing.T, server *gnmitest.Server) (*BGPSessionSensor, <-chan Event) {
	t.Helper()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sensor := NewBGPSessionSensor(logger, server.ClientConfig(), "spine1")
	sensor.minBackoff = time.Millisecond
	sensor.maxBackoff = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan Event, 16)
	done := make(chan error, 1)
	go func() { done <- sensor.Start(ctx, events) }()

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("the sensor stopped with %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the sensor did not stop with its context")
		}
	})

	waitForSubscribers(t, server, 1)
	return sensor, events
}

func waitForSubscribers(t *testing.T, server *gnmitest.Server, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for server.Subscribers() != want {
		if time.Now().After(deadline) {
			t.Fatalf("got %d subscribers, want %d", server.Subscribers(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func next(t *testing.T, events <-chan Event) Event {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("no event arrived")
		return Event{}
	}
}

func TestSensorReportsALostSession(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetState(statePath(leaf1), "established")
	events := run(t, server)

	server.SetState(statePath(leaf1), "idle")

	// The state the router had when the sensor started is not a change: the first event
	// is the session going down.
	event := next(t, events)
	if event.Target != "spine1" || event.Peer != leaf1 || event.Previous != "established" || event.State != "idle" {
		t.Errorf("got %+v", event)
	}
	if !event.SessionLost() {
		t.Error("a session that leaves established is lost")
	}
	if event.Time.IsZero() {
		t.Error("the event should carry the time of the notification")
	}
}

func TestSensorReportsEveryChangeOnce(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetState(statePath(leaf1), "active")
	events := run(t, server)

	// SR Linux was seen to send the same state twice: the repeat is not an event.
	server.SetState(statePath(leaf1), "active")
	server.SetState(statePath(leaf1), "opensent")
	server.SetState(statePath(leaf1), "opensent")
	server.SetState(statePath(leaf1), "established")

	first, second := next(t, events), next(t, events)
	if first.Previous != "active" || first.State != "opensent" {
		t.Errorf("first event: got %+v, want active to opensent", first)
	}
	if second.Previous != "opensent" || second.State != "established" {
		t.Errorf("second event: got %+v, want opensent to established", second)
	}
	if first.SessionLost() || second.SessionLost() {
		t.Error("a session that comes up is not lost")
	}
}

func TestSensorReportsANeighborAddedAndRemoved(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetState(statePath(leaf1), "established")
	events := run(t, server)

	server.SetState(statePath(leaf2), "active")
	added := next(t, events)
	if added.Peer != leaf2 || added.Previous != "" || added.State != "active" {
		t.Errorf("got %+v, want the new neighbor with no previous state", added)
	}

	server.DeleteState(neighborPath(leaf1))
	removed := next(t, events)
	if removed.Peer != leaf1 || removed.Previous != "established" || removed.State != "" {
		t.Errorf("got %+v, want the removed neighbor with no state", removed)
	}
	if !removed.SessionLost() {
		t.Error("removing a neighbor whose session was up loses the session")
	}
}

func TestSensorSubscribesAgainAndReportsWhatItMissed(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetState(statePath(leaf1), "established")
	events := run(t, server)

	server.DropSubscribers()
	// The session goes down while no stream is open.
	server.SetState(statePath(leaf1), "active")

	event := next(t, events)
	if event.Peer != leaf1 || event.Previous != "established" || event.State != "active" {
		t.Errorf("got %+v, want the change that happened while the stream was down", event)
	}
	waitForSubscribers(t, server, 1)
}

func TestSensorReportsANeighborRemovedWhileNoStreamWasOpen(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sensor := NewBGPSessionSensor(logger, gnmiclient.Config{}, "spine1")
	ctx := context.Background()

	// subscription feeds the sensor what one stream sends first: the state of every peer
	// the router has, and then the marker that ends the initial values.
	subscription := func(peers ...string) []Event {
		sensor.beginSubscription()
		var events []Event
		for _, peer := range peers {
			events = append(events, sensor.record(ctx, gnmiclient.Notification{
				Time:    time.Unix(1, 0),
				Updates: []gnmiclient.Update{{Path: statePath(peer), Value: json.RawMessage(`"established"`)}},
			})...)
		}
		return append(events, sensor.record(ctx, gnmiclient.Notification{Sync: true})...)
	}

	if events := subscription(leaf1, leaf2); len(events) != 0 {
		t.Fatalf("got %+v, want no event for the sessions the router had at the start", events)
	}

	// The second stream does not report leaf1: the neighbor was removed while no stream
	// was open, so the router never sent a delete for it.
	events := subscription(leaf2)
	if len(events) != 1 {
		t.Fatalf("got %+v, want one event", events)
	}
	removed := events[0]
	if removed.Target != "spine1" || removed.Peer != leaf1 || removed.Previous != "established" || removed.State != "" {
		t.Errorf("got %+v, want the removed neighbor with no state", removed)
	}
	if removed.Time.IsZero() {
		t.Error("the event should carry the time the sensor found out")
	}
	if !removed.SessionLost() {
		t.Error("removing a neighbor whose session was up loses the session")
	}
	if sessions := sensor.Sessions(); len(sessions) != 1 || sessions[leaf2] != "established" {
		t.Errorf("got %v, want only the session that is still there", sessions)
	}

	// A third stream that reports the same peers has nothing to say.
	if events := subscription(leaf2); len(events) != 0 {
		t.Errorf("got %+v, want no event when nothing changed", events)
	}
}

func TestSessionsReturnsTheLastStateOfEveryPeer(t *testing.T) {
	server := gnmitest.Start(t)
	server.SetState(statePath(leaf1), "established")
	server.SetState(statePath(leaf2), "active")
	sensor, events := runSensor(t, server)

	server.SetState(statePath(leaf2), "established")
	next(t, events)

	sessions := sensor.Sessions()
	if len(sessions) != 2 || sessions[leaf1] != "established" || sessions[leaf2] != "established" {
		t.Errorf("got %v, want both sessions established", sessions)
	}
}

func TestStartReportsAConfigurationThatCannotWork(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sensor := NewBGPSessionSensor(logger, gnmiclient.Config{AddressTemplate: "{hostname}:57400"}, "spine1")

	if err := sensor.Start(context.Background(), make(chan Event)); err == nil {
		t.Error("expected an error for a configuration without credentials")
	}
}

func TestSessionState(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		value string
		peer  string
		state string
	}{
		{"as a subscription reports it", neighborPath(leaf1), `{"session-state": "active"}`, leaf1, "active"},
		{"as a Get of the leaf reports it", statePath(leaf1), `"established"`, leaf1, "established"},
		{"IPv6 peer", neighborPath("2001:db8::1"), `{"session-state": "idle"}`, "2001:db8::1", "idle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peer, state, err := sessionState(gnmiclient.Update{Path: tt.path, Value: json.RawMessage(tt.value)})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if peer != tt.peer || state != tt.state {
				t.Errorf("got %s in %s, want %s in %s", peer, state, tt.peer, tt.state)
			}
		})
	}
}

func TestSessionStateRejectsOtherUpdates(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		value string
	}{
		{"another leaf of the neighbor", neighborPath(leaf1) + "/peer-as", `65101`},
		{"neighbor without the leaf", neighborPath(leaf1), `{"peer-as": 65101}`},
		{"path outside BGP", "/system/name/host-name", `"spine1"`},
		{"state that is not a string", statePath(leaf1), `5`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peer, state, err := sessionState(gnmiclient.Update{Path: tt.path, Value: json.RawMessage(tt.value)})
			if err == nil {
				t.Errorf("expected an error, got %s in %s", peer, state)
			}
		})
	}
}
