package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"datacenter-reconciler/internal/netbox"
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

func newTestReconciler(nb netbox.Client) *Reconciler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewReconciler(logger, nb, 2, time.Second)
}

func TestRunRecordsTheLoopbackOfEveryValidNode(t *testing.T) {
	nb := &fakeNetbox{devices: []*netbox.DeviceState{
		{Hostname: "spine1", Role: "spine"},
		{Hostname: "leaf2", Role: "leaf"},
		{Hostname: "border-router", Role: "leaf"},
	}}

	if err := newTestReconciler(nb).Run(context.Background()); err != nil {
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
}

func TestRunKeepsGoingWhenNetBoxRejectsALoopback(t *testing.T) {
	nb := &fakeNetbox{
		devices: []*netbox.DeviceState{{Hostname: "leaf1", Role: "leaf"}, {Hostname: "leaf2", Role: "leaf"}},
		ensure:  errors.New("NetBox answered HTTP 500"),
	}

	if err := newTestReconciler(nb).Run(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nb.loopbacks) != 2 {
		t.Errorf("got %d nodes tried, want both", len(nb.loopbacks))
	}
}

func TestRunReturnsTheInventoryError(t *testing.T) {
	boom := errors.New("connection refused")
	nb := &fakeNetbox{fetchErr: boom}

	if err := newTestReconciler(nb).Run(context.Background()); !errors.Is(err, boom) {
		t.Errorf("got %v, want it to wrap %v", err, boom)
	}
}

func TestRunWithAnEmptyInventory(t *testing.T) {
	if err := newTestReconciler(&fakeNetbox{}).Run(context.Background()); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
