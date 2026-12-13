package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/sensor"
)

// scriptedProvider stands in for a model: it answers with a fixed reply and records the
// prompts it gets. No test in this package calls a real API.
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

var lostSession = sensor.Event{
	Target:   "spine1",
	Peer:     "192.168.11.1",
	Previous: "established",
	State:    "idle",
	Time:     time.Date(2026, 12, 13, 18, 55, 9, 0, time.UTC),
}

func newTestAdvisor(thinker, auditor *scriptedProvider, dir string) *Advisor {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	advisor := New(logger, thinker, auditor, NewStore(dir))
	advisor.now = func() time.Time { return time.Date(2026, 12, 13, 18, 55, 30, 0, time.UTC) }
	return advisor
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestProposeWritesTheReviewedMitigation(t *testing.T) {
	thinker := &scriptedProvider{name: "thinker", reply: `{"draft": true}`}
	auditor := &scriptedProvider{name: "auditor", reply: `{"reviewed": true}`}
	dir := filepath.Join(t.TempDir(), "proposals")

	path, err := newTestAdvisor(thinker, auditor, dir).Propose(context.Background(), lostSession)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want := filepath.Join(dir, "20261213T185530.000000000Z-spine1-192.168.11.1.json"); path != want {
		t.Errorf("got path %q, want %q", path, want)
	}
	if files := filesIn(t, dir); len(files) != 1 {
		t.Errorf("got files %v, want the proposal alone", files)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the proposal: %v", err)
	}
	var proposal Proposal
	if err := json.Unmarshal(raw, &proposal); err != nil {
		t.Fatalf("the proposal is not JSON: %v", err)
	}
	if proposal.Mitigation != `{"reviewed": true}` {
		t.Errorf("got mitigation %q, want the version of the auditor", proposal.Mitigation)
	}
	if proposal.DraftedBy != "thinker" || proposal.ReviewedBy != "auditor" {
		t.Errorf("got drafted by %q and reviewed by %q", proposal.DraftedBy, proposal.ReviewedBy)
	}
	if proposal.Event != lostSession {
		t.Errorf("got event %+v, want %+v", proposal.Event, lostSession)
	}

	if len(thinker.prompts) != 1 || !strings.Contains(thinker.prompts[0], `"peer": "192.168.11.1"`) || !strings.Contains(thinker.prompts[0], `"previous_state": "established"`) {
		t.Errorf("the thinker should get the event, got %q", thinker.prompts)
	}
	if len(auditor.prompts) != 1 || !strings.Contains(auditor.prompts[0], `{"draft": true}`) {
		t.Errorf("the auditor should get the draft, got %q", auditor.prompts)
	}
}

func TestProposeWritesNothingWhenAModelFails(t *testing.T) {
	boom := errors.New("provider down")

	tests := []struct {
		name    string
		thinker *scriptedProvider
		auditor *scriptedProvider
	}{
		{"the thinker fails", &scriptedProvider{name: "thinker", err: boom}, &scriptedProvider{name: "auditor", reply: "{}"}},
		{"the auditor fails", &scriptedProvider{name: "thinker", reply: "{}"}, &scriptedProvider{name: "auditor", err: boom}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "proposals")

			path, err := newTestAdvisor(tt.thinker, tt.auditor, dir).Propose(context.Background(), lostSession)
			if !errors.Is(err, boom) {
				t.Errorf("got %v, want it to wrap %v", err, boom)
			}
			if path != "" {
				t.Errorf("got path %q, want none", path)
			}
			if files := filesIn(t, dir); len(files) != 0 {
				t.Errorf("got files %v, want none", files)
			}
		})
	}
}

func TestProposeReportsADirectoryItCannotUse(t *testing.T) {
	// A file where the directory should be.
	blocker := filepath.Join(t.TempDir(), "proposals")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	thinker := &scriptedProvider{name: "thinker", reply: "{}"}
	auditor := &scriptedProvider{name: "auditor", reply: "{}"}

	if _, err := newTestAdvisor(thinker, auditor, blocker).Propose(context.Background(), lostSession); err == nil {
		t.Error("expected an error")
	}
}

func TestSaveGivesEveryProposalItsOwnFile(t *testing.T) {
	store := NewStore(t.TempDir())
	created := time.Date(2026, 12, 13, 18, 55, 30, 0, time.UTC)

	// An IPv6 peer with a zone has characters that do not belong in a file name.
	ipv6 := sensor.Event{Target: "leaf1", Peer: "fe80::1%ethernet-1/1.0"}

	first, err := store.Save(Proposal{Created: created, Event: lostSession})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	second, err := store.Save(Proposal{Created: created.Add(time.Nanosecond), Event: lostSession})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	third, err := store.Save(Proposal{Created: created, Event: ipv6})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if first == second {
		t.Errorf("two proposals got the same file %q", first)
	}
	if got, want := filepath.Base(third), "20261213T185530.000000000Z-leaf1-fe80__1_ethernet-1_1.0.json"; got != want {
		t.Errorf("got file name %q, want %q", got, want)
	}
}
