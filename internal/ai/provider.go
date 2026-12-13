// Package ai holds the LLM providers and the consensus loop that runs on top of them.
package ai

import "context"

// LLMProvider is the only thing the consensus loop knows about a model.
type LLMProvider interface {
	// Ask sends one prompt and returns the text of the answer.
	Ask(ctx context.Context, prompt string) (string, error)

	// Name identifies the provider in logs and error messages.
	Name() string
}
