package advisor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rodrick01/01-nre-orchestrator/internal/sensor"
)

// Proposal is what the advisor writes for one lost session. It is a record for a person
// or a rule to read: nothing in this repository applies it.
type Proposal struct {
	Created time.Time    `json:"created"`
	Event   sensor.Event `json:"event"`

	// DraftedBy and ReviewedBy name the providers of the two models.
	DraftedBy  string `json:"drafted_by"`
	ReviewedBy string `json:"reviewed_by"`

	// Mitigation is the text the reviewing model returned, as it came. It was not
	// validated against the data model of the router.
	Mitigation string `json:"mitigation"`
}

// Store keeps proposals as JSON files in one directory.
type Store struct {
	dir string
}

// NewStore returns a store that writes to dir. The directory is created on the first
// proposal.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// Save writes the proposal to a new file and returns its path. The name starts with the
// time of the proposal, so the files sort in the order they were written.
func (s *Store) Save(proposal Proposal) (string, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", fmt.Errorf("creating the proposals directory: %w", err)
	}

	encoded, err := json.MarshalIndent(proposal, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encoding the proposal: %w", err)
	}
	encoded = append(encoded, '\n')

	name := fmt.Sprintf("%s-%s-%s.json",
		proposal.Created.UTC().Format("20060102T150405.000000000Z"),
		fileSafe(proposal.Event.Target),
		fileSafe(proposal.Event.Peer),
	)
	path := filepath.Join(s.dir, name)

	// The file is written under another name and renamed, so a reader never finds half a
	// proposal.
	temp, err := os.CreateTemp(s.dir, ".proposal-*")
	if err != nil {
		return "", fmt.Errorf("creating the proposal file: %w", err)
	}
	defer os.Remove(temp.Name())

	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		return "", fmt.Errorf("writing the proposal: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("writing the proposal: %w", err)
	}
	if err := os.Chmod(temp.Name(), 0o644); err != nil {
		return "", fmt.Errorf("writing the proposal: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return "", fmt.Errorf("writing the proposal: %w", err)
	}
	return path, nil
}

// fileSafe keeps letters, digits, dots and hyphens and replaces everything else, such as
// the colons of an IPv6 address, with an underscore.
func fileSafe(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		default:
			return '_'
		}
	}, name)
}
