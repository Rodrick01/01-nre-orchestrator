// Command aico is an experiment: for every network event it asks one LLM to draft a
// mitigation and a second LLM to review it.
//
// The sensors are simulated and the result is never applied to a router. See the README
// for what is real and what is not.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"datacenter-reconciler/internal/ai"
	"datacenter-reconciler/internal/fabric"
	"datacenter-reconciler/internal/sensor"
)

const (
	// targetRouter is the router the mitigation would be applied to.
	targetRouter = "srl-edge-01.mgmt.local"

	// mitigationTimeout bounds the two model calls made for one event.
	mitigationTimeout = 2 * time.Minute
)

// The prompt is written in Spanish on purpose: it is the language the lab is used in.
const eventPrompt = `ALERTA DE RED CRÍTICA.
Se ha recibido el siguiente evento desde la telemetría del router:
%s

Acción requerida: Analiza la anomalía y genera una configuración de mitigación en formato YANG (JSON) nativo para Nokia SR Linux (ej. aplicar Blackhole, Traffic Engineering o FlowSpec).`

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if os.Getenv("GEMINI_API_KEY") == "" {
		logger.Warn("GEMINI_API_KEY is not set: the review step will fail")
	}

	consensus := ai.NewConsensusEngine(logger,
		ai.NewClaudeProvider(os.Getenv("ANTHROPIC_MODEL")),
		ai.NewGeminiProvider(os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_MODEL")),
	)
	controller := fabric.NewGNMIController(logger, targetRouter)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	events := make(chan sensor.NetworkEvent, 100)
	sensors := []sensor.Sensor{
		sensor.NewEBPFSensor(logger),
		sensor.NewGNMIStreamSensor(logger),
	}

	var wg sync.WaitGroup
	for _, s := range sensors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Start(ctx, events); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("sensor failed", slog.String("error", err.Error()))
			}
		}()
	}

	logger.Info("waiting for events")
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			logger.Info("stopped")
			return
		case event := <-events:
			handleEvent(ctx, logger, consensus, controller, event)
		}
	}
}

// handleEvent drafts and reviews a mitigation for event and hands it to the controller.
// A failure is logged and the agent keeps listening.
func handleEvent(ctx context.Context, logger *slog.Logger, consensus *ai.ConsensusEngine, controller *fabric.GNMIController, event sensor.NetworkEvent) {
	logger = logger.With(slog.String("source", event.Source))
	logger.WarnContext(ctx, "event received", slog.String("severity", event.Severity))

	eventJSON, err := json.MarshalIndent(event, "", "  ")
	if err != nil {
		logger.ErrorContext(ctx, "encoding the event failed", slog.String("error", err.Error()))
		return
	}

	mitigationCtx, cancel := context.WithTimeout(ctx, mitigationTimeout)
	defer cancel()

	mitigation, err := consensus.ProposeMitigation(mitigationCtx, fmt.Sprintf(eventPrompt, eventJSON))
	if err != nil {
		logger.ErrorContext(ctx, "no mitigation proposed", slog.String("error", err.Error()))
		return
	}

	if err := controller.ApplyConfig(ctx, []byte(mitigation)); err != nil {
		logger.ErrorContext(ctx, "handing the mitigation to the controller failed", slog.String("error", err.Error()))
	}
}
