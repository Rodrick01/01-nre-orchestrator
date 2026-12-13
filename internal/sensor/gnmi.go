package sensor

import (
	"context"
	"log/slog"
	"time"
)

// GNMIStreamSensor stands in for a gNMI subscription to the control plane of a router. It
// is simulated: it reports one lost BGP session eight seconds after it starts.
type GNMIStreamSensor struct {
	logger *slog.Logger
}

// NewGNMIStreamSensor returns the simulated sensor.
func NewGNMIStreamSensor(logger *slog.Logger) *GNMIStreamSensor {
	return &GNMIStreamSensor{logger: logger}
}

// Start implements Sensor.
func (s *GNMIStreamSensor) Start(ctx context.Context, events chan<- NetworkEvent) error {
	return emitAfter(ctx, s.logger, 8*time.Second, NetworkEvent{
		Source:      "gNMI_ControlPlane_Sensor",
		Severity:    "HIGH",
		Description: "Sesión BGP con AS 65002 perdida (Hold Timer Expired)",
		Metrics: map[string]string{
			"peer":   "10.0.0.12",
			"status": "IDLE",
		},
	}, events)
}
