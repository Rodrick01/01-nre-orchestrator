// Package engine reconciles the fabric against the inventory in NetBox.
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/ipam"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

// Fabric is what the reconciler needs from the layer that configures the routers.
type Fabric interface {
	// ReconcileNode makes the router of state match it and reports whether it had to
	// write to the router.
	ReconcileNode(ctx context.Context, state *netbox.DeviceState) (changed bool, err error)
}

// Reconciler walks the inventory and reconciles every node.
type Reconciler struct {
	logger      *slog.Logger
	netbox      netbox.Client
	fabric      Fabric
	maxWorkers  int
	nodeTimeout time.Duration
}

// NewReconciler returns a reconciler that works on at most maxWorkers nodes at a time and
// gives each node nodeTimeout.
func NewReconciler(logger *slog.Logger, nb netbox.Client, fabric Fabric, maxWorkers int, nodeTimeout time.Duration) *Reconciler {
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	return &Reconciler{
		logger:      logger,
		netbox:      nb,
		fabric:      fabric,
		maxWorkers:  maxWorkers,
		nodeTimeout: nodeTimeout,
	}
}

// outcome is how the work on one node ended.
type outcome int

const (
	skipped outcome = iota
	unchanged
	changed
	failed
)

// Run reconciles every device in the inventory once. A node that fails is logged and
// does not stop the others; when the run is over, the failures are returned as one error.
func (r *Reconciler) Run(ctx context.Context) error {
	devices, err := r.netbox.FetchDesiredState(ctx)
	if err != nil {
		return fmt.Errorf("reading the inventory: %w", err)
	}
	if len(devices) == 0 {
		r.logger.InfoContext(ctx, "nothing to reconcile")
		return nil
	}

	r.logger.InfoContext(ctx, "reconciling", slog.Int("devices", len(devices)))

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		counts = make(map[outcome]int)
	)
	slots := make(chan struct{}, r.maxWorkers)

	for _, device := range devices {
		wg.Add(1)
		go func() {
			defer wg.Done()

			slots <- struct{}{}
			defer func() { <-slots }()

			nodeCtx, cancel := context.WithTimeout(ctx, r.nodeTimeout)
			defer cancel()

			result := r.reconcileNode(nodeCtx, device)

			mu.Lock()
			counts[result]++
			mu.Unlock()
		}()
	}

	wg.Wait()
	r.logger.InfoContext(ctx, "done",
		slog.Int("changed", counts[changed]),
		slog.Int("unchanged", counts[unchanged]),
		slog.Int("skipped", counts[skipped]),
		slog.Int("failed", counts[failed]),
	)

	if counts[failed] > 0 {
		return fmt.Errorf("%d of %d nodes were not reconciled", counts[failed], len(devices))
	}
	return nil
}

// reconcileNode works out the ASN and the loopback of one node, records the loopback in
// NetBox and hands the node to the fabric.
func (r *Reconciler) reconcileNode(ctx context.Context, state *netbox.DeviceState) outcome {
	logger := r.logger.With(slog.String("hostname", state.Hostname))

	attrs, err := ipam.DeterministicAllocate(state.Hostname)
	if err != nil {
		logger.ErrorContext(ctx, "node skipped", slog.String("error", err.Error()))
		return skipped
	}
	state.ASN = attrs.ASN
	state.Loopback = attrs.Loopback

	// A failure to record the address does not stop the node: NetBox is the record, not
	// the source of the address.
	if err := r.netbox.EnsureLoopbackExists(ctx, state.Hostname, state.Loopback); err != nil {
		logger.WarnContext(ctx, "loopback not recorded in NetBox", slog.String("error", err.Error()))
	}

	wrote, err := r.fabric.ReconcileNode(ctx, state)
	if err != nil {
		logger.ErrorContext(ctx, "node not reconciled", slog.String("error", err.Error()))
		return failed
	}
	logger.InfoContext(ctx, "node reconciled", slog.Bool("changed", wrote))
	if wrote {
		return changed
	}
	return unchanged
}
