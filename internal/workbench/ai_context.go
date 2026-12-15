package workbench

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/contextsize"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

// aiContextView is the context indicator's state for one paint.
type aiContextView struct {
	tokens    int
	estimated bool
	window    int
	ratio     float64
	parts     contextsize.Parts
}

func (view aiContextView) known() bool { return view.tokens > 0 }

// aiContextPreview estimates the first request of a run before any provider
// usage arrives, so the indicator has a useful value while the model is
// thinking and an estimated value when the provider reports nothing.
func (state *State) aiContextPreview(config agent.Config, history []llm.Message, question string, images []llm.Image, retry bool) {
	messages := append([]llm.Message(nil), history...)
	if !retry {
		messages = append(messages, llm.Message{Role: llm.RoleUser, Text: question, Images: images})
	}
	specs := config.Tools
	if config.Mode == agent.ModeAgent && specs == nil {
		specs = tools.All()
	}
	requestTools := make([]llm.ToolSpec, 0, len(specs)+1)
	if config.Mode != agent.ModeAgent && !config.NoTools {
		escalation := tools.RequestAgentModeSpec()
		requestTools = append(requestTools, llm.ToolSpec{Name: escalation.Name, Description: escalation.Description, Schema: escalation.Schema})
	}
	for _, spec := range specs {
		requestTools = append(requestTools, llm.ToolSpec{Name: spec.Name, Description: spec.Description, Schema: spec.Schema})
	}
	parts := contextsize.Breakdown(llm.Request{System: config.System, Messages: messages, Tools: requestTools})
	state.ai.contextTokens, state.ai.contextEstimated, state.ai.contextParts = parts.Total(), true, parts
}

// aiContextSnapshot reports the most recent prompt size and the window of the
// model that produced it. A model whose window is unknown has ratio 0.
func (state *State) aiContextSnapshot() aiContextView {
	ai := &state.ai
	view := aiContextView{tokens: ai.contextTokens, estimated: ai.contextEstimated, parts: ai.contextParts}
	view.window = state.aiContextWindow()
	if view.window > 0 && view.tokens > 0 {
		view.ratio = min(float64(view.tokens)/float64(view.window), 1)
	}
	return view
}

// aiContextWindow is the context window of the conversation's current model,
// or 0 when it is not reliably known. A window the provider reported for this
// very model wins over the static table, which cannot know what a CLI runs
// behind "default" or a routed model name.
func (state *State) aiContextWindow() int {
	ai := &state.ai
	if ai.modelProvider == "" || ai.modelName == "" {
		return 0
	}
	if ai.contextWindow > 0 && ai.contextWindowModel == ai.modelProvider+"/"+ai.modelName {
		return ai.contextWindow
	}
	kind := ""
	for _, provider := range ai.providers {
		if provider.ID == ai.modelProvider {
			kind = provider.Kind
			break
		}
	}
	return contextsize.Window(kind, ai.modelName)
}

// aiSessionUsage is the token accounting of the conversation while the window
// is open, including a request that is still running or waiting for approval.
func (state *State) aiSessionUsage() llm.Usage {
	ai := &state.ai
	total := ai.totalUsage
	if ai.run != nil {
		total = total.Add(ai.run.stats.usage)
	} else if ai.pendingRun != nil {
		total = total.Add(ai.pendingRun.stats.usage)
	}
	return total
}

// aiContextRequests is every completed request of the conversation, including
// the turns a running request has already finished.
func (state *State) aiContextRequests() []agent.RequestUsage {
	ai := &state.ai
	if ai.run == nil || len(ai.run.stats.requests) == 0 {
		return ai.contextRequests
	}
	list := make([]agent.RequestUsage, 0, len(ai.contextRequests)+len(ai.run.stats.requests))
	list = append(list, ai.contextRequests...)
	list = append(list, ai.run.stats.requests...)
	return list
}

// aiCacheHitRatio is the share of prompt tokens the provider served from its
// cache. ok is false when the provider reported no cached tokens.
func aiCacheHitRatio(usage llm.Usage) (ratio float64, ok bool) {
	if usage.InputTokens <= 0 || usage.CacheReadTokens <= 0 {
		return 0, false
	}
	return min(float64(usage.CacheReadTokens)/float64(usage.InputTokens), 1), true
}

// aiPercentText writes a context ratio for the indicator: a whole percentage,
// with a less-than sign instead of rounding a small non-zero share to zero.
func aiPercentText(ratio float64) string {
	switch {
	case ratio <= 0:
		return "0%"
	case ratio < 0.01:
		return "<1%"
	default:
		return fmt.Sprintf("%d%%", int(math.Round(ratio*100)))
	}
}

// aiFormatTokens writes a token count compactly: 万 and 亿 in Chinese, K, M and
// B elsewhere. Counts below the first unit keep their digits.
func (state *State) aiFormatTokens(n int) string {
	if n <= 0 {
		return "0"
	}
	if state.language == i18n.Chinese || state.language == i18n.TraditionalChinese {
		hundredMillion, tenThousand := "亿", "万"
		if state.language == i18n.TraditionalChinese {
			hundredMillion, tenThousand = "億", "萬"
		}
		switch {
		case n >= 100_000_000:
			return compactCount(n, 100_000_000, hundredMillion)
		case n >= 10_000:
			return compactCount(n, 10_000, tenThousand)
		}
		return strconv.Itoa(n)
	}
	switch {
	case n >= 1_000_000_000:
		return compactCount(n, 1_000_000_000, "B")
	case n >= 1_000_000:
		return compactCount(n, 1_000_000, "M")
	case n >= 1_000:
		return compactCount(n, 1_000, "K")
	}
	return strconv.Itoa(n)
}

func compactCount(n, unit int, suffix string) string {
	value := float64(n) / float64(unit)
	text := fmt.Sprintf("%.1f", value)
	text = strings.TrimSuffix(text, ".0")
	return text + suffix
}

// aiContextColor moves from green through amber to red as the context fills.
func (state *State) aiContextColor(ratio float64) gfx.Color {
	pal := state.pal
	switch {
	case ratio <= 0.5:
		return pal.success
	case ratio <= 0.75:
		return aiMixColor(pal.success, pal.warning, (ratio-0.5)/0.25)
	case ratio < 1:
		return aiMixColor(pal.warning, pal.danger, (ratio-0.75)/0.25)
	default:
		return pal.danger
	}
}

func aiMixColor(from, to gfx.Color, t float64) gfx.Color {
	t = min(max(t, 0), 1)
	mix := func(a, b float32) float32 { return a + (b-a)*float32(t) }
	return gfx.Color{Red: mix(from.Red, to.Red), Green: mix(from.Green, to.Green), Blue: mix(from.Blue, to.Blue), Alpha: mix(from.Alpha, to.Alpha)}
}
