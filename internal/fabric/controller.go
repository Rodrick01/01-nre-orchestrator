// Package fabric configures the routers over gNMI.
//
// For each node it keeps two things in place on SR Linux: the system0 loopback with the
// /32 of the node, attached to the default network instance, and BGP with the autonomous
// system and the router ID of the node. It reads the configuration first and writes only
// what differs, so a router that is already as wanted gets no write at all.
package fabric

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/netbox"
)

// Controller reconciles routers. It opens one gNMI connection per call.
type Controller struct {
	logger *slog.Logger
	gnmi   gnmiclient.Config
}

// NewController returns a controller that reaches the routers with cfg.
func NewController(logger *slog.Logger, cfg gnmiclient.Config) *Controller {
	return &Controller{logger: logger, gnmi: cfg}
}

// ReconcileNode makes the router of state match it. It reports whether it wrote to the
// router: false means the router was already as wanted and no Set was sent.
func (c *Controller) ReconcileNode(ctx context.Context, state *netbox.DeviceState) (changed bool, err error) {
	want, err := desiredFor(state)
	if err != nil {
		return false, err
	}

	client, err := gnmiclient.DialWriter(c.gnmi, state.Hostname)
	if err != nil {
		return false, err
	}
	defer client.Close()

	logger := c.logger.With(slog.String("hostname", state.Hostname), slog.String("address", client.Address()))

	current, err := client.GetConfig(ctx, readPaths...)
	if err != nil {
		return false, fmt.Errorf("reading the configuration: %w", err)
	}

	deletes, updates, err := plan(want, current)
	if err != nil {
		return false, fmt.Errorf("comparing the configuration: %w", err)
	}
	if len(deletes) == 0 && len(updates) == 0 {
		logger.InfoContext(ctx, "already configured")
		return false, nil
	}

	written := make([]string, 0, len(updates))
	for _, update := range updates {
		written = append(written, update.Path)
	}
	logger.InfoContext(ctx, "writing the configuration",
		slog.Uint64("asn", uint64(want.asn)),
		slog.String("loopback", want.loopback.String()),
		slog.String("updates", strings.Join(written, " ")),
		slog.String("deletes", strings.Join(deletes, " ")),
	)

	if err := client.Set(ctx, deletes, updates); err != nil {
		return false, fmt.Errorf("writing the configuration: %w", err)
	}
	return true, nil
}
