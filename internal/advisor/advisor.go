// Package advisor turns a lost BGP session into a written proposal: one model drafts a
// mitigation, a second model reviews it, and the result is saved to a file.
//
// It proposes and never applies: no code here writes to a router. What a model returns is
// advice for a person or a rule to act on.
package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/ai"
	"github.com/Rodrick01/01-nre-orchestrator/internal/sensor"
)

// mitigationTimeout bounds the two model calls made for one event.
const mitigationTimeout = 2 * time.Minute

// The prompt is written in Spanish on purpose: it is the language the lab is used in.
const eventPrompt = `ALERTA DE RED CRÍTICA.
Se ha recibido el siguiente evento desde la telemetría del router:
%s

Acción requerida: Analiza la anomalía y genera una configuración de mitigación en formato YANG (JSON) nativo para Nokia SR Linux (ej. aplicar Blackhole, Traffic Engineering o FlowSpec).`

// Advisor asks two models for a reviewed mitigation and saves it.
type Advisor struct {
	logger    *slog.Logger
	consensus *ai.ConsensusEngine
	thinker   string
	auditor   string
	store     *Store
	now       func() time.Time
}

// New returns an advisor that drafts with thinker, reviews with auditor and saves the
// proposals in store.
func New(logger *slog.Logger, thinker, auditor ai.LLMProvider, store *Store) *Advisor {
	return &Advisor{
		logger:    logger,
		consensus: ai.NewConsensusEngine(logger, thinker, auditor),
		thinker:   thinker.Name(),
		auditor:   auditor.Name(),
		store:     store,
		now:       time.Now,
	}
}

// Propose asks the models for a mitigation of event and saves it. It returns the path of
// the file. A failure of either model saves nothing.
func (a *Advisor) Propose(ctx context.Context, event sensor.Event) (string, error) {
	eventJSON, err := json.MarshalIndent(event, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encoding the event: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, mitigationTimeout)
	defer cancel()

	mitigation, err := a.consensus.ProposeMitigation(ctx, fmt.Sprintf(eventPrompt, eventJSON))
	if err != nil {
		return "", err
	}

	path, err := a.store.Save(Proposal{
		Created:    a.now().UTC(),
		Event:      event,
		DraftedBy:  a.thinker,
		ReviewedBy: a.auditor,
		Mitigation: mitigation,
	})
	if err != nil {
		return "", err
	}

	a.logger.InfoContext(ctx, "proposal written, not applied",
		slog.String("file", path),
		slog.String("target", event.Target),
		slog.String("peer", event.Peer),
	)
	return path, nil
}
