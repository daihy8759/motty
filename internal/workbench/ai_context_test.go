package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/contextsize"
	"motty/internal/ai/llm"
	"motty/internal/i18n"
)

func TestAIContextFormatsTokensForEachLanguage(t *testing.T) {
	state, _ := panelState(t, nil)
	cases := []struct {
		language i18n.Language
		tokens   int
		want     string
	}{
		{i18n.Chinese, 1021, "1021"},
		{i18n.Chinese, 30_000, "3万"},
		{i18n.Chinese, 475_000, "47.5万"},
		{i18n.TraditionalChinese, 305_000, "30.5萬"},
		{i18n.English, 30_000, "30K"},
		{i18n.English, 1_250_000, "1.2M"},
	}
	for _, c := range cases {
		state.setLanguage(c.language)
		if got := state.aiFormatTokens(c.tokens); got != c.want {
			t.Errorf("%s %d = %q, want %q", c.language, c.tokens, got, c.want)
		}
	}
}

func TestAIContextTracksRequestsAndSessionUsage(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	run := &aiRun{cancel: func() {}, open: -1, stats: aiRunStats{startedAt: 1 * time.Second}}
	state.ai.run = run
	state.ai.totalUsage = llm.Usage{InputTokens: 100, OutputTokens: 20}
	state.aiEvent(run, agent.Event{
		Kind: agent.EventToolStart, Step: 1, Usage: llm.Usage{InputTokens: 300, OutputTokens: 10},
		ContextTokens: 300, ContextParts: contextsize.Parts{System: 100, Messages: 200},
		Requests: []agent.RequestUsage{{Step: 1, Usage: llm.Usage{InputTokens: 300, OutputTokens: 10}, ContextTokens: 300}},
	})
	if state.ai.contextTokens != 300 || state.ai.contextParts.Total() != 300 {
		t.Fatalf("context = %d %+v", state.ai.contextTokens, state.ai.contextParts)
	}
	if usage := state.aiSessionUsage(); usage.InputTokens != 400 || usage.OutputTokens != 30 {
		t.Fatalf("session usage = %+v", usage)
	}
	if got := state.aiContextRequests(); len(got) != 1 || got[0].Step != 1 {
		t.Fatalf("active requests = %+v", got)
	}
	state.aiEvent(run, agent.Event{
		Kind: agent.EventDone, Step: 1, Usage: llm.Usage{InputTokens: 300, OutputTokens: 10},
		ContextTokens: 300, Requests: []agent.RequestUsage{{Step: 1, Usage: llm.Usage{InputTokens: 300, OutputTokens: 10}, ContextTokens: 300}},
	})
	state.aiFinished(run, nil, nil)
	if state.ai.totalUsage.InputTokens != 400 || len(state.ai.contextRequests) != 1 {
		t.Fatalf("finished state: total=%+v requests=%+v", state.ai.totalUsage, state.ai.contextRequests)
	}
	state.aiNewConversation()
	if state.ai.contextTokens != 0 || state.ai.contextRequests != nil {
		t.Fatalf("new conversation kept context: %d %+v", state.ai.contextTokens, state.ai.contextRequests)
	}
}

func TestAIContextPillOpensTheCardWithoutPackageLimits(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setLanguage(i18n.English)
	state.ai.modelName = "gpt-4o"
	state.setAIPanelOpen(true)
	state.ai.contextTokens = 30_000
	state.ai.contextParts = contextsize.Parts{System: 10_000, Messages: 18_000, Tools: 2_000}
	state.ai.totalUsage = llm.Usage{InputTokens: 304_000, OutputTokens: 1_021, CacheReadTokens: 252_000}
	state.ai.contextRequests = []agent.RequestUsage{{
		Step: 1, Usage: llm.Usage{InputTokens: 30_000, OutputTokens: 800, CacheReadTokens: 25_000},
		ContextTokens: 30_000, Duration: 4 * time.Second,
	}}
	canvas, texts := paintAt(state, panelWide)
	if !hasText(texts, "30K / 128K") {
		t.Fatalf("context chip missing the used / maximum counts: %q", texts)
	}
	if chip := panelHit(t, canvas, hitAIContext); chip.Label != "Context 30K / 128K" {
		t.Fatalf("context chip label = %q", chip.Label)
	}
	state.Click(hitAIContext)
	_, texts = paintAt(state, panelWide)
	for _, want := range []string{"Context", "gpt-4o", "23%", "This session", "305K tokens", "Cache hit 83%", "Each request", "Details"} {
		if !hasText(texts, want) {
			t.Errorf("context card missing %q: %q", want, texts)
		}
	}
	if hasText(texts, "ChatGPT Plus") || hasText(texts, "weekly") || hasText(texts, "5 hours") {
		t.Fatalf("package limit content was painted: %q", texts)
	}
	state.Click(hitAIContextDetails)
	state.Click(hitAIContextRequests)
	_, texts = paintAt(state, panelWide)
	for _, want := range []string{"System prompt", "Messages", "Tools", "#1", "cache 83%"} {
		if !hasText(texts, want) {
			t.Errorf("expanded context card missing %q: %q", want, texts)
		}
	}
	if state.ai.panel.contextOpen != true {
		t.Fatal("context card closed during its own controls")
	}
	if result, handled := state.aiPanelKeyGesture(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitAIContextDetails}); !handled || !result.Repaint {
		t.Fatalf("Escape did not close the context card: %+v handled=%v", result, handled)
	}
	if state.ai.panel.contextOpen {
		t.Fatal("context card stayed open after Escape")
	}
}

func TestAIContextChipStaysInsideTheMessageBox(t *testing.T) {
	for _, width := range []float32{300, 380, 400, 420, 600} {
		state, _ := panelState(t, nil)
		withModel(t, state)
		state.setAIPanelOpen(true)
		state.ai.mode = agent.ModeAgent
		state.ai.panelWidth = width
		canvas, _ := paintAt(state, panelWide)
		box := panelHit(t, canvas, hitAIInput).Bounds
		chip := panelHit(t, canvas, hitAIContext).Bounds
		if chip.Width < 20 || chip.Height < 20 || chip.X < box.X || chip.Y < box.Y ||
			chip.X+chip.Width > box.X+box.Width+0.01 || chip.Y+chip.Height > box.Y+box.Height+0.01 {
			t.Errorf("width %g: context chip %+v does not fit the message box %+v", width, chip, box)
		}
		send := panelHit(t, canvas, hitAISend).Bounds
		if chip.X < send.X+send.Width && chip.X+chip.Width > send.X && chip.Y < send.Y+send.Height && chip.Y+chip.Height > send.Y {
			t.Errorf("width %g: context chip %+v overlaps Send %+v", width, chip, send)
		}
	}
}

func TestAIContextChipShowsTheWindowBeforeAnythingIsSent(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setLanguage(i18n.English)
	state.setAIPanelOpen(true)
	state.ai.modelName = "gpt-4o"
	canvas, texts := paintAt(state, panelWide)
	if !hasText(texts, "0 / 128K") {
		t.Fatalf("an empty context did not show the model's window: %q", texts)
	}
	if chip := panelHit(t, canvas, hitAIContext); chip.Label != "Context 0 / 128K" {
		t.Fatalf("context chip label = %q", chip.Label)
	}
	// A window nobody knows is not invented: a dash before anything is sent,
	// then the used count alone.
	state.ai.modelName = "some-unlisted-model"
	canvas, _ = paintAt(state, panelWide)
	if chip := panelHit(t, canvas, hitAIContext); chip.Label != "Context —" {
		t.Fatalf("unknown window before a request = %q", chip.Label)
	}
	state.ai.contextTokens = 30_000
	canvas, texts = paintAt(state, panelWide)
	if chip := panelHit(t, canvas, hitAIContext); chip.Label != "Context 30K" {
		t.Fatalf("unknown window after a request = %q", chip.Label)
	}
	if hasText(texts, "30K /") {
		t.Fatalf("an unknown window was given a maximum: %q", texts)
	}
}

func TestAIContextPrefersTheWindowTheProviderReported(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setLanguage(i18n.English)
	state.setAIPanelOpen(true)
	state.ai.modelName = "gpt-x" // the static table knows no window for it
	run := &aiRun{cancel: func() {}, open: -1, providerID: "p", model: "gpt-x", stats: aiRunStats{startedAt: 1 * time.Second}}
	state.ai.run = run
	state.aiEvent(run, agent.Event{
		Kind: agent.EventDone, Step: 1, Usage: llm.Usage{InputTokens: 30_000, OutputTokens: 800, ContextWindow: 272_000},
		ContextTokens: 30_000, ContextWindow: 272_000,
	})
	if state.aiContextWindow() != 272_000 {
		t.Fatalf("window = %d, want the one the provider reported", state.aiContextWindow())
	}
	canvas, _ := paintAt(state, panelWide)
	if chip := panelHit(t, canvas, hitAIContext); chip.Label != "Context 30K / 272K" {
		t.Fatalf("context chip label = %q", chip.Label)
	}
	// Another model must not inherit it: the table's value shows again.
	state.ai.modelName = "gpt-4o"
	if state.aiContextWindow() != 128_000 {
		t.Fatalf("another model kept the reported window: %d", state.aiContextWindow())
	}
	// Neither does the next conversation.
	state.ai.modelName = "gpt-x"
	if state.aiContextWindow() != 272_000 {
		t.Fatalf("window lost when the model came back: %d", state.aiContextWindow())
	}
	state.aiResetConversation()
	if state.aiContextWindow() != 0 {
		t.Fatalf("a new conversation kept the reported window: %d", state.aiContextWindow())
	}
}

func TestAIContextChipPaintsAHorizontalBar(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setLanguage(i18n.English)
	state.setAIPanelOpen(true)
	state.ai.modelName = "gpt-4o"
	state.ai.contextTokens = 64_000
	canvas, _ := paintAt(state, panelWide)
	chip := panelHit(t, canvas, hitAIContext).Bounds
	if chip.Width < aiContextBarWidth+2*9 {
		t.Fatalf("context chip %+v has no room for its bar", chip)
	}
	// The bar is the chip's only painted track: a rounded rectangle as wide as
	// the bar and as tall as it, inside the chip.
	found := false
	for _, rect := range canvas.Rectangles() {
		if rect.Bounds.Width == aiContextBarWidth && rect.Bounds.Height == aiContextBarHeight &&
			rect.Bounds.X >= chip.X && rect.Bounds.X+rect.Bounds.Width <= chip.X+chip.Width {
			found = true
		}
	}
	if !found {
		t.Fatalf("no %gx%g bar inside the context chip %+v", aiContextBarWidth, aiContextBarHeight, chip)
	}
}
