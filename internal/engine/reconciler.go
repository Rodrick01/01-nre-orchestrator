// Package engine reconciles the fabric against the inventory in NetBox.
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"datacenter-reconciler/internal/fabric"
	"datacenter-reconciler/internal/ipam"
	"datacenter-reconciler/internal/netbox"
)

// Reconciler walks the inventory and reconciles every node.
type Reconciler struct {
	logger      *slog.Logger
	netbox      netbox.Client
	maxWorkers  int
	nodeTimeout time.Duration
}

// NewReconciler returns a reconciler that works on at most maxWorkers nodes at a time and
// gives each node nodeTimeout.
func NewReconciler(logger *slog.Logger, nb netbox.Client, maxWorkers int, nodeTimeout time.Duration) *Reconciler {
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	return &Reconciler{
		logger:      logger,
		netbox:      nb,
		maxWorkers:  maxWorkers,
		nodeTimeout: nodeTimeout,
	}
}

// Run reconciles every device in the inventory once. A node that fails is logged and
// does not stop the others.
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

	var wg sync.WaitGroup
	slots := make(chan struct{}, r.maxWorkers)

	for _, device := range devices {
		wg.Add(1)
		go func() {
			defer wg.Done()

			slots <- struct{}{}
			defer func() { <-slots }()

			nodeCtx, cancel := context.WithTimeout(ctx, r.nodeTimeout)
			defer cancel()

			r.reconcileNode(nodeCtx, device)
		}()
	}

	wg.Wait()
	r.logger.InfoContext(ctx, "done")
	return nil
}

// reconcileNode works out the ASN and the loopback of one node, records the loopback in
// NetBox and hands the node to the fabric controller.
func (r *Reconciler) reconcileNode(ctx context.Context, state *netbox.DeviceState) {
	logger := r.logger.With(slog.String("hostname", state.Hostname))

	attrs, err := ipam.DeterministicAllocate(state.Hostname)
	if err != nil {
		logger.ErrorContext(ctx, "node skipped", slog.String("error", err.Error()))
		return
	}
	state.ASN = attrs.ASN
	state.Loopback = attrs.Loopback

	// A failure to record the address does not stop the node: NetBox is the record, not
	// the source of the address.
	if err := r.netbox.EnsureLoopbackExists(ctx, state.Hostname, state.Loopback); err != nil {
		logger.WarnContext(ctx, "loopback not recorded in NetBox", slog.String("error", err.Error()))
	}

	controller := fabric.NewGNMIController(r.logger, state.Hostname)
	if err := controller.ReconcileNode(ctx, state); err != nil {
		logger.ErrorContext(ctx, "node not reconciled", slog.String("error", err.Error()))
		return
	}
	logger.InfoContext(ctx, "node reconciled")
}
