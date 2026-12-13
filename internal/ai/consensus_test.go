package ai

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// scriptedProvider answers with a fixed reply and records the prompts it gets.
type scriptedProvider struct {
	name    string
	reply   string
	err     error
	prompts []string
}

func (p *scriptedProvider) Ask(_ context.Context, prompt string) (string, error) {
	p.prompts = append(p.prompts, prompt)
	return p.reply, p.err
}

func (p *scriptedProvider) Name() string { return p.name }

func newTestEngine(thinker, auditor LLMProvider) *ConsensusEngine {
	return NewConsensusEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), thinker, auditor)
}

func TestProposeMitigationReturnsTheReviewedVersion(t *testing.T) {
	thinker := &scriptedProvider{name: "thinker", reply: `{"draft": true}`}
	auditor := &scriptedProvider{name: "auditor", reply: `{"reviewed": true}`}

	got, err := newTestEngine(thinker, auditor).ProposeMitigation(context.Background(), "BGP session down")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != `{"reviewed": true}` {
		t.Errorf("got %q, want the auditor's version", got)
	}
	if len(thinker.prompts) != 1 || !strings.Contains(thinker.prompts[0], "BGP session down") {
		t.Error("the thinker should get the network context")
	}
	if len(auditor.prompts) != 1 || !strings.Contains(auditor.prompts[0], `{"draft": true}`) {
		t.Error("the auditor should get the thinker's draft")
	}
}

func TestProposeMitigationStopsWhenTheThinkerFails(t *testing.T) {
	boom := errors.New("provider down")
	thinker := &scriptedProvider{name: "thinker", err: boom}
	auditor := &scriptedProvider{name: "auditor", reply: "{}"}

	_, err := newTestEngine(thinker, auditor).ProposeMitigation(context.Background(), "event")
	if !errors.Is(err, boom) {
		t.Errorf("got %v, want it to wrap %v", err, boom)
	}
	if len(auditor.prompts) != 0 {
		t.Error("the auditor should not be called when the thinker fails")
	}
}

func TestProposeMitigationReturnsTheAuditorError(t *testing.T) {
	boom := errors.New("provider down")
	thinker := &scriptedProvider{name: "thinker", reply: "{}"}
	auditor := &scriptedProvider{name: "auditor", err: boom}

	_, err := newTestEngine(thinker, auditor).ProposeMitigation(context.Background(), "event")
	if !errors.Is(err, boom) {
		t.Errorf("got %v, want it to wrap %v", err, boom)
	}
}
