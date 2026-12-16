package workbench

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/style"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/i18n"
)

// openAIPanelView opens a headless window whose events go to the workbench, as
// the application's window does.
func openAIPanelView(t testing.TB, state *State) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint, OnResize: state.Resize,
		OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
		TextInput: state.AIPanelInput,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestApprovalButtonBackgroundStaysAboveTheCard(t *testing.T) {
	for _, look := range []appearance{appearanceLight, appearanceDark} {
		for _, size := range []gfx.Size{panelWide, panelNarrow} {
			for _, scenario := range []struct {
				name       string
				level      risk.Level
				needsText  bool
				escalation bool
			}{
				{name: "medium", level: risk.Medium},
				{name: "high", level: risk.High},
				{name: "critical", level: risk.Critical, needsText: true},
				{name: "escalation", level: risk.Medium, escalation: true},
			} {
				t.Run(fmt.Sprintf("%s/%g/%s", look, size.Width, scenario.name), func(t *testing.T) {
					state, _ := panelState(t, nil)
					withModel(t, state)
					state.setLanguage(i18n.Chinese)
					state.setAppearance(look)
					approval := approvalFixture(state, scenario.level, scenario.needsText)
					approval.escalation = scenario.escalation
					view := openAIPanelView(t, state)
					defer view.Close()
					if err := view.Resize(int(size.Width), int(size.Height)); err != nil {
						t.Fatal(err)
					}
					if err := view.Rest(); err != nil {
						t.Fatal(err)
					}
					snapshot := view.Snapshot()
					var approve gfx.Hit
					for _, hit := range snapshot.Hits {
						if hit.ID == hitAIApprove {
							approve = hit
							break
						}
					}
					if approve.Bounds.Width == 0 || approve.Disabled != scenario.needsText {
						t.Fatalf("approval button missing or incorrectly enabled: %+v", approve)
					}
					sampleX, sampleY := approve.Bounds.X+12, approve.Bounds.Y+approve.Bounds.Height/2
					var top app.Primitive
					for _, primitive := range snapshot.Primitives {
						if primitive.Kind != app.RectanglePrimitive || primitive.Color.Alpha == 0 ||
							!pointInRect(sampleX, sampleY, primitive.Bounds) ||
							primitive.Clipped && !pointInRect(sampleX, sampleY, primitive.Clip) {
							continue
						}
						if primitive.Layer >= top.Layer {
							top = primitive
						}
					}
					if math.Abs(float64(top.Bounds.X-approve.Bounds.X)) > 1 ||
						math.Abs(float64(top.Bounds.Y-approve.Bounds.Y)) > 1 ||
						math.Abs(float64(top.Bounds.Width-approve.Bounds.Width)) > 1 ||
						math.Abs(float64(top.Bounds.Height-approve.Bounds.Height)) > 1 {
						t.Fatalf("approval button background is covered: top=%+v button=%+v", top, approve.Bounds)
					}
					if !scenario.needsText {
						variant := components.ButtonPrimary
						if !scenario.escalation && scenario.level >= risk.High {
							variant = components.ButtonDanger
						}
						want := components.ButtonRecipe(state.Theme(), variant, gfx.State{}).Background
						if top.Color != want {
							t.Fatalf("approval background = %+v, want %+v", top.Color, want)
						}
					}
					if dir := os.Getenv("MOTTY_APPROVAL_SCREENSHOTS"); dir != "" && scenario.name == "medium" {
						if err := os.MkdirAll(dir, 0700); err != nil {
							t.Fatal(err)
						}
						if err := view.Screenshot(filepath.Join(dir, fmt.Sprintf("approval-%s-%g.png", look, size.Width))); err != nil {
							t.Fatal(err)
						}
					}
				})
			}
		}
	}
}

// The pinned question is a card, and the card's own background is one of the
// page's children. The confirming buttons are slots painted by hand, so they
// must be painted after those children; a review found the Allow button reduced
// to its label, near-black on the dark card, because the card's fill covered
// every button surface. This asserts the invariant that matters: whatever is
// painted last over the middle of the button is the button's own surface, not
// something behind it.
func TestTheApprovalButtonsSurfaceIsPaintedOverTheCard(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.mode = agent.ModeAgent
	state.setAIPanelOpen(true)
	state.ai.approvals = append(state.ai.approvals, &aiApproval{request: gate.Request{
		Tool:         "terminal_exec",
		Summary:      "touch created-by-assistant",
		SessionLabel: "staging-web",
		Assessment:   risk.Assessment{Level: risk.Medium},
	}})

	canvas, _ := paintAt(state, panelWide)
	approve := panelHit(t, canvas, hitAIApprove)
	want := components.ButtonRecipe(state.Theme(), components.ButtonPrimary, gfx.State{}).Background
	center := gfx.Point{
		X: approve.Bounds.X + approve.Bounds.Width/2,
		Y: approve.Bounds.Y + approve.Bounds.Height/2,
	}

	var last gfx.Rectangle
	found := false
	for _, rectangle := range canvas.Rectangles() {
		bounds := rectangle.Bounds
		if center.X < bounds.X || center.Y < bounds.Y ||
			center.X >= bounds.X+bounds.Width || center.Y >= bounds.Y+bounds.Height {
			continue
		}
		// A translucent tint lets the layers under it show; only an opaque fill
		// can hide the button's surface.
		if rectangle.Color.Alpha < 1 {
			continue
		}
		last, found = rectangle, true
	}
	if !found || last.Bounds != approve.Bounds || last.Color != want {
		t.Fatalf("what is painted last over the approval button's middle is %+v, want the button's own fill %+v at %+v",
			last, want, approve.Bounds)
	}
}

func TestAIApprovalAndEscalationButtonsFitTheirLabels(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		for _, escalation := range []bool{false, true} {
			for _, width := range []float32{aiPanelMin, 420} {
				for _, queued := range []int{1, 2} {
					t.Run(fmt.Sprintf("lang-%d/esc-%t/w-%g/q-%d", language, escalation, width, queued), func(t *testing.T) {
						state, _ := panelState(t, nil)
						withModel(t, state)
						state.messages = i18n.For(language)
						state.ai.mode = agent.ModeAsk
						state.ai.panelWidth = width
						state.setAIPanelOpen(true)
						for range queued {
							state.ai.approvals = append(state.ai.approvals, &aiApproval{
								escalation: escalation,
								request: gate.Request{
									Tool:       "request_agent_mode",
									Summary:    "ls",
									Assessment: risk.Assessment{Level: risk.Medium, Reasons: []string{"needs terminal"}},
								},
							})
						}

						canvas, _ := paintAt(state, panelWide)
						decline := panelHit(t, canvas, hitAIDecline)
						approve := panelHit(t, canvas, hitAIApprove)

						_, padding, fontSize, _ := style.ButtonGeometry(state.Theme().Metrics, style.SizeSmall)
						checkFits := func(name string, hit gfx.Hit) {
							t.Helper()
							need := canvas.TextWidthWeight(hit.Label, fontSize, gfx.WeightMedium)
							room := hit.Bounds.Width - 2*padding
							if need > room+0.01 {
								t.Errorf("%s button %q is too narrow: bounds width %.2f leaves %.2fpx content room, label needs %.2fpx",
									name, hit.Label, hit.Bounds.Width, room, need)
							}
							if hit.Bounds.X < state.ai.panel.rect.X || hit.Bounds.X+hit.Bounds.Width > state.ai.panel.rect.X+state.ai.panel.rect.Width+0.01 {
								t.Errorf("%s button %+v overflows AI panel %+v", name, hit.Bounds, state.ai.panel.rect)
							}
						}
						checkFits("decline", decline)
						checkFits("approve", approve)
						if decline.Bounds.X+decline.Bounds.Width > approve.Bounds.X+0.01 {
							t.Errorf("decline %+v overlaps approve %+v", decline.Bounds, approve.Bounds)
						}
					})
				}
			}
		}
	}
}
