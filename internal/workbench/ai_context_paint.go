package workbench

import (
	"fmt"
	"math"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/agent"
	"motty/internal/ai/store"
)

const (
	// aiContextBarWidth and aiContextBarHeight size the chip's bar: a thin line
	// that reads as an indicator beside its numbers.
	aiContextBarWidth  = float32(72)
	aiContextBarHeight = float32(5)
)

// declareAIContextChip declares the pill in the message box that shows how much
// of the model's context window the latest request occupies: a thin horizontal
// bar followed by the used and the maximum token counts.
func (state *State) declareAIContextChip() ui.Box {
	pal, m := state.pal, state.messages.AIPanel
	panel := &state.ai.panel
	view := state.aiContextSnapshot()
	label := state.aiContextPillText(view)
	fill := pal.surfaceSoft
	canvas := ui.Canvas()
	if canvas != nil && (canvas.Pressed() == hitAIContext || canvas.Hovered() == hitAIContext) || panel.contextOpen {
		fill = pal.surfaceHot
	}
	// A narrow box takes it out of the bar's width, never out of the counts:
	// the chip is never narrower than its text.
	minWidth := float32(2*9 + 6)
	if canvas != nil {
		minWidth += canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium)
	}
	chip := ui.Row().Height(aiSendSize-4).PadX(9).Gap(6).Shrink(1).MinWidth(minWidth).Items(ui.Center).Background(fill).Radius((aiSendSize-4)/2).
		HitWith(hitAIContext, fmt.Sprintf(m.ContextPillFmt, label), gfx.HitOptions{Role: gfx.RoleButton, Expanded: panel.contextOpen, Hint: m.ContextHint}).Children(func() {
		ui.Slot().Size(aiContextBarWidth, aiContextBarHeight).Shrink(1).MinWidth(0).Draw(func(d *ui.DrawContext) { state.paintAIContextBar(d, view.ratio) })
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Ellipsis().Shrink(0)
	})
	if panel.contextOpen {
		state.declareAIContextPopover(chip)
	}
	return chip
}

// aiContextPillText is the chip's value: the used and the maximum token counts
// when the window is known (0 / maximum before anything is sent), the used
// count alone when it is not, and a dash when nothing is known at all.
func (state *State) aiContextPillText(view aiContextView) string {
	switch {
	case view.window > 0:
		return fmt.Sprintf("%s / %s", state.aiFormatTokens(view.tokens), state.aiFormatTokens(view.window))
	case view.tokens > 0:
		return state.aiFormatTokens(view.tokens)
	default:
		return "—"
	}
}

// aiContextPillReserve is the width the chip's counts are given when the
// composer decides what fits: the widest they get in practice, so the row the
// chip sits in does not change as a conversation grows.
func (state *State) aiContextPillReserve(canvas *gfx.Canvas) float32 {
	if canvas == nil {
		return 0
	}
	width := canvas.TextWidthWeight(state.aiContextPillText(state.aiContextSnapshot()), metrics.FontSizeS, gfx.WeightMedium)
	sample := state.aiFormatTokens(999_940) + " / " + state.aiFormatTokens(999_940)
	return max(width, canvas.TextWidthWeight(sample, metrics.FontSizeS, gfx.WeightMedium))
}

// declareAIContextPopover declares the card above the context pill. The
// Popover owns the outside press and Escape dismissal.
func (state *State) declareAIContextPopover(anchor ui.Box) {
	panel := &state.ai.panel
	width := min(max(panel.rect.Width-2*aiPad, 280), 360)
	ui.Popover(anchor, &panel.contextOpen, ui.PopoverSpec{
		Side:   components.PopoverTop,
		Align:  ui.End,
		Width:  width,
		Radius: radius.popup,
	}, state.declareAIContextCard)
}

func (state *State) declareAIContextCard() {
	view := state.aiContextSnapshot()
	ui.Column().FillWidth().Gap(10).Children(func() {
		state.declareAIContextHeader()
		state.declareAIContextProgress(view)
		state.declareAIContextOverview(view)
		if state.ai.panel.contextDetails {
			state.declareAIContextDetails(view)
		}
		ui.Divider().Background(state.pal.line)
		state.declareAIContextSession()
		ui.Divider().Background(state.pal.line)
		state.declareAIContextRequests(view)
	})
}

func (state *State) declareAIContextHeader() {
	m, pal := state.messages.AIPanel, state.pal
	ui.Row().FillWidth().Height(24).Items(ui.Center).Children(func() {
		ui.Text(m.ContextTitle).FontSize(aiSizes.body).Weight(gfx.WeightBold).Color(pal.text).LineHeight(aiSizes.bodyLine)
		ui.Spacer()
		label := state.ai.modelName
		if model := state.aiCurrentModel(); model != nil {
			isCLI := false
			if provider, ok := state.aiProviderByID(state.ai.modelProvider); ok {
				isCLI = provider.Kind == store.KindCodexCLI
			}
			label = state.aiModelLabel(isCLI, *model)
		}
		if label == "" {
			return
		}
		ui.Row().Height(24).PadX(8).Gap(4).Shrink(0).Items(ui.Center).Background(pal.surfaceSoft).Radius(12).Children(func() {
			if icon, ok := state.aiSelectedProviderIcon(); ok {
				ui.Icon(icon).Size(12, 12).Color(pal.muted).Shrink(0)
			}
			ui.Text(label).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(aiSizes.smallLine).MaxWidth(150).Ellipsis()
		})
	})
}

func (state *State) declareAIContextProgress(view aiContextView) {
	pal := state.pal
	color := state.aiContextColor(view.ratio)
	ui.Slot().FillWidth().Height(6).Shrink(0).Draw(func(d *ui.DrawContext) {
		bounds := d.Rect
		d.Canvas.Rounded(bounds, bounds.Height/2, pal.surfaceSoft)
		if view.ratio <= 0 {
			return
		}
		filled := gfx.Rect{X: bounds.X, Y: bounds.Y, Width: bounds.Width * float32(view.ratio), Height: bounds.Height}
		d.Canvas.Rounded(filled, bounds.Height/2, color)
	})
}

func (state *State) declareAIContextOverview(view aiContextView) {
	pal := state.pal
	ui.Row().FillWidth().Items(ui.Center).Children(func() {
		switch {
		case view.window > 0:
			ui.Text(aiPercentText(view.ratio)).FontSize(aiSizes.small).Weight(gfx.WeightBold).Color(pal.text)
			ui.Text(fmt.Sprintf(" · %s / %s", state.aiFormatTokens(view.tokens), state.aiFormatTokens(view.window))).
				FontSize(aiSizes.small).Color(pal.muted)
		case view.tokens > 0:
			ui.Text(state.aiFormatTokens(view.tokens)).FontSize(aiSizes.small).Weight(gfx.WeightBold).Color(pal.text)
		default:
			ui.Text("—").FontSize(aiSizes.small).Weight(gfx.WeightBold).Color(pal.text)
		}
		ui.Spacer()
		state.declareAIContextDetailsToggle()
	})
}

func (state *State) declareAIContextDetailsToggle() {
	m, pal := state.messages.AIPanel, state.pal
	label := m.ContextDetails
	if state.ai.panel.contextDetails {
		label = m.ContextDetailsHide
	}
	fill := gfx.Color{}
	if canvas := ui.Canvas(); canvas != nil && (canvas.Hovered() == hitAIContextDetails || canvas.Pressed() == hitAIContextDetails) {
		fill = pal.surfaceSoft
	}
	ui.Row().Height(22).PadX(6).Gap(3).Shrink(0).Items(ui.Center).Background(fill).Radius(radius.item).
		HitWith(hitAIContextDetails, label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: state.ai.panel.contextDetails}).Children(func() {
		ui.Text(label).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.accent).LineHeight(aiSizes.smallLine)
		ui.Icon(lucideIcons[iconChevronDown]).Size(12, 12).Color(pal.accent).Shrink(0)
	})
}

func (state *State) declareAIContextDetails(view aiContextView) {
	m, pal := state.messages.AIPanel, state.pal
	if !view.known() {
		ui.Text("—").FontSize(aiSizes.small).Color(pal.faint).LineHeight(aiSizes.smallLine)
		return
	}
	ui.Column().FillWidth().Gap(4).Children(func() {
		state.declareAIContextPart(m.ContextSystem, view.parts.System)
		state.declareAIContextPart(m.ContextMessages, view.parts.Messages)
		state.declareAIContextPart(m.ContextTools, view.parts.Tools)
		state.declareAIContextPart(m.ContextImages, view.parts.Images)
		source := m.ContextMeasured
		if view.estimated {
			source = m.ContextEstimated
		}
		line := source
		if view.parts.Total() != view.tokens {
			line += " · " + m.ContextBreakdownEstimated
		}
		if view.window <= 0 {
			line += " · " + m.ContextWindowUnknown
		}
		ui.Text(line).FontSize(aiSizes.small).Color(pal.faint).LineHeight(aiSizes.smallLine)
	})
}

func (state *State) declareAIContextPart(label string, tokens int) {
	pal := state.pal
	if tokens <= 0 {
		return
	}
	ui.Row().FillWidth().Items(ui.Center).Children(func() {
		ui.Text(label).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1).Ellipsis()
		ui.Text(state.aiFormatTokens(tokens)).FontSize(aiSizes.small).Color(pal.text).LineHeight(aiSizes.smallLine).Shrink(0)
	})
}

func (state *State) declareAIContextSession() {
	m, pal := state.messages.AIPanel, state.pal
	usage := state.aiSessionUsage()
	total := usage.InputTokens + usage.OutputTokens
	ui.Row().FillWidth().Items(ui.Center).Children(func() {
		ui.Text(m.ContextSession).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiSizes.smallLine).Grow(1)
		ui.Text(fmt.Sprintf(m.ContextSessionTotalFmt, state.aiFormatTokens(total))).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiSizes.smallLine).Shrink(0)
	})
	ui.Row().FillWidth().Gap(8).Children(func() {
		ui.Text(fmt.Sprintf(m.ContextInputFmt, state.aiFormatTokens(usage.InputTokens))).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1)
		ui.Text(fmt.Sprintf(m.ContextOutputFmt, state.aiFormatTokens(usage.OutputTokens))).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1)
		if ratio, ok := aiCacheHitRatio(usage); ok {
			ui.Text(fmt.Sprintf(m.ContextCacheHitFmt, int(math.Round(ratio*100)))).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1)
		}
	})
}

func (state *State) declareAIContextRequests(view aiContextView) {
	m, pal := state.messages.AIPanel, state.pal
	fill := gfx.Color{}
	if canvas := ui.Canvas(); canvas != nil && (canvas.Hovered() == hitAIContextRequests || canvas.Pressed() == hitAIContextRequests) {
		fill = pal.surfaceSoft
	}
	ui.Row().FillWidth().Height(26).PadX(6).Gap(6).Items(ui.Center).Background(fill).Radius(radius.item).
		HitWith(hitAIContextRequests, m.ContextRequests, gfx.HitOptions{Role: gfx.RoleButton, Expanded: state.ai.panel.contextRequests}).Children(func() {
		ui.Icon(lucideIcons[iconGauge]).Size(14, 14).Color(pal.muted).Shrink(0)
		ui.Text(m.ContextRequests).FontSize(aiSizes.small).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(aiSizes.smallLine).Grow(1)
		icon := iconChevronRight
		if state.ai.panel.contextRequests {
			icon = iconChevronDown
		}
		ui.Icon(lucideIcons[icon]).Size(14, 14).Color(pal.muted).Shrink(0)
	})
	if !state.ai.panel.contextRequests {
		return
	}
	requests := state.aiContextRequests()
	if len(requests) == 0 {
		ui.Text(m.ContextRequestsEmpty).FontSize(aiSizes.small).Color(pal.faint).LineHeight(aiSizes.smallLine)
		return
	}
	ui.Scroll().Height(150).Shrink(0).Scrollbars().Children(func() {
		ui.Column().FillWidth().Gap(6).Children(func() {
			for index, request := range requests {
				state.declareAIContextRequest(index, request, view.window)
			}
		})
	})
}

func (state *State) declareAIContextRequest(index int, request agent.RequestUsage, window int) {
	m, pal := state.messages.AIPanel, state.pal
	ui.Column().FillWidth().Gap(2).PadY(4).Children(func() {
		ui.Row().FillWidth().Items(ui.Center).Children(func() {
			ui.Text(fmt.Sprintf(m.ContextRequestFmt, index+1)).FontSize(aiSizes.small).Weight(gfx.WeightBold).Color(pal.text).LineHeight(aiSizes.smallLine).Grow(1)
			ui.Text(aiRunDurationText(request.Duration)).FontSize(aiSizes.small).Color(pal.faint).LineHeight(aiSizes.smallLine).Shrink(0)
		})
		ui.Row().FillWidth().Gap(8).Children(func() {
			ui.Text(fmt.Sprintf(m.ContextRequestInOutFmt, state.aiFormatTokens(request.Usage.InputTokens), state.aiFormatTokens(request.Usage.OutputTokens))).
				FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Grow(1)
			context := state.aiFormatTokens(request.ContextTokens)
			if window > 0 && request.ContextTokens > 0 {
				context = aiPercentText(min(float64(request.ContextTokens)/float64(window), 1))
			}
			ui.Text(fmt.Sprintf(m.ContextRequestContextFmt, context)).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Shrink(0)
			if ratio, ok := aiCacheHitRatio(request.Usage); ok {
				ui.Text(fmt.Sprintf(m.ContextRequestCacheFmt, int(math.Round(ratio*100)))).FontSize(aiSizes.small).Color(pal.muted).LineHeight(aiSizes.smallLine).Shrink(0)
			}
		})
	})
}

// paintAIContextBar paints the chip's bar: a faint track with the occupied
// share in a color that grows warmer as the context fills. A share too small to
// see still paints a dot, so a used context never reads as an empty one.
func (state *State) paintAIContextBar(d *ui.DrawContext, ratio float64) {
	bounds := d.Rect
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	radius := min(bounds.Width, bounds.Height) / 2
	d.Canvas.Rounded(bounds, radius, withAlpha(state.pal.faint, 0.28))
	if ratio <= 0 {
		return
	}
	filled := gfx.Rect{X: bounds.X, Y: bounds.Y, Width: max(bounds.Width*float32(min(ratio, 1)), min(bounds.Height, bounds.Width)), Height: bounds.Height}
	d.Canvas.Rounded(filled, radius, state.aiContextColor(ratio))
}
