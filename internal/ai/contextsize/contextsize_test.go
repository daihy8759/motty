package contextsize

import (
	"encoding/json"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func TestEstimateTextCountsASCIIAndWideRunesDifferently(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"", 0},
		{"abcd", 1},
		{"abcde", 2},
		{"你好", 2},
		{"a你", 2},
	}
	for _, c := range cases {
		if got := EstimateText(c.text); got != c.want {
			t.Errorf("EstimateText(%q) = %d, want %d", c.text, got, c.want)
		}
	}
}

func TestBreakdownSeparatesWhatTheRequestHolds(t *testing.T) {
	req := llm.Request{
		System: "system",
		Messages: []llm.Message{
			{Role: llm.RoleUser, Text: "hello"},
			{Role: llm.RoleAssistant, Text: "ok", ToolCalls: []llm.ToolCall{{Name: "run", Arguments: "{}"}}},
			{Role: llm.RoleUser, Images: []llm.Image{{MediaType: llm.ImagePNG}}},
		},
		Tools: []llm.ToolSpec{{Name: "run", Description: "run", Schema: json.RawMessage(`{}`)}},
	}
	parts := Breakdown(req)
	if parts.System == 0 || parts.Messages == 0 || parts.Tools == 0 || parts.Images != imageTokens {
		t.Fatalf("breakdown = %+v", parts)
	}
	if parts.Total() != parts.System+parts.Messages+parts.Tools+parts.Images {
		t.Fatalf("total does not add up: %+v", parts)
	}
	if parts.Total() != EstimateRequest(req) {
		t.Fatalf("EstimateRequest = %d, breakdown total = %d", EstimateRequest(req), parts.Total())
	}
}

func TestWindowRecognizesFamiliesAndVendorPrefixes(t *testing.T) {
	cases := []struct {
		kind, model string
		want        int
	}{
		{"", "openai/gpt-4o-mini", 128_000},
		{"", "claude-sonnet-4", 200_000},
		{"", "gemini-2.5-pro", 1_048_576},
		{"", "gpt-5.2-codex", 400_000},
		{"", "codex-mini-latest", 200_000},
		{"", "deepseek-chat", 128_000},
		{"", "minimax-M2", 204_800},
		{"", "", 0},
		{"", "some-unlisted-model", 0},
		{store.KindClaudeCLI, "default", 200_000},
		// Codex caps whatever it runs at 272k, "default" included.
		{store.KindCodexCLI, "default", 272_000},
		{store.KindCodexCLI, "gpt-5.2-codex", 272_000},
		{store.KindCodexCLI, "", 0},
	}
	for _, c := range cases {
		if got := Window(c.kind, c.model); got != c.want {
			t.Errorf("Window(%q, %q) = %d, want %d", c.kind, c.model, got, c.want)
		}
	}
}
