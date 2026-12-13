// Command aico is an experiment: it watches the BGP sessions of the routers over gNMI
// and, when a session goes down, asks one LLM to draft a mitigation and a second LLM to
// review it.
//
// It proposes and never applies. The reviewed text is written to a file for a person or
// a rule to act on, and nothing in this command writes to a router.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/Rodrick01/01-nre-orchestrator/internal/advisor"
	"github.com/Rodrick01/01-nre-orchestrator/internal/ai"
	"github.com/Rodrick01/01-nre-orchestrator/internal/gnmiclient"
	"github.com/Rodrick01/01-nre-orchestrator/internal/sensor"
)

// defaultProposalsDir is where the proposals go when AICO_PROPOSALS_DIR is not set. It is
// relative to the working directory.
const defaultProposalsDir = "proposals"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	gnmiCfg, err := gnmiclient.ConfigFromEnv()
	if err != nil {
		logger.Error("invalid configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if gnmiCfg.SkipVerify {
		logger.Warn("GNMI_TLS_SKIP_VERIFY is set: the certificates of the routers are not verified")
	}
	targets := splitTargets(os.Getenv("AICO_TARGETS"))
	if len(targets) == 0 {
		logger.Error("invalid configuration", slog.String("error", "AICO_TARGETS is not set: it lists the routers to watch, separated by commas"))
		os.Exit(1)
	}
	proposalsDir := os.Getenv("AICO_PROPOSALS_DIR")
	if proposalsDir == "" {
		proposalsDir = defaultProposalsDir
	}

	// Without the key of the reviewer no proposal can be finished, so none is started:
	// the draft would be paid for and thrown away.
	var proposer *advisor.Advisor
	if os.Getenv("GEMINI_API_KEY") == "" {
		logger.Warn("GEMINI_API_KEY is not set: session changes are logged and no proposal is requested")
	} else {
		proposer = advisor.New(logger,
			ai.NewClaudeProvider(os.Getenv("ANTHROPIC_MODEL")),
			ai.NewGeminiProvider(os.Getenv("GEMINI_API_KEY"), os.Getenv("GEMINI_MODEL")),
			advisor.NewStore(proposalsDir),
		)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	events := make(chan sensor.Event, 100)

	var wg sync.WaitGroup
	for _, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := sensor.NewBGPSessionSensor(logger, gnmiCfg, target).Start(ctx, events)
			if err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("sensor failed", slog.String("target", target), slog.String("error", err.Error()))
			}
		}()
	}

	logger.Info("waiting for events", slog.Any("targets", targets), slog.String("proposals_dir", proposalsDir))
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			logger.Info("stopped")
			return
		case event := <-events:
			handleEvent(ctx, logger, proposer, event)
		}
	}
}

// handleEvent logs a change of state and, when a session was lost, asks for a proposal.
// A failure is logged and the agent keeps listening. A nil proposer means that proposals
// are off.
func handleEvent(ctx context.Context, logger *slog.Logger, proposer *advisor.Advisor, event sensor.Event) {
	logger = logger.With(
		slog.String("target", event.Target),
		slog.String("peer", event.Peer),
		slog.String("previous_state", event.Previous),
		slog.String("state", event.State),
	)

	if !event.SessionLost() {
		logger.InfoContext(ctx, "BGP session changed state")
		return
	}
	logger.WarnContext(ctx, "BGP session lost")

	if proposer == nil {
		return
	}
	if _, err := proposer.Propose(ctx, event); err != nil {
		logger.ErrorContext(ctx, "no mitigation proposed", slog.String("error", err.Error()))
	}
}

// splitTargets reads a list of names separated by commas and drops the empty ones.
func splitTargets(list string) []string {
	var targets []string
	for _, target := range strings.Split(list, ",") {
		if target = strings.TrimSpace(target); target != "" {
			targets = append(targets, target)
		}
	}
	return targets
}
