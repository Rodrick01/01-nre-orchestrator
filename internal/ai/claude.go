package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const (
	// DefaultClaudeModel is used when no model is configured.
	DefaultClaudeModel = "claude-opus-5-5"

	// claudeMaxTokens leaves room for the answer without reaching the timeouts of a
	// request that is not streamed.
	claudeMaxTokens = 16000
)

// ClaudeProvider calls the Claude API through the official Go SDK.
type ClaudeProvider struct {
	client anthropic.Client
	model  string
}

// NewClaudeProvider returns a provider that uses the SDK's own credential lookup
// (ANTHROPIC_API_KEY, among others). An empty model means DefaultClaudeModel. Extra
// options go to the SDK client.
func NewClaudeProvider(model string, opts ...option.RequestOption) *ClaudeProvider {
	if model == "" {
		model = DefaultClaudeModel
	}
	return &ClaudeProvider{
		client: anthropic.NewClient(opts...),
		model:  model,
	}
}

// Name implements LLMProvider.
func (p *ClaudeProvider) Name() string { return "claude" }

// Ask implements LLMProvider.
//
// The request opts into server-side fallbacks: when the model declines a request for
// policy reasons, the API may serve it with another model inside the same call. A
// refusal that still comes back is returned as an error.
func (p *ClaudeProvider) Ask(ctx context.Context, prompt string) (string, error) {
	message, err := p.client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     p.model,
		MaxTokens: claudeMaxTokens,
		Messages: []anthropic.BetaMessageParam{
			anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(prompt)),
		},
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
	})
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			return "", &StatusError{Provider: p.Name(), Code: apiErr.StatusCode, Body: apiErr.Error()}
		}
		return "", fmt.Errorf("claude: sending the request: %w", err)
	}

	if message.StopReason == anthropic.BetaStopReasonRefusal {
		return "", fmt.Errorf("claude declined the request (category %q)", message.StopDetails.Category)
	}

	// Thinking blocks come before the text and carry no answer: keep the text only.
	var text strings.Builder
	for _, block := range message.Content {
		if textBlock, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(textBlock.Text)
		}
	}
	if text.Len() == 0 {
		return "", fmt.Errorf("claude returned no text (stop reason %q)", message.StopReason)
	}
	return text.String(), nil
}
