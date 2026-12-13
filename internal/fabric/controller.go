// Package fabric is the layer that will talk gNMI to the routers.
//
// Nothing in it reaches a device yet: reading the state and applying a change are both
// stubs. The logic around them is real, so the stubs are the only part to replace.
package fabric

import (
	"context"
	"fmt"
	"log/slog"

	"datacenter-reconciler/internal/netbox"
)

// GNMIController reconciles one router.
type GNMIController struct {
	logger *slog.Logger
	target string
}

// NewGNMIController returns a controller for the router named target.
func NewGNMIController(logger *slog.Logger, target string) *GNMIController {
	return &GNMIController{logger: logger, target: target}
}

// ReconcileNode applies the BGP configuration of state when the router does not have it.
func (c *GNMIController) ReconcileNode(ctx context.Context, state *netbox.DeviceState) error {
	logger := c.logger.With(slog.String("hostname", state.Hostname), slog.String("role", state.Role))

	current, err := c.currentASN(ctx)
	if err != nil {
		return fmt.Errorf("reading the ASN of %s: %w", c.target, err)
	}
	if current == state.ASN {
		logger.InfoContext(ctx, "already configured")
		return nil
	}

	logger.InfoContext(ctx, "applying BGP", slog.Uint64("asn", uint64(state.ASN)))
	if err := c.applyBGP(ctx, state.ASN, state.Loopback); err != nil {
		return fmt.Errorf("applying BGP to %s: %w", c.target, err)
	}
	return nil
}

// ApplyConfig is a stub: it logs the size of payload and returns. A real version would
// send it in a gNMI Set, after validating it.
func (c *GNMIController) ApplyConfig(ctx context.Context, payload []byte) error {
	c.logger.InfoContext(ctx, "configuration not applied: gNMI is not implemented",
		slog.String("target", c.target),
		slog.Int("bytes", len(payload)),
	)
	return nil
}

// currentASN is a stub: it reports that the router has no ASN. A real version would read
// it with a gNMI Get.
func (c *GNMIController) currentASN(_ context.Context) (uint32, error) {
	return 0, nil
}

// applyBGP is a stub: it does nothing. A real version would send the ASN and the router
// ID in a gNMI Set.
func (c *GNMIController) applyBGP(_ context.Context, _ uint32, _ string) error {
	return nil
}
