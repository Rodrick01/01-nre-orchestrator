package ai

import (
	"context"
	"fmt"
	"log/slog"
)

// The prompts are written in Spanish on purpose: it is the language the lab is used in.
const (
	thinkerPrompt = `Eres un Senior Network Architect. Analiza este estado de la red y genera una configuración de mitigación en formato JSON YANG nativo para Nokia SR Linux.
Contexto: %s
Solo devuelve el JSON puro, sin markdown ni explicaciones.`

	auditorPrompt = `Eres un SRE estricto. La siguiente es una propuesta YANG (JSON) para Nokia SR Linux.
Verifica que sea sintácticamente válida, que no destruya el BGP actual y que sea segura de aplicar vía gNMI.
Si encuentras un error, corrígelo. Devuelve ÚNICAMENTE el JSON final válido, nada de texto.

Propuesta Original:
%s`
)

// ConsensusEngine drafts a change with one model and has a second model review it.
type ConsensusEngine struct {
	logger  *slog.Logger
	thinker LLMProvider
	auditor LLMProvider
}

// NewConsensusEngine returns an engine that drafts with thinker and reviews with auditor.
func NewConsensusEngine(logger *slog.Logger, thinker, auditor LLMProvider) *ConsensusEngine {
	return &ConsensusEngine{logger: logger, thinker: thinker, auditor: auditor}
}

// ProposeMitigation asks the thinker for a configuration that answers the event described
// in networkContext, and the auditor to check it and correct it. It returns the auditor's
// version. Nothing here validates the result or sends it to a device.
func (ce *ConsensusEngine) ProposeMitigation(ctx context.Context, networkContext string) (string, error) {
	draft, err := ce.thinker.Ask(ctx, fmt.Sprintf(thinkerPrompt, networkContext))
	if err != nil {
		return "", fmt.Errorf("thinker %s failed: %w", ce.thinker.Name(), err)
	}

	reviewed, err := ce.auditor.Ask(ctx, fmt.Sprintf(auditorPrompt, draft))
	if err != nil {
		return "", fmt.Errorf("auditor %s failed: %w", ce.auditor.Name(), err)
	}

	ce.logger.InfoContext(ctx, "mitigation drafted and reviewed",
		slog.String("thinker", ce.thinker.Name()),
		slog.String("auditor", ce.auditor.Name()),
		slog.Int("bytes", len(reviewed)),
	)
	return reviewed, nil
}
