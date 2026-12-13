// Package sensor holds the event sources of the aico agent.
//
// Both sensors are simulated: each one waits a few seconds and emits a single fixed
// event. No eBPF program is loaded and no gNMI subscription is opened.
package sensor

import (
	"context"
	"log/slog"
	"time"
)

// NetworkEvent describes something a sensor noticed in the network.
type NetworkEvent struct {
	Source      string            `json:"source"`
	Severity    string            `json:"severity"`
	Description string            `json:"description"`
	Metrics     map[string]string `json:"metrics"`
}

// Sensor emits events until its context is done.
type Sensor interface {
	Start(ctx context.Context, events chan<- NetworkEvent) error
}

// emitAfter sends event once delay has passed, or returns when ctx is done first.
func emitAfter(ctx context.Context, logger *slog.Logger, delay time.Duration, event NetworkEvent, events chan<- NetworkEvent) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}

	logger.WarnContext(ctx, "simulated event", slog.String("source", event.Source))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case events <- event:
		return nil
	}
}
