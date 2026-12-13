//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/advisor"
	"github.com/Rodrick01/01-nre-orchestrator/internal/fabric"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/ipam"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
	"github.com/Rodrick01/01-nre-orchestrator/internal/sensor"
)

// The test builds one BGP session between spine1 and leaf1 over the link that joins
// their ethernet-1/1 ports in topology.yaml, and removes it when it ends. The addresses
// of the link are test data: the reconciler does not configure links.
const (
	spineName    = "spine1"
	leafName     = "leaf1"
	spineAddress = "192.168.11.0"
	leafAddress  = "192.168.11.1"
	linkBits     = "/31"
	group        = "e2e"

	subinterface = "/interface[name=ethernet-1/1]/subinterface[index=0]"
	binding      = "/network-instance[name=default]/interface[name=ethernet-1/1.0]"
	bgp          = "/network-instance[name=default]/protocols/bgp"
)

func neighborPath(peer string) string {
	return bgp + "/neighbor[peer-address=" + peer + "]"
}

// scriptedModel stands in for an LLM: the test never calls a real API.
type scriptedModel struct {
	name    string
	reply   string
	prompts []string
}

func (m *scriptedModel) Ask(_ context.Context, prompt string) (string, error) {
	m.prompts = append(m.prompts, prompt)
	return m.reply, nil
}

func (m *scriptedModel) Name() string { return m.name }

func raw(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

// linkSide returns what one end of the link needs for the session: an address on the
// port, the port in the default network instance, and the neighbor in a group.
func linkSide(local, peer string, peerASN uint32) []gnmiclient.Update {
	return []gnmiclient.Update{
		{Path: "/interface[name=ethernet-1/1]/admin-state", Value: raw("enable")},
		{Path: subinterface + "/ipv4/admin-state", Value: raw("enable")},
		{Path: subinterface + "/ipv4/address[ip-prefix=" + local + linkBits + "]", Value: raw(struct{}{})},
		{Path: binding, Value: raw(struct{}{})},
		{Path: bgp + "/group[group-name=" + group + "]/admin-state", Value: raw("enable")},
		{Path: neighborPath(peer) + "/peer-group", Value: raw(group)},
		{Path: neighborPath(peer) + "/peer-as", Value: raw(peerASN)},
	}
}

// linkCleanup lists what linkSide created, in an order the router accepts in one Set.
func linkCleanup(peer string) []string {
	return []string{
		neighborPath(peer),
		bgp + "/group[group-name=" + group + "]",
		binding,
		subinterface,
	}
}

// waitFor reads events until one satisfies want, and fails the test when none does in
// time. The events it skips are logged.
func waitFor(t *testing.T, events <-chan sensor.Event, timeout time.Duration, what string, want func(sensor.Event) bool) sensor.Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case event := <-events:
			t.Logf("event: %s %s -> %s on %s", event.Peer, orNone(event.Previous), orNone(event.State), event.Target)
			if want(event) {
				return event
			}
		case <-deadline:
			t.Fatalf("no event in %s: %s", timeout, what)
		}
	}
}

func orNone(state string) string {
	if state == "" {
		return "(none)"
	}
	return state
}

func TestALostSessionOnARouterBecomesAProposal(t *testing.T) {
	cfg, err := gnmiclient.ConfigFromEnv()
	if err != nil {
		t.Fatalf("the test needs the GNMI_* variables of the lab: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	// Both routers get their ASN and their loopback first, as the reconciler leaves them.
	asn := make(map[string]uint32)
	controller := fabric.NewController(logger, cfg)
	for _, name := range []string{spineName, leafName} {
		attrs, err := ipam.DeterministicAllocate(name)
		if err != nil {
			t.Fatal(err)
		}
		asn[name] = attrs.ASN
		if _, err := controller.ReconcileNode(ctx, &netbox.DeviceState{Hostname: name, ASN: attrs.ASN, Loopback: attrs.Loopback}); err != nil {
			t.Fatalf("reconciling %s: %v", name, err)
		}
	}

	spine, err := gnmiclient.DialWriter(cfg, spineName)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := gnmiclient.DialWriter(cfg, leafName)
	if err != nil {
		t.Fatal(err)
	}

	// Whatever happens below, the routers are left without the session.
	t.Cleanup(func() {
		defer spine.Close()
		defer leaf.Close()

		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := leaf.Set(cleanupCtx, linkCleanup(spineAddress), nil); err != nil {
			t.Errorf("removing the session from %s: %v", leafName, err)
		}
		// The test removes the neighbor of the spine itself before it gets here. SR Linux
		// accepts the delete of a path that is already gone.
		if err := spine.Set(cleanupCtx, linkCleanup(leafAddress), nil); err != nil {
			t.Errorf("removing the session from %s: %v", spineName, err)
		}
	})

	if err := spine.Set(ctx, nil, linkSide(spineAddress, leafAddress, asn[leafName])); err != nil {
		t.Fatalf("configuring the session on %s: %v", spineName, err)
	}
	if err := leaf.Set(ctx, nil, linkSide(leafAddress, spineAddress, asn[spineName])); err != nil {
		t.Fatalf("configuring the session on %s: %v", leafName, err)
	}

	// The sensor watches the spine.
	watcher := sensor.NewBGPSessionSensor(logger, cfg, spineName)
	events := make(chan sensor.Event, 256)
	sensorCtx, stopSensor := context.WithCancel(ctx)
	sensorDone := make(chan error, 1)
	go func() { sensorDone <- watcher.Start(sensorCtx, events) }()
	defer func() {
		stopSensor()
		<-sensorDone
	}()

	// The session takes some tens of seconds to come up. The sensor may learn that from
	// its initial values or from a change: either way it must end up knowing it.
	established := false
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		if watcher.Sessions()[leafAddress] == sensor.StateEstablished {
			established = true
			break
		}
	}
	if !established {
		t.Fatalf("the session did not come up: the sensor sees %v", watcher.Sessions())
	}
	t.Logf("session established: the sensor sees %v", watcher.Sessions())

	// The router agrees with the sensor.
	state, err := spine.GetState(ctx, neighborPath(leafAddress)+"/session-state")
	if err != nil {
		t.Fatal(err)
	}
	if len(state) != 1 || string(state[0].Value) != `"established"` {
		t.Fatalf("got %+v from the router, want the session established", state)
	}

	// The session is taken down from the other end.
	if err := leaf.Set(ctx, nil, []gnmiclient.Update{{Path: neighborPath(spineAddress) + "/admin-state", Value: raw("disable")}}); err != nil {
		t.Fatalf("disabling the neighbor on %s: %v", leafName, err)
	}
	lost := waitFor(t, events, time.Minute, "the session going down", func(event sensor.Event) bool {
		return event.Peer == leafAddress && event.SessionLost()
	})
	if lost.Target != spineName || lost.Previous != sensor.StateEstablished || lost.State == "" || lost.Time.IsZero() {
		t.Errorf("got %+v, want a lost session reported by %s with its new state and its time", lost, spineName)
	}
	if age := time.Since(lost.Time); age < -time.Minute || age > 5*time.Minute {
		t.Errorf("the event is dated %s, which is not now", lost.Time)
	}

	// The lost session goes through the advisor, with scripted models in place of the
	// real ones, and comes out as a file.
	thinker := &scriptedModel{name: "scripted-thinker", reply: `{"draft": true}`}
	auditor := &scriptedModel{name: "scripted-auditor", reply: `{"reviewed": true}`}
	path, err := advisor.New(logger, thinker, auditor, advisor.NewStore(t.TempDir())).Propose(ctx, lost)
	if err != nil {
		t.Fatalf("proposing: %v", err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var proposal advisor.Proposal
	if err := json.Unmarshal(written, &proposal); err != nil {
		t.Fatalf("the proposal is not JSON: %v", err)
	}
	if proposal.Event != lost || proposal.Mitigation != `{"reviewed": true}` || proposal.ReviewedBy != "scripted-auditor" {
		t.Errorf("got proposal %+v", proposal)
	}
	if len(thinker.prompts) != 1 || !strings.Contains(thinker.prompts[0], leafAddress) {
		t.Errorf("the thinker should be told which session was lost, got %q", thinker.prompts)
	}
	t.Logf("proposal written to %s", path)

	// The session comes back when the neighbor is enabled again.
	if err := leaf.Set(ctx, nil, []gnmiclient.Update{{Path: neighborPath(spineAddress) + "/admin-state", Value: raw("enable")}}); err != nil {
		t.Fatalf("enabling the neighbor on %s: %v", leafName, err)
	}
	waitFor(t, events, 4*time.Minute, "the session coming back", func(event sensor.Event) bool {
		return event.Peer == leafAddress && event.State == sensor.StateEstablished
	})

	// Removing the neighbor from the spine is reported as a neighbor without a state.
	if err := spine.Set(ctx, []string{neighborPath(leafAddress)}, nil); err != nil {
		t.Fatalf("removing the neighbor from %s: %v", spineName, err)
	}
	removed := waitFor(t, events, time.Minute, "the neighbor being removed", func(event sensor.Event) bool {
		return event.Peer == leafAddress && event.State == ""
	})
	if !removed.SessionLost() {
		t.Errorf("got %+v, want the removal of an established session to count as lost", removed)
	}
	if sessions := watcher.Sessions(); len(sessions) != 0 {
		t.Errorf("the sensor still sees %v", sessions)
	}
}
