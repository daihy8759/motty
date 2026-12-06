// Package contextsize estimates how much of a model's context window a request
// occupies. It is presentation-only: neither the estimate nor the window table
// changes what Motty sends to a provider.
package contextsize

import (
	"strings"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

const (
	// messageOverhead covers role markers and separators the wire format adds.
	messageOverhead = 4
	// toolCallOverhead covers the call id and name around a tool's arguments.
	toolCallOverhead = 4
	// toolSpecOverhead covers the envelope of one declared tool.
	toolSpecOverhead = 8
	// imageTokens is a coarse allowance for one attached picture. Providers
	// bill images by tiles or pixels, which no text estimate can reproduce.
	imageTokens = 1024
)

// Parts is the estimated token size of one request's context, split by what
// it holds. A request's total is Parts.Total.
type Parts struct {
	System   int
	Messages int
	Tools    int
	Images   int
}

// Total is the whole estimated prompt size.
func (p Parts) Total() int {
	return p.System + p.Messages + p.Tools + p.Images
}

// Breakdown returns the approximate prompt size of req, split by the system
// prompt, messages, tool calls and tool declarations. Images are counted apart
// from the message text they came with.
func Breakdown(req llm.Request) Parts {
	parts := Parts{System: EstimateText(req.System)}
	for _, message := range req.Messages {
		parts.Messages += messageOverhead + EstimateText(message.Text)
		for _, call := range message.ToolCalls {
			parts.Messages += toolCallOverhead + EstimateText(call.Name) + EstimateText(call.Arguments)
		}
		parts.Images += len(message.Images) * imageTokens
	}
	for _, tool := range req.Tools {
		parts.Tools += toolSpecOverhead + EstimateText(tool.Name) + EstimateText(tool.Description) + EstimateText(string(tool.Schema))
	}
	return parts
}

// EstimateRequest returns an approximate prompt size for req, including the
// system prompt, messages, tool calls and tool declarations. The estimate is
// used only when a provider reports no input token count.
func EstimateRequest(req llm.Request) int {
	return Breakdown(req).Total()
}

// EstimateText approximates the token count of text: four ASCII characters per
// token and one token per non-ASCII rune, which keeps CJK text from being
// undercounted by a bytes-per-token rule.
func EstimateText(text string) int {
	ascii, wide := 0, 0
	for _, r := range text {
		if r <= 0x7f {
			ascii++
		} else {
			wide++
		}
	}
	return (ascii+3)/4 + wide
}

// Window returns the known context window of model in tokens, or 0 when Motty
// has no reliable value for it. The table is intentionally conservative: an
// unknown model is better shown without a limit than with an invented one.
//
// A provider that reports the window with its usage (Codex's app-server does)
// replaces whatever this table says, so the values here only show until the
// first answer of a conversation.
func Window(kind, model string) int {
	// Codex runs every model it is given through the same cap, whatever its
	// family: 272k tokens for the models it ships with. The model behind
	// "default" is Codex's own choice, so the cap is all that is known here.
	name := strings.ToLower(strings.TrimSpace(model))
	if kind == store.KindCodexCLI && name != "" {
		return 272_000
	}
	if name == "" {
		return 0
	}
	// Some providers qualify a model with a vendor prefix; the family is what
	// determines the window.
	if index := strings.LastIndexByte(name, '/'); index >= 0 && index+1 < len(name) {
		name = name[index+1:]
	}

	switch {
	case strings.Contains(name, "claude"):
		return 200_000
	case strings.Contains(name, "gemini"):
		return 1_048_576
	case strings.Contains(name, "gpt-4.1"):
		return 1_047_576
	case strings.Contains(name, "gpt-5"):
		return 400_000
	case strings.Contains(name, "codex"):
		// codex-mini and the like, which are not part of a GPT family.
		return 200_000
	case strings.Contains(name, "gpt-4o"):
		return 128_000
	case strings.Contains(name, "gpt-4-turbo"):
		return 128_000
	case strings.Contains(name, "gpt-4-32k"):
		return 32_768
	case strings.Contains(name, "gpt-4"):
		return 8_192
	case strings.Contains(name, "gpt-3.5"):
		return 16_385
	case strings.HasPrefix(name, "o1"), strings.HasPrefix(name, "o3"), strings.HasPrefix(name, "o4"):
		return 200_000
	case strings.Contains(name, "deepseek"):
		return 128_000
	case strings.Contains(name, "qwen-max"):
		return 32_768
	case strings.Contains(name, "qwen"):
		return 131_072
	case strings.Contains(name, "glm"):
		return 131_072
	case strings.Contains(name, "kimi"), strings.Contains(name, "moonshot"):
		return 262_144
	case strings.Contains(name, "minimax"):
		return 204_800
	case strings.Contains(name, "grok"):
		return 256_000
	case strings.Contains(name, "llama"), strings.Contains(name, "mistral"):
		return 131_072
	}
	if kind == store.KindClaudeCLI && strings.TrimSpace(model) == "default" {
		return 200_000
	}
	return 0
}
