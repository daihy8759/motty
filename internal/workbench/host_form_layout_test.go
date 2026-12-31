package workbench

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/loginexpect"
)

// hostFormLayoutWindow 尺寸足够高，即使 SSH 高级选项和空闲保活行全部展开，
// 整个主机表单也能完整落在对话框内，不会被滚动裁剪控件。
const ()

func hostFormLayoutNear(got, want float32) bool {
	return math.Abs(float64(got-want)) <= 0.01
}

func loginExpectRules(count int) loginexpect.Config {
	cfg := loginexpect.Config{Enabled: true}
	for index := 0; index < count; index++ {
		cfg.Steps = append(cfg.Steps, loginexpect.Step{
			Expect:  fmt.Sprintf("prompt%d:", index+1),
			Send:    fmt.Sprintf("reply%d", index+1),
			Timeout: time.Duration(index+1) * time.Second,
		})
	}
	return cfg
}

func layoutHit(t *testing.T, driver *app.Driver, id gfx.ID) gfx.Rect {
	t.Helper()
	hit := paintedHit(t, driver, id)
	if hit.Role == gfx.RoleCheckbox {
		// 复选框的指针命中区会向其方框上下各外扩 8px，其所在行是按命中区
		// 中心对齐的 20px 盒子。
		center := hit.Bounds.Y + hit.Bounds.Height/2
		return gfx.Rect{
			X: hit.Bounds.X, Y: center - dialogCheckHeight/2,
			Width: hit.Bounds.Width, Height: dialogCheckHeight,
		}
	}
	return hit.Bounds
}

// layoutComboboxIn 查找绘制在 slot 内的页面 Select 触发器。页面 select 使用
// 页面自身的命中身份而不是表单的 Stop ID，因此布局测试通过该 slot 定位它们。
func layoutComboboxIn(t *testing.T, driver *app.Driver, slot gfx.Rect) gfx.Rect {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role != gfx.RoleCombobox || hit.Bounds.Width <= 0 || hit.Bounds.Height <= 0 {
			continue
		}
		bounds := hit.Bounds
		if bounds.Y >= slot.Y-0.01 && bounds.Y+bounds.Height <= slot.Y+slot.Height+0.01 &&
			bounds.X < slot.X+slot.Width && bounds.X+bounds.Width > slot.X {
			return bounds
		}
	}
	t.Fatalf("no combobox was painted inside %v", slot)
	return gfx.Rect{}
}

func layoutHasHit(driver *app.Driver, id gfx.ID) bool {
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id && !hit.IsLabel && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
			return true
		}
	}
	return false
}

func requireHitInside(t *testing.T, name string, bounds, section gfx.Rect) {
	t.Helper()
	if bounds.Y < section.Y-0.01 || bounds.Y+bounds.Height > section.Y+section.Height+0.01 {
		t.Fatalf("%s at %v lies outside its section %v vertically", name, bounds, section)
	}
}

func requireNoOverlap(t *testing.T, aName string, a, b gfx.Rect, bName string) {
	t.Helper()
	if a.X < b.X+b.Width-0.01 && b.X < a.X+a.Width-0.01 &&
		a.Y < b.Y+b.Height-0.01 && b.Y < a.Y+a.Height-0.01 {
		t.Fatalf("%s at %v overlaps %s at %v", aName, a, bName, b)
	}
}

func layoutRadioByLabel(t *testing.T, driver *app.Driver, label string) gfx.Hit {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == label && hit.Role == gfx.RoleRadio && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
			return hit
		}
	}
	t.Fatalf("no radio choice labeled %q was painted", label)
	return gfx.Hit{}
}

type layoutBand struct {
	name        string
	top, bottom float32
}

// renderedHostFormHeight 测量表单内容从协议行顶部内边距到该协议渲染的
// 最后一个区块底部的高度。它必须等于 hostFormHeight，否则对话框会低估
// 或高估表单高度。
func renderedHostFormHeight(state *State) float32 {
	body := &state.editor.form.body
	top := body.protocol.Rect().Y - 2 // 内容列顶部 2px 内边距
	var last gfx.Rect
	if body.loginExpect.Valid() {
		last = body.loginExpect.Rect()
	}
	if body.vncRows.Valid() {
		last = body.vncRows.Rect()
	}
	return last.Y + last.Height - top
}

// verifyHostFormLayout 检查所有协议共有的不变量：高度估算与实际布局
// 一致，折叠标题行保持 32px 行高及上下各 8px 间距，相邻区块不重叠，
// 且空闲保活行位于 Advanced 区块内、登录脚本区块上方。
func verifyHostFormLayout(t *testing.T, state *State, driver *app.Driver) {
	t.Helper()
	editor := &state.editor
	body := &editor.form.body
	sections := editor.sectionTargets()
	if !body.protocol.Valid() {
		t.Fatal("the host form did not lay out its protocol row")
	}
	actual := renderedHostFormHeight(state)
	// 与 declareHostFormBody 传入 hostFormHeight 的 split 与 availWidth 口径一致。
	split := body.protocol.Rect().Height == 0 // split 模式协议行位于侧栏，内容列为 0 高占位
	availWidth := max(editor.form.layoutBody.Width-8, 0)
	if state.hostFormHeight(sections, split, availWidth) > editor.form.layoutBody.Height {
		availWidth = max(availWidth-12, 0)
	}
	if want := state.hostFormHeight(sections, split, availWidth); !hostFormLayoutNear(actual, want) {
		t.Fatalf("rendered form height %.2f, hostFormHeight() %.2f (split=%v, availWidth=%.1f)", actual, want, split, availWidth)
	}

	var bands []layoutBand
	addBand := func(name string, top, bottom float32) {
		for _, prev := range bands {
			if top < prev.bottom-0.01 {
				t.Fatalf("%s starts at %.2f, over %s ending at %.2f", name, top, prev.name, prev.bottom)
			}
		}
		bands = append(bands, layoutBand{name: name, top: top, bottom: bottom})
	}

	if body.startHeader.Valid() {
		header := body.startHeader.Rect()
		if !hostFormLayoutNear(header.Height, 32) {
			t.Fatalf("start folders header height %.2f, want 32", header.Height)
		}
		top := header.Y - advancedHeaderGap
		hit := layoutHit(t, driver, hitStartFolders)
		if !hostFormLayoutNear(hit.Y, header.Y) || !hostFormLayoutNear(hit.Height, 32) {
			t.Fatalf("start folders header hit %v does not match its row %v", hit, header)
		}
		if editor.startFoldersOpen {
			if !body.advanced.Valid() {
				t.Fatal("open start folders section has no advanced section after it")
			}
			height := body.advanced.Rect().Y - top
			if want := state.startFoldersHeight(sections.folders); !hostFormLayoutNear(height, want) {
				t.Fatalf("start folders height %.2f, startFoldersHeight() %.2f", height, want)
			}
		} else if !hostFormLayoutNear(body.advanced.Rect().Y-(header.Y+header.Height), advancedHeaderGap) {
			t.Fatalf("closed start folders header bottom gap %.2f, want %d", body.advanced.Rect().Y-(header.Y+header.Height), advancedHeaderGap)
		}
		if editor.startFoldersOpen {
			if local, remote := editor.form.localStartField.box.Rect(), editor.form.remoteStartField.box.Rect(); local.Y <= header.Y+header.Height || remote.Y <= local.Y {
				t.Fatalf("start folders fields out of order: header %v local %v remote %v", header, local, remote)
			}
		}
		addBand("start folders", top, top+state.startFoldersHeight(sections.folders))
	}

	if body.advanced.Valid() {
		adv := body.advanced.Rect()
		if want := state.advancedSectionHeight(sections.advanced); !hostFormLayoutNear(adv.Height, want) {
			t.Fatalf("advanced section height %.2f, advancedSectionHeight() %.2f", adv.Height, want)
		}
		header := body.advancedHeader.Rect()
		if !hostFormLayoutNear(header.Height, 32) {
			t.Fatalf("advanced header height %.2f, want 32", header.Height)
		}
		hit := layoutHit(t, driver, hitDialogAdvanced)
		if !hostFormLayoutNear(hit.Y, header.Y) || !hostFormLayoutNear(hit.Height, 32) {
			t.Fatalf("advanced header hit %v does not match its row %v", hit, header)
		}
		if !hostFormLayoutNear(header.Y-adv.Y, advancedHeaderGap) {
			t.Fatalf("advanced header top gap %.2f, want %d", header.Y-adv.Y, advancedHeaderGap)
		}
		if !editor.advancedOpen {
			if !hostFormLayoutNear(adv.Y+adv.Height-(header.Y+header.Height), advancedHeaderGap) {
				t.Fatalf("closed advanced header bottom gap %.2f, want %d", adv.Y+adv.Height-(header.Y+header.Height), advancedHeaderGap)
			}
		} else {
			if editor.protocol.usesSSH() {
				// 合并后 SSH/SFTP 的传输、代理、跳板与登录步骤行排在算法行上方。
				slot := editor.form.algoBody.algo.Rect()
				wantSlotY := header.Y + header.Height + advancedHeaderGap + state.hostConnectionOptionsHeight()
				if !hostFormLayoutNear(slot.Y, wantSlotY) {
					t.Fatalf("algorithm choice starts at %.2f, want %.2f under connection options", slot.Y, wantSlotY)
				}
			}
			idle := &editor.form.idleBody
			if idle.interval.Valid() {
				type idleRow struct {
					name string
					box  ui.Box
					rect gfx.Rect
				}
				candidates := []idleRow{
					{"idle interval", idle.interval, gfx.Rect{}},
					{"idle custom interval", idle.customInterval, gfx.Rect{}},
					{"idle unit", idle.unit, gfx.Rect{}},
					{"idle input", idle.input, gfx.Rect{}},
					{"idle custom input", idle.customInput, gfx.Rect{}},
				}
				var placed []idleRow
				for _, row := range candidates {
					if !row.box.Valid() {
						continue
					}
					row.rect = row.box.Rect()
					if row.rect.Width <= 0 || row.rect.Height <= 0 {
						continue
					}
					requireHitInside(t, row.name, row.rect, adv)
					for _, prev := range placed {
						requireNoOverlap(t, row.name, row.rect, prev.rect, prev.name)
					}
					placed = append(placed, row)
				}
				last := placed[0]
				for _, row := range placed[1:] {
					if row.rect.Y > last.rect.Y {
						last = row
					}
				}
				if !hostFormLayoutNear(adv.Y+adv.Height-(last.rect.Y+last.rect.Height), 16) {
					t.Fatalf("idle keepalive last row ends %.2f above advanced bottom, want 16 (last %s)", adv.Y+adv.Height-(last.rect.Y+last.rect.Height), last.name)
				}
				intervalHit := layoutComboboxIn(t, driver, idle.interval.Rect())
				requireHitInside(t, "idle keepalive select", intervalHit, adv)
				if idle.input.Valid() {
					inputHit := layoutComboboxIn(t, driver, idle.input.Rect())
					requireNoOverlap(t, "idle keepalive select", intervalHit, inputHit, "idle input select")
				}
				if idle.customInput.Valid() {
					requireHitInside(t, "idle custom input", layoutHit(t, driver, hitDialogIdleCustomInput), adv)
				}
			}
		}
		addBand("advanced", adv.Y, adv.Y+adv.Height)
	}

	if body.loginExpect.Valid() {
		section := body.loginExpect.Rect()
		if want := state.loginExpectSectionHeight(); !hostFormLayoutNear(section.Height, want) {
			t.Fatalf("login expect height %.2f, loginExpectSectionHeight() %.2f", section.Height, want)
		}
		headerHit := layoutHit(t, driver, hitDialogLoginExpectHeader)
		if !hostFormLayoutNear(headerHit.Height, 32) {
			t.Fatalf("login expect header height %.2f, want 32", headerHit.Height)
		}
		if !hostFormLayoutNear(headerHit.Y-section.Y, advancedHeaderGap) {
			t.Fatalf("login expect header top gap %.2f, want %d", headerHit.Y-section.Y, advancedHeaderGap)
		}
		requireHitInside(t, "login expect header", headerHit, section)
		if !editor.loginExpectOpen {
			if !hostFormLayoutNear(section.Y+section.Height-(headerHit.Y+headerHit.Height), advancedHeaderGap) {
				t.Fatalf("closed login expect header bottom gap %.2f, want %d", section.Y+section.Height-(headerHit.Y+headerHit.Height), advancedHeaderGap)
			}
		} else {
			enable := layoutHit(t, driver, hitDialogLoginExpectEnable)
			requireHitInside(t, "login expect enable", enable, section)
			wantEnableY := headerHit.Y + headerHit.Height + advancedHeaderGap + loginExpectHintHeight + loginExpectHintGap
			if !hostFormLayoutNear(enable.Y, wantEnableY) {
				t.Fatalf("login expect enable at %.2f, want %.2f below the hint", enable.Y, wantEnableY)
			}
			prevBottom := enable.Y + enable.Height
			steps := len(editor.loginExpect.Steps)
			for index := 0; index < steps; index++ {
				rowTop := enable.Y + enable.Height + loginExpectEnableGapBelow + float32(index)*loginExpectRowHeight
				rowBottom := rowTop + loginExpectRowHeight
				if rowTop < prevBottom-0.01 {
					t.Fatalf("login expect rule %d starts at %.2f over the row above ending at %.2f", index, rowTop, prevBottom)
				}
				edit := layoutHit(t, driver, hitDialogLoginExpectEditList.At(index))
				remove := layoutHit(t, driver, hitDialogLoginExpectDeleteList.At(index))
				for _, control := range []struct {
					name   string
					bounds gfx.Rect
				}{{"rule edit button", edit}, {"rule delete button", remove}} {
					requireHitInside(t, control.name, control.bounds, section)
					if control.bounds.Y < rowTop-0.01 || control.bounds.Y+control.bounds.Height > rowBottom+0.01 {
						t.Fatalf("rule %d %s %v is outside its %.0fpx row %.2f..%.2f", index, control.name, control.bounds, float32(loginExpectRowHeight), rowTop, rowBottom)
					}
				}
				requireNoOverlap(t, "rule edit button", edit, remove, "rule delete button")
				prevBottom = rowBottom
			}
			add := layoutHit(t, driver, hitDialogLoginExpectAdd)
			requireHitInside(t, "login expect add button", add, section)
			wantAddY := enable.Y + enable.Height + loginExpectEnableGapBelow + float32(steps)*loginExpectRowHeight + loginExpectAddGap
			if !hostFormLayoutNear(add.Y, wantAddY) {
				t.Fatalf("login expect add button at %.2f, want %.2f below the rules", add.Y, wantAddY)
			}
			if !hostFormLayoutNear(add.Height, loginExpectAddHeight) {
				t.Fatalf("login expect add button height %.2f, want %d", add.Height, loginExpectAddHeight)
			}
			if !hostFormLayoutNear(section.Y+section.Height-(add.Y+add.Height), loginExpectAddGap) {
				t.Fatalf("login expect add button bottom gap %.2f, want %d", section.Y+section.Height-(add.Y+add.Height), loginExpectAddGap)
			}
		}
		if body.advanced.Valid() {
			// 空闲保活行位于 Advanced 区块内，必须严格保持在登录脚本区块上方。
			if body.advanced.Rect().Y+body.advanced.Rect().Height > section.Y+0.01 {
				t.Fatalf("advanced section ends at %.2f below login expect start %.2f", body.advanced.Rect().Y+body.advanced.Rect().Height, section.Y)
			}
		}
		addBand("login expect", section.Y, section.Y+section.Height)
	}

	if body.vncRows.Valid() {
		section := body.vncRows.Rect()
		if want := state.desktopRowsHeight(); !hostFormLayoutNear(section.Height, want) {
			t.Fatalf("desktop rows height %.2f, desktopRowsHeight() %.2f", section.Height, want)
		}
		var controls []gfx.ID
		controls = append(controls, hitDialogViaSSH, hitDialogClipboard, hitDialogChromeless)
		switch editor.protocol {
		case protocolSPICE:
			controls = append(controls, hitDialogSpiceTLS)
		case protocolRDP:
			controls = append(controls,
				hitDialogConsole, hitDialogRemoteAudio, hitDialogH264, hitDialogMicrophone, hitDialogAllMonitors,
				hitDialogSharedFolder, hitDialogTLSOnly, hitDialogRawNTLM, hitDialogLegacyTLS,
				hitDialogStandardSecurity, hitDialogStandardFallback, hitDialogReconnectOnResize,
				hitDialogEffectWallpaper, hitDialogEffectFontSmoothing, hitDialogEffectComposition,
				hitDialogEffectWindowDrag, hitDialogEffectAnimations, hitDialogEffectThemes,
				hitDialogEffectCursorShadow,
			)
		}
		var rects []gfx.Rect
		for _, id := range controls {
			hit := layoutHit(t, driver, id)
			requireHitInside(t, fmt.Sprintf("desktop control %v", id), hit, section)
			for index, prev := range rects {
				requireNoOverlap(t, fmt.Sprintf("desktop control %v", id), hit, prev, fmt.Sprintf("desktop control %v", controls[index]))
			}
			rects = append(rects, hit)
		}
		addBand("desktop rows", section.Y, section.Y+section.Height)
	}

	for index := 1; index < len(bands); index++ {
		prev, next := bands[index-1], bands[index]
		if next.top < prev.bottom-0.01 {
			t.Fatalf("%s at %.2f overlaps %s ending at %.2f", next.name, next.top, prev.name, prev.bottom)
		}
		if next.top > prev.bottom+0.01 {
			t.Fatalf("%s starts %.2f below %s, leaving an unaccounted gap", next.name, next.top-prev.bottom, prev.name)
		}
	}
}

func TestHostFormLayoutSectionsDoNotOverlap(t *testing.T) {
	scenarios := []struct {
		name      string
		configure func(*hostEditor)
		check     func(*testing.T, *State, *app.Driver)
	}{
		{
			name: "SSH default",
			check: func(t *testing.T, state *State, driver *app.Driver) {
				if state.editor.form.body.advanced.Rect().Height != advancedHeaderHeight {
					t.Fatalf("closed advanced height = %.1f, want %d", state.editor.form.body.advanced.Rect().Height, advancedHeaderHeight)
				}
			},
		},
		{
			name:      "SSH advanced open",
			configure: func(editor *hostEditor) { editor.advancedOpen = true },
			check: func(t *testing.T, state *State, driver *app.Driver) {
				advanced := state.editor.form.body.advanced.Rect()
				interval := layoutComboboxIn(t, driver, state.editor.form.idleBody.interval.Rect())
				if interval.Y+interval.Height > advanced.Y+advanced.Height+0.01 {
					t.Fatalf("idle keepalive at %v overflows the advanced section ending at %.2f", interval, advanced.Y+advanced.Height)
				}
				requireNoOverlap(t, "idle keepalive", interval, layoutHit(t, driver, hitDialogLoginExpectHeader), "login expect header")
			},
		},
		{
			name: "SSH advanced idle keepalive on",
			configure: func(editor *hostEditor) {
				editor.advancedOpen = true
				editor.idleKeepAlive = idleKeepAliveFiveMinutes
				editor.loginExpectOpen = true
				editor.loginExpect = loginExpectRules(2)
			},
			check: func(t *testing.T, state *State, driver *app.Driver) {
				input := layoutComboboxIn(t, driver, state.editor.form.idleBody.input.Rect())
				header := layoutHit(t, driver, hitDialogLoginExpectHeader)
				requireNoOverlap(t, "idle input select", input, header, "login expect header")
				if input.Y+input.Height > header.Y {
					t.Fatalf("idle input select ending at %.2f reaches login expect header at %.2f", input.Y+input.Height, header.Y)
				}
			},
		},
		{
			name: "SSH advanced custom algorithms and idle custom with login rules",
			configure: func(editor *hostEditor) {
				editor.advancedOpen = true
				editor.algoMode = algoCustom
				editor.algorithms.Insert("aes128-ctr")
				editor.loginCommand.Insert("su -")
				editor.loginPrompt.Insert("Password:")
				editor.idleKeepAlive = idleKeepAliveCustom
				editor.idleInputChosen = true
				editor.idleInput = idleInputCustom
				editor.idleInputCustom.Insert(`\r`)
				editor.idleInterval.Insert("90")
				editor.transfer = transferSFTP
				editor.startFoldersOpen = true
				editor.localStart.Insert("/tmp")
				editor.remoteStart.Insert("/srv")
				editor.loginExpectOpen = true
				editor.loginExpect = loginExpectRules(3)
			},
			check: func(t *testing.T, state *State, driver *app.Driver) {
				advanced := state.editor.form.body.advanced.Rect()
				header := layoutHit(t, driver, hitDialogLoginExpectHeader)
				idleBody := &state.editor.form.idleBody
				controls := []struct {
					name string
					rect gfx.Rect
				}{
					{"custom algorithms field", layoutHit(t, driver, hitDialogAlgorithms)},
					{"login command", layoutHit(t, driver, hitDialogLoginCommand)},
					{"login prompt", layoutHit(t, driver, hitDialogLoginPrompt)},
					{"login password", layoutHit(t, driver, hitDialogLoginPassword)},
					{"idle keepalive select", layoutComboboxIn(t, driver, idleBody.interval.Rect())},
					{"idle custom interval", layoutHit(t, driver, hitDialogIdleInterval)},
					{"idle input select", layoutComboboxIn(t, driver, idleBody.input.Rect())},
					{"idle custom input", layoutHit(t, driver, hitDialogIdleCustomInput)},
				}
				for index, control := range controls {
					requireHitInside(t, control.name, control.rect, advanced)
					requireNoOverlap(t, control.name, control.rect, header, "login expect header")
					for prevIndex := 0; prevIndex < index; prevIndex++ {
						prev := controls[prevIndex]
						requireNoOverlap(t, control.name, control.rect, prev.rect, prev.name)
					}
				}
				// 最后一行空闲保活必须明显结束于登录脚本区块上方，不能像旧版
				// 固定高度 Advanced slot 那样覆盖其标题。
				lastIdle := state.editor.form.idleBody.customInput.Rect()
				loginSection := state.editor.form.body.loginExpect.Rect()
				if gap := loginSection.Y - (lastIdle.Y + lastIdle.Height); !hostFormLayoutNear(gap, 16) {
					t.Fatalf("idle custom input row ends %.2f above login expect, want the 16px trailing gap", gap)
				}
				for _, control := range []struct {
					name string
					id   gfx.ID
				}{
					{"local start folder", hitDialogLocalStartFolder},
					{"remote start folder", hitDialogRemoteStartFolder},
				} {
					hit := layoutHit(t, driver, control.id)
					if hit.Y+hit.Height > advanced.Y+0.01 {
						t.Fatalf("%s ending at %.2f overlaps the advanced section starting at %.2f", control.name, hit.Y+hit.Height, advanced.Y)
					}
				}
			},
		},
		{
			name:      "Mosh advanced open",
			configure: func(editor *hostEditor) { editor.terminal = terminalMosh; editor.advancedOpen = true },
		},
		{
			name:      "ET advanced open",
			configure: func(editor *hostEditor) { editor.terminal = terminalET; editor.advancedOpen = true },
		},
		{
			name:      "Telnet advanced open",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolTelnet); editor.advancedOpen = true },
			check: func(t *testing.T, state *State, driver *app.Driver) {
				interval := layoutComboboxIn(t, driver, state.editor.form.idleBody.interval.Rect())
				requireNoOverlap(t, "idle keepalive", interval, layoutHit(t, driver, hitDialogLoginExpectHeader), "login expect header")
			},
		},
		{
			name:      "Serial advanced open",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolSerial); editor.advancedOpen = true },
			check: func(t *testing.T, state *State, driver *app.Driver) {
				interval := layoutComboboxIn(t, driver, state.editor.form.idleBody.interval.Rect())
				requireNoOverlap(t, "idle keepalive", interval, layoutHit(t, driver, hitDialogLoginExpectHeader), "login expect header")
			},
		},
		{
			name:      "ADB",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolADB) },
		},
		{
			name:      "Web",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolWeb) },
		},
		{
			name:      "WSL advanced open",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolWSL); editor.advancedOpen = true },
			check: func(t *testing.T, state *State, driver *app.Driver) {
				advanced := state.editor.form.body.advanced.Rect()
				if got, want := advanced.Height, float32(advancedHeaderHeight+2*hostFormRowHeight+3*(dialogCheckHeight+12)); !hostFormLayoutNear(got, want) {
					t.Fatalf("WSL advanced height %.1f, want %.1f", got, want)
				}
				controls := []struct {
					name string
					id   gfx.ID
				}{
					{"WSL directory", hitDialogStartupDirectory},
					{"WSL command", hitDialogStartupCommand},
					{"WSL graphics", hitDialogWSLGraphics},
					{"WSL no history", hitDialogNoHistory},
					{"WSL auto record", hitDialogAutoRecord},
				}
				var rects []gfx.Rect
				for _, control := range controls {
					hit := layoutHit(t, driver, control.id)
					requireHitInside(t, control.name, hit, advanced)
					for index, prev := range rects {
						requireNoOverlap(t, control.name, hit, prev, controls[index].name)
					}
					rects = append(rects, hit)
				}
			},
		},
		{
			name:      "VNC desktop rows",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolVNC) },
		},
		{
			name:      "RDP desktop rows",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolRDP) },
		},
		{
			name:      "SPICE desktop rows",
			configure: func(editor *hostEditor) { editor.setProtocol(protocolSPICE) },
			check: func(t *testing.T, state *State, driver *app.Driver) {
				section := state.editor.form.body.vncRows.Rect()
				requireHitInside(t, "SPICE TLS", layoutHit(t, driver, hitDialogSpiceTLS), section)
			},
		},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.animationsOff = true
			if scenario.configure != nil {
				scenario.configure(&state.editor)
			}
			// 使用非 split 的高视口：split 表单固定 510px 滚动视口会裁剪超出部分的 painted hit，
			// 而这里检查的是完整表单行的几何与命中框关系。
			driver := modalEventDriverSize(t, state, hostSplitMinViewport-1, 6000)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			verifyHostFormLayout(t, state, driver)
			if scenario.check != nil {
				scenario.check(t, state, driver)
			}
		})
	}
}

// 点击 SSH 算法选择在 Default 与 Custom 之间切换时，新值在当前帧的行
// 布局完成后写入；下一帧根据自定义算法字段和选择器展开或收缩 Advanced
// 区块，且不与下方行重叠。
func TestHostFormAlgorithmChoiceSwitchesCustomRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.animationsOff = true
	state.editor.advancedOpen = true
	driver := modalEventDriverSize(t, state, hostSplitMinViewport-1, 6000)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	verifyHostFormLayout(t, state, driver)
	closedHeight := state.editor.form.body.advanced.Rect().Height
	if layoutHasHit(driver, hitDialogAlgorithms) {
		t.Fatal("the default algorithm mode painted the custom algorithm field")
	}

	custom := layoutRadioByLabel(t, driver, state.messages.Tools.AlgoCustom)
	if err := driver.Click(custom.Bounds.X+custom.Bounds.Width/2, custom.Bounds.Y+custom.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.editor.algoMode != algoCustom {
		t.Fatalf("algorithm mode = %v, want custom after clicking the custom option", state.editor.algoMode)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	verifyHostFormLayout(t, state, driver)
	if !state.editor.form.algoBody.custom.Valid() {
		t.Fatal("the custom algorithm field row was not laid out after choosing custom")
	}
	customField := layoutHit(t, driver, hitDialogAlgorithms)
	if customField.Height <= 0 || !state.editor.form.body.algo.Valid() || state.editor.form.body.algo.Rect().Height <= 0 {
		t.Fatalf("custom algorithm field %v or choice %v is not laid out", customField, state.editor.form.body.algo.Rect())
	}
	requireNoOverlap(t, "custom algorithm field", customField, layoutHit(t, driver, hitDialogLoginCommand), "login command")
	openedHeight := state.editor.form.body.advanced.Rect().Height
	wantDelta := float32(hostFormRowHeight) + state.editor.form.algoPicker.height()
	if !hostFormLayoutNear(openedHeight-closedHeight, wantDelta) {
		t.Fatalf("advanced grew by %.1f for custom algorithms, want %.1f", openedHeight-closedHeight, wantDelta)
	}

	def := layoutRadioByLabel(t, driver, state.messages.Tools.AlgoDefault)
	if err := driver.Click(def.Bounds.X+def.Bounds.Width/2, def.Bounds.Y+def.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.editor.algoMode != algoDefault {
		t.Fatalf("algorithm mode = %v, want default after clicking the default option", state.editor.algoMode)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	verifyHostFormLayout(t, state, driver)
	if layoutHasHit(driver, hitDialogAlgorithms) || state.editor.form.algoBody.custom.Valid() {
		t.Fatal("the custom algorithm field stayed laid out after choosing default")
	}
	if got := state.editor.form.body.advanced.Rect().Height; !hostFormLayoutNear(got, closedHeight) {
		t.Fatalf("advanced height returned to %.1f, want %.1f", got, closedHeight)
	}
}

// 在普通短窗口（触发滚动条）中，SSH 展开高级选项与空闲保活并展开多条
// 登录脚本规则时，滚到底部后“添加规则”按钮必须完整落在表单 viewport 内，
// 滚动前后空闲保活行都严格位于登录脚本标题上方。
func TestHostFormLayoutScrollsLoginExpectAddButtonIntoShortViewport(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.animationsOff = true
	editor := &state.editor
	editor.advancedOpen = true
	editor.idleKeepAlive = idleKeepAliveFiveMinutes
	editor.loginExpectOpen = true
	editor.loginExpect = loginExpectRules(4)

	driver := modalEventDriverSize(t, state, 1000, 560)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	form := &state.editor.form
	if form.maxOffset <= 0 {
		t.Fatalf("短窗口没有产生滚动区域：maxOffset=%.2f", form.maxOffset)
	}

	requireIdleAboveLoginHeader := func(stage string) {
		t.Helper()
		idleRow := form.idleBody.input.Rect()
		login := form.body.loginExpect.Rect()
		header := gfx.Rect{X: login.X, Y: login.Y + advancedHeaderGap, Width: login.Width, Height: 32}
		requireNoOverlap(t, stage+"空闲保活输入行", idleRow, header, "登录脚本标题")
		if idleRow.Y+idleRow.Height > header.Y+0.01 {
			t.Fatalf("%s空闲保活输入行底部 %.2f 越过登录脚本标题顶部 %.2f", stage, idleRow.Y+idleRow.Height, header.Y)
		}
	}
	requireIdleAboveLoginHeader("滚动前")

	// 通过真实滚轮事件滚动到表单底部。
	for attempt := 0; attempt < 20 && form.maxOffset-form.offset > 0.5; attempt++ {
		viewport := form.viewport
		if viewport.Width <= 0 || viewport.Height <= 0 {
			t.Fatalf("主机表单 viewport 未布局：%v", viewport)
		}
		if err := driver.Scroll(gfx.ScrollEvent{
			X: viewport.X + 20, Y: viewport.Y + 20, DeltaY: 100000, Precise: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	if form.maxOffset-form.offset > 0.5 {
		t.Fatalf("未能滚动到底部：offset=%.2f maxOffset=%.2f", form.offset, form.maxOffset)
	}

	viewport := form.viewport
	add := layoutHit(t, driver, hitDialogLoginExpectAdd)
	if add.X < viewport.X-0.01 || add.X+add.Width > viewport.X+viewport.Width+0.01 ||
		add.Y < viewport.Y-0.01 || add.Y+add.Height > viewport.Y+viewport.Height+0.01 {
		t.Fatalf("滚动到底部后添加规则按钮 %v 未完整落在 viewport %v 内", add, viewport)
	}

	// 滚动后按布局几何再次确认空闲保活与登录脚本标题不重叠。
	requireIdleAboveLoginHeader("滚动后")
}
