package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// The tests in this file run each provider against a local HTTP server. None of them
// reaches a real API.

// capture holds what the fake server received.
type capture struct {
	path   string
	query  string
	header http.Header
	body   map[string]any
}

// fakeAPI starts a server that records the request and answers with status and reply.
func fakeAPI(t *testing.T, status int, reply string) (*httptest.Server, *capture) {
	t.Helper()

	got := &capture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path = r.URL.Path
		got.query = r.URL.RawQuery
		got.header = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got.body)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(server.Close)
	return server, got
}

func wantStatusError(t *testing.T, err error, code int) {
	t.Helper()

	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("got %v, want a *StatusError", err)
	}
	if statusErr.Code != code {
		t.Errorf("got status %d, want %d", statusErr.Code, code)
	}
}

func TestGeminiAsk(t *testing.T) {
	server, got := fakeAPI(t, http.StatusOK,
		`{"candidates":[{"content":{"parts":[{"text":"hello "},{"text":"world"}]},"finishReason":"STOP"}]}`)
	provider := NewGeminiProvider("secret-key", "test-model")
	provider.baseURL = server.URL

	answer, err := provider.Ask(context.Background(), "hi")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer != "hello world" {
		t.Errorf("got %q, want the parts joined", answer)
	}
	if got.path != "/v1beta/models/test-model:generateContent" {
		t.Errorf("got path %q", got.path)
	}
	if got.header.Get("X-Goog-Api-Key") != "secret-key" {
		t.Error("the key should travel in the x-goog-api-key header")
	}
	if strings.Contains(got.query, "secret-key") {
		t.Error("the key should not appear in the URL")
	}
}

func TestGeminiFailures(t *testing.T) {
	tests := []struct {
		name  string
		reply string
		want  string
	}{
		{"blocked prompt", `{"promptFeedback":{"blockReason":"SAFETY"}}`, "blocked the prompt"},
		{"no candidates", `{"candidates":[]}`, "no candidates"},
		{"no text", `{"candidates":[{"content":{"parts":[]},"finishReason":"MAX_TOKENS"}]}`, "MAX_TOKENS"},
		{"not JSON", `<html>`, "decoding the response"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, _ := fakeAPI(t, http.StatusOK, tt.reply)
			provider := NewGeminiProvider("k", "m")
			provider.baseURL = server.URL

			_, err := provider.Ask(context.Background(), "hi")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestGeminiStatusError(t *testing.T) {
	server, _ := fakeAPI(t, http.StatusTooManyRequests, `{"error":{"message":"quota exceeded"}}`)
	provider := NewGeminiProvider("k", "m")
	provider.baseURL = server.URL

	_, err := provider.Ask(context.Background(), "hi")
	wantStatusError(t, err, http.StatusTooManyRequests)
	if !strings.Contains(err.Error(), "quota exceeded") {
		t.Errorf("got %v, want it to carry the response body", err)
	}
}

func TestGeminiWithoutKeyDoesNotCallTheAPI(t *testing.T) {
	server, got := fakeAPI(t, http.StatusOK, `{}`)
	provider := NewGeminiProvider("", "m")
	provider.baseURL = server.URL

	if _, err := provider.Ask(context.Background(), "hi"); err == nil {
		t.Fatal("expected an error without a key")
	}
	if got.path != "" {
		t.Error("no request should be sent without a key")
	}
}

func newTestClaude(serverURL string) *ClaudeProvider {
	return NewClaudeProvider("",
		option.WithBaseURL(serverURL),
		option.WithAPIKey("test-key"),
		option.WithMaxRetries(0),
	)
}

func TestClaudeAsk(t *testing.T) {
	// A thinking block comes first, as it does with adaptive thinking: only the text counts.
	server, got := fakeAPI(t, http.StatusOK, `{
		"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": [
			{"type": "thinking", "thinking": "", "signature": "sig"},
			{"type": "text", "text": "hello "},
			{"type": "text", "text": "world"}
		],
		"stop_reason": "end_turn", "stop_sequence": null,
		"usage": {"input_tokens": 3, "output_tokens": 2}
	}`)

	answer, err := newTestClaude(server.URL).Ask(context.Background(), "hi")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer != "hello world" {
		t.Errorf("got %q, want the text blocks joined", answer)
	}
	if got.path != "/v1/messages" {
		t.Errorf("got path %q", got.path)
	}
	if got.body["model"] != DefaultClaudeModel {
		t.Errorf("got model %v, want %q", got.body["model"], DefaultClaudeModel)
	}
	if got.body["fallbacks"] != "default" {
		t.Errorf("got fallbacks %v, want \"default\"", got.body["fallbacks"])
	}
	if beta := strings.Join(got.header.Values("Anthropic-Beta"), ","); !strings.Contains(beta, "server-side-fallback-2026-07-01") {
		t.Errorf("got anthropic-beta %q, want the server-side fallback beta", beta)
	}
}

func TestClaudeRefusalIsAnError(t *testing.T) {
	server, _ := fakeAPI(t, http.StatusOK, `{
		"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": [],
		"stop_reason": "refusal", "stop_sequence": null,
		"stop_details": {"type": "refusal", "category": "cyber", "explanation": "declined"},
		"usage": {"input_tokens": 3, "output_tokens": 0}
	}`)

	_, err := newTestClaude(server.URL).Ask(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Errorf("got %v, want a refusal error", err)
	}
}

func TestClaudeStatusError(t *testing.T) {
	server, _ := fakeAPI(t, http.StatusUnauthorized,
		`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)

	_, err := newTestClaude(server.URL).Ask(context.Background(), "hi")
	wantStatusError(t, err, http.StatusUnauthorized)
}
