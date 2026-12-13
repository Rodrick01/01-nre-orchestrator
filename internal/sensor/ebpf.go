package sensor

import (
	"context"
	"log/slog"
	"time"
)

// EBPFSensor stands in for an XDP program that counts packets per interface. It is
// simulated: it reports one volumetric attack five seconds after it starts.
type EBPFSensor struct {
	logger *slog.Logger
}

// NewEBPFSensor returns the simulated sensor.
func NewEBPFSensor(logger *slog.Logger) *EBPFSensor {
	return &EBPFSensor{logger: logger}
}

// Start implements Sensor.
func (s *EBPFSensor) Start(ctx context.Context, events chan<- NetworkEvent) error {
	return emitAfter(ctx, s.logger, 5*time.Second, NetworkEvent{
		Source:      "eBPF_XDP_Sensor",
		Severity:    "CRITICAL",
		Description: "Ataque DDoS Volumétrico detectado en la interface ethernet-1/1 (TCP SYN Flood)",
		Metrics: map[string]string{
			"pps_current": "15000000",
			"pps_normal":  "120000",
			"target_ip":   "10.0.0.50",
		},
	}, events)
}
