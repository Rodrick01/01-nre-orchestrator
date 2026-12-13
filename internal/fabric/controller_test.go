package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient/gnmitest"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

// The tests in this file run the controller against a gNMI server in the same process.
// None of them reaches a router.

const (
	spine1Address = addressListPath + "[ip-prefix=10.0.0.11/32]"
	staleAddress  = addressListPath + "[ip-prefix=10.0.0.99/32]"
)

func spine1() *netbox.DeviceState {
	return &netbox.DeviceState{Hostname: "spine1", Role: "spine", ASN: 65000, Loopback: "10.0.0.11/32"}
}

// spine1Config is what a router holds once spine1 is reconciled.
func spine1Config() map[string]string {
	return map[string]string{
		ipv4AdminPath:   `"enable"`,
		spine1Address:   `{}`,
		bindingPath:     `{}`,
		asnPath:         `65000`,
		routerIDPath:    `"10.0.0.11"`,
		ipv4UnicastPath: `"enable"`,
	}
}

// preload configures the server as if spine1 had been reconciled before.
func preload(server *gnmitest.Server) {
	for path, value := range spine1Config() {
		server.SetConfig(path, json.RawMessage(value))
	}
}

// addressFamilyRule is a rule of the SR Linux data model: a BGP instance needs an address
// family. A router refuses a Set that breaks it.
func addressFamilyRule(config map[string]json.RawMessage) error {
	_, hasBGP := config[asnPath]
	if hasBGP && string(config[ipv4UnicastPath]) != `"enable"` {
		return errors.New("one of the address families must be enabled")
	}
	return nil
}

func newTestController(server *gnmitest.Server) *Controller {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewController(logger, server.ClientConfig())
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestReconcileNodeConfiguresAnEmptyRouter(t *testing.T) {
	server := gnmitest.Start(t)
	server.RejectSets(addressFamilyRule)

	changed, err := newTestController(server).ReconcileNode(testContext(t), spine1())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Error("an empty router should be reported as changed")
	}

	if got, want := server.Config(), spine1Config(); !reflect.DeepEqual(got, want) {
		t.Errorf("got configuration %v, want %v", got, want)
	}

	// One Set carries everything: the router commits it as a whole, and BGP without its
	// address family would be refused.
	sets := server.Sets()
	if len(sets) != 1 {
		t.Fatalf("got %d Set requests, want 1", len(sets))
	}
	if len(sets[0].GetUpdate()) != 6 || len(sets[0].GetDelete()) != 0 || len(sets[0].GetReplace()) != 0 {
		t.Errorf("got %d updates, %d deletes and %d replaces, want 6 updates only",
			len(sets[0].GetUpdate()), len(sets[0].GetDelete()), len(sets[0].GetReplace()))
	}
}

func TestReconcileNodeDoesNotWriteTwice(t *testing.T) {
	server := gnmitest.Start(t)
	controller := newTestController(server)

	if _, err := controller.ReconcileNode(testContext(t), spine1()); err != nil {
		t.Fatalf("first run: unexpected error: %v", err)
	}
	changed, err := controller.ReconcileNode(testContext(t), spine1())
	if err != nil {
		t.Fatalf("second run: unexpected error: %v", err)
	}

	if changed {
		t.Error("the second run should report no change")
	}
	if got := len(server.Sets()); got != 1 {
		t.Errorf("got %d Set requests after two runs, want the one of the first run", got)
	}
	if got := server.Gets(); got != 2 {
		t.Errorf("got %d Get requests, want one per run", got)
	}
}

func TestReconcileNodeWritesOnlyWhatDiffers(t *testing.T) {
	server := gnmitest.Start(t)
	preload(server)
	server.SetConfig(asnPath, 65001)

	changed, err := newTestController(server).ReconcileNode(testContext(t), spine1())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Error("a router with another ASN should be reported as changed")
	}

	sets := server.Sets()
	if len(sets) != 1 || len(sets[0].GetUpdate()) != 1 || len(sets[0].GetDelete()) != 0 {
		t.Fatalf("got %v, want one Set with one update", sets)
	}
	if got := gnmiclient.PathString(sets[0].GetUpdate()[0].GetPath()); got != asnPath {
		t.Errorf("got an update of %s, want the ASN", got)
	}
	if got := server.Config()[asnPath]; got != "65000" {
		t.Errorf("got ASN %s, want 65000", got)
	}
}

func TestReconcileNodeReplacesAnAddressOutsideThePlan(t *testing.T) {
	server := gnmitest.Start(t)
	preload(server)
	server.SetConfig(staleAddress, struct{}{})

	if _, err := newTestController(server).ReconcileNode(testContext(t), spine1()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sets := server.Sets()
	if len(sets) != 1 || len(sets[0].GetUpdate()) != 0 || len(sets[0].GetDelete()) != 1 {
		t.Fatalf("got %v, want one Set with one delete", sets)
	}
	if got, want := server.Config(), spine1Config(); !reflect.DeepEqual(got, want) {
		t.Errorf("got configuration %v, want %v", got, want)
	}
}

func TestReconcileNodeReturnsTheErrorOfTheRouter(t *testing.T) {
	server := gnmitest.Start(t)
	server.RejectSets(func(map[string]json.RawMessage) error {
		return errors.New("commit refused")
	})

	changed, err := newTestController(server).ReconcileNode(testContext(t), spine1())
	if err == nil || !strings.Contains(err.Error(), "commit refused") {
		t.Errorf("got %v, want the reason the router gave", err)
	}
	if changed {
		t.Error("a refused Set is not a change")
	}
}

func TestReconcileNodeRejectsAStateItCannotApply(t *testing.T) {
	tests := []struct {
		name  string
		state netbox.DeviceState
	}{
		{"no loopback", netbox.DeviceState{Hostname: "spine1", ASN: 65000}},
		{"loopback that is not a /32", netbox.DeviceState{Hostname: "spine1", ASN: 65000, Loopback: "10.0.0.0/24"}},
		{"IPv6 loopback", netbox.DeviceState{Hostname: "spine1", ASN: 65000, Loopback: "2001:db8::1/128"}},
		{"no ASN", netbox.DeviceState{Hostname: "spine1", Loopback: "10.0.0.11/32"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := gnmitest.Start(t)

			if _, err := newTestController(server).ReconcileNode(testContext(t), &tt.state); err == nil {
				t.Error("expected an error")
			}
			if server.Gets() != 0 || len(server.Sets()) != 0 {
				t.Error("the router should not be contacted")
			}
		})
	}
}

func TestPlanReportsAnAnswerItCannotRead(t *testing.T) {
	want := desired{asn: 65000}
	current := []gnmiclient.Update{{Path: ipv4Path, Value: json.RawMessage(`{"address": "not a list"}`)}}

	if _, _, err := plan(want, current); err == nil {
		t.Error("expected an error")
	}
}
