package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

// fakeNetbox serves a fixed inventory and records the loopbacks it is asked to keep.
type fakeNetbox struct {
	devices  []*netbox.DeviceState
	fetchErr error
	ensure   error

	mu        sync.Mutex
	loopbacks map[string]string
}

func (f *fakeNetbox) FetchDesiredState(context.Context) ([]*netbox.DeviceState, error) {
	return f.devices, f.fetchErr
}

func (f *fakeNetbox) EnsureLoopbackExists(_ context.Context, hostname, address string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loopbacks == nil {
		f.loopbacks = make(map[string]string)
	}
	f.loopbacks[hostname] = address
	return f.ensure
}

// fakeFabric records the nodes it is handed. A node in failing returns an error, and a
// node in inSync reports that nothing was written.
type fakeFabric struct {
	failing map[string]bool
	inSync  map[string]bool

	mu    sync.Mutex
	nodes []string
}

func (f *fakeFabric) ReconcileNode(_ context.Context, state *netbox.DeviceState) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nodes = append(f.nodes, state.Hostname)
	if f.failing[state.Hostname] {
		return false, errors.New("gNMI Set failed")
	}
	return !f.inSync[state.Hostname], nil
}

func (f *fakeFabric) reconciled() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	nodes := append([]string(nil), f.nodes...)
	sort.Strings(nodes)
	return strings.Join(nodes, " ")
}

func newTestReconciler(nb netbox.Client, fabric Fabric) *Reconciler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewReconciler(logger, nb, fabric, 2, time.Second)
}

func TestRunRecordsTheLoopbackOfEveryValidNode(t *testing.T) {
	nb := &fakeNetbox{devices: []*netbox.DeviceState{
		{Hostname: "spine1", Role: "spine"},
		{Hostname: "leaf2", Role: "leaf"},
		{Hostname: "border-router", Role: "leaf"},
	}}
	fabric := &fakeFabric{}

	if err := newTestReconciler(nb, fabric).Run(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := map[string]string{"spine1": "10.0.0.11/32", "leaf2": "10.0.0.102/32"}
	if len(nb.loopbacks) != len(want) {
		t.Fatalf("got loopbacks %v, want %v", nb.loopbacks, want)
	}
	for hostname, address := range want {
		if nb.loopbacks[hostname] != address {
			t.Errorf("got %q for %s, want %q", nb.loopbacks[hostname], hostname, address)
		}
	}

	if spine := nb.devices[0]; spine.ASN != 65000 || spine.Loopback != "10.0.0.11/32" {
		t.Errorf("the state of spine1 was not filled in: %+v", *spine)
	}
	if skipped := nb.devices[2]; skipped.ASN != 0 || skipped.Loopback != "" {
		t.Errorf("a node with a name outside the plan should be left alone: %+v", *skipped)
	}
	if got := fabric.reconciled(); got != "leaf2 spine1" {
		t.Errorf("the fabric was handed %q, want the two nodes inside the plan", got)
	}
}

func TestRunKeepsGoingWhenNetBoxRejectsALoopback(t *testing.T) {
	nb := &fakeNetbox{
		devices: []*netbox.DeviceState{{Hostname: "leaf1", Role: "leaf"}, {Hostname: "leaf2", Role: "leaf"}},
		ensure:  errors.New("NetBox answered HTTP 500"),
	}
	fabric := &fakeFabric{}

	if err := newTestReconciler(nb, fabric).Run(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nb.loopbacks) != 2 {
		t.Errorf("got %d nodes tried, want both", len(nb.loopbacks))
	}
	if got := fabric.reconciled(); got != "leaf1 leaf2" {
		t.Errorf("the fabric was handed %q, want both nodes", got)
	}
}

func TestRunReportsTheNodesThatFailedAfterTryingAll(t *testing.T) {
	nb := &fakeNetbox{devices: []*netbox.DeviceState{
		{Hostname: "spine1", Role: "spine"},
		{Hostname: "leaf1", Role: "leaf"},
		{Hostname: "leaf2", Role: "leaf"},
	}}
	fabric := &fakeFabric{failing: map[string]bool{"leaf1": true}}

	err := newTestReconciler(nb, fabric).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Errorf("got %v, want an error that counts the node that failed", err)
	}
	if got := fabric.reconciled(); got != "leaf1 leaf2 spine1" {
		t.Errorf("the fabric was handed %q, want every node", got)
	}
}

func TestRunSucceedsWhenNothingHadToBeWritten(t *testing.T) {
	nb := &fakeNetbox{devices: []*netbox.DeviceState{{Hostname: "spine1", Role: "spine"}}}
	fabric := &fakeFabric{inSync: map[string]bool{"spine1": true}}

	if err := newTestReconciler(nb, fabric).Run(context.Background()); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestRunReturnsTheInventoryError(t *testing.T) {
	boom := errors.New("connection refused")
	nb := &fakeNetbox{fetchErr: boom}

	if err := newTestReconciler(nb, &fakeFabric{}).Run(context.Background()); !errors.Is(err, boom) {
		t.Errorf("got %v, want it to wrap %v", err, boom)
	}
}

func TestRunWithAnEmptyInventory(t *testing.T) {
	if err := newTestReconciler(&fakeNetbox{}, &fakeFabric{}).Run(context.Background()); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
