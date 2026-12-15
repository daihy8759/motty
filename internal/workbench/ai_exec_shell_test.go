package workbench

import (
	"errors"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
)

func (*fakeShell) Kind() shellkind.Kind { return shellkind.POSIX }

// kindShell is a shell that says which family it is, as real shells do.
type kindShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (shell kindShell) Kind() shellkind.Kind { return shell.kind }

type refuseWriteShell struct{ *fakeShell }

func (refuseWriteShell) Write([]byte) bool { return false }

type aiExecOutcome struct {
	result gate.ExecResult
	err    error
}

func awaitAIExec(t *testing.T, state *State, exec *aiExec, timeout time.Duration, cancel <-chan struct{}) (gate.ExecResult, error) {
	t.Helper()
	done := make(chan aiExecOutcome, 1)
	go func() {
		result, err := state.aiExecWait(exec, timeout, cancel)
		done <- aiExecOutcome{result: result, err: err}
	}()
	var outcome aiExecOutcome
	pumpUntil(t, state, "the assistant command to finish", func() bool {
		select {
		case outcome = <-done:
			return true
		default:
			return false
		}
	})
	return outcome.result, outcome.err
}

// zshEchoShell answers the way an interactive zsh does: it redraws the typed
// wrapper with bracketed-paste toggles and a backspaced brace, prefixes the
// continuation line with its secondary prompt, then prints the completion
// marker itself.
func zshEchoShell(shell *fakeShell) {
	shell.onWrite = func(p []byte) {
		lines := strings.Split(strings.TrimRight(string(p), "\n"), "\n")
		var echo strings.Builder
		for i, line := range lines {
			if i == 0 {
				echo.WriteString("{\b")
			} else {
				echo.WriteString("\r\x1b[0m\x1b[27m\x1b[24m\x1b[Jcursh> \x1b[K\x1b[?2004h")
				if i == len(lines)-1 {
					echo.WriteString("}\b")
				}
			}
			echo.WriteString(strings.TrimSpace(line))
			echo.WriteString("\x1b[?2004l\r\r\n")
		}
		nonce := ""
		fields := strings.Fields(lines[len(lines)-1])
		for i, field := range fields {
			if field == "GOPAI_" && i+1 < len(fields) {
				nonce = fields[i+1]
			}
		}
		shell.say(echo.String() + "out\r\n\r\nGOPAI_" + nonce + "0\r\nPROMPT% ")
	}
}

type integratedShell struct {
	*fakeShell
	integrated bool
}

func (shell integratedShell) Integrated() bool { return shell.integrated }

// nestedExecWorld is an integrated terminal that has handed the session to an
// interactive child shell, as "sudo -s" does: the parent reported the command
// start, the child drew its own prompt, and no marker follows (#2152).
type nestedExecWorld struct {
	state *State
	shell *fakeShell
	term  *terminal
	now   time.Duration
}

func newNestedExecWorld(t *testing.T) *nestedExecWorld {
	t.Helper()
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	w := &nestedExecWorld{state: state, shell: shell, term: state.sessions[0].term, now: time.Second}
	state.options.Now = func() time.Duration { return w.now }
	session := &state.sessions[0]
	w.term.integrated = true
	w.term.folderIntegrationSeen = true
	w.term.commandReporting = true
	w.term.promptStarted = true
	w.term.promptReady = true
	shell.say("sudo -s\r\n" + folderSyncMarker(session, "C") + "root@AT:/home/fsec# ")
	state.Wake()
	return w
}

func (w *nestedExecWorld) tick(d time.Duration) { w.now += d }

// integratedExecWorld is an integrated shell with real OSC 133 A/B/C/D
// markers, a controllable monotonic clock, and an arbitrary prompt shape.
type integratedExecWorld struct {
	state  *State
	shell  *fakeShell
	term   *terminal
	prompt string
	now    time.Duration
}

func newIntegratedExecWorld(t *testing.T, prompt string) *integratedExecWorld {
	t.Helper()
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	w := &integratedExecWorld{state: state, shell: shell, term: state.sessions[0].term, prompt: prompt, now: time.Second}
	state.options.Now = func() time.Duration { return w.now }
	session := &state.sessions[0]
	w.term.integrated = true
	w.term.commandReporting = true
	w.term.folderIntegrationSeen = true
	w.term.promptStarted = false
	w.term.promptReady = false
	w.term.promptDirty = false
	w.term.submittedLines = 0
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + prompt + folderSyncMarker(session, "B"))
	state.Wake()
	if !w.term.promptIdle() {
		t.Fatalf("fixture did not reach promptIdle: ready=%v started=%v dirty=%v sub=%d", w.term.promptReady, w.term.promptStarted, w.term.promptDirty, w.term.submittedLines)
	}
	return w
}

func (w *integratedExecWorld) tick(d time.Duration) { w.now += d }

func (w *integratedExecWorld) finishToPrompt() {
	session := &w.state.sessions[0]
	w.shell.say("\x1b]133;D;0;motty=" + w.term.folderToken + "\x07" +
		folderSyncMarker(session, "A") + w.prompt + folderSyncMarker(session, "B"))
	w.state.Wake()
}

func TestAssistantExecLeavesItsPromptReadyAfterTheWrapper(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = false
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = true

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil || !exec.sent {
		t.Fatalf("beginExec = %v, %v; want a sent command", exec, err)
	}
	token := term.folderToken
	term.screen.Write([]byte("\x1b]133;C;motty=" + token + "\x07" +
		"\x1b]133;D;0;motty=" + token + "\x07" +
		"\x1b]133;A;motty=" + token + "\x07$ \x1b]133;B;motty=" + token + "\x07"))

	if term.submittedLines != 0 {
		t.Fatalf("the one wrapper left %d submitted lines pending", term.submittedLines)
	}
	if !term.promptReady || !term.promptIdle() {
		t.Fatalf("the returned prompt is not ready: started=%v ready=%v reporting=%v inputLine=%v",
			term.promptStarted, term.promptReady, term.commandReporting, term.inputLine)
	}
}

func TestAssistantExecStillRefusesUnsafeIntegratedPrompt(t *testing.T) {
	tests := []struct {
		name string
		act  func(t *testing.T, w *integratedExecWorld)
	}{
		{
			name: "typed-text",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.shell.say("rm -rf")
				w.state.Wake()
			},
		},
		{
			name: "cursor-moved-home",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.shell.say("rm -rf\x1b[6D")
				w.state.Wake()
			},
		},
		{
			name: "unechoed-slow-link",
			act: func(t *testing.T, w *integratedExecWorld) {
				_, rows := w.term.screen.Size()
				w.shell.say(strings.Repeat("line\r\n", rows+10))
				w.finishToPrompt()
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.term.screen.Scroll(5)
				if w.term.screen.ViewOffset() == 0 {
					t.Fatal("failed to scroll into scrollback")
				}
			},
		},
		{
			name: "unechoed-behind-title-update",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				// Unrelated output arrives before the delayed echo.
				w.shell.say("\x1b]0;user@host: ~\x07")
				w.state.Wake()
				if !w.term.execInputPending {
					t.Fatal("a title update acknowledged unechoed typing")
				}
			},
		},
		{
			name: "unechoed-behind-prompt-redraw",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				// A resize redraw repeats the prompt end without a new prompt.
				w.shell.say(folderSyncMarker(&w.state.sessions[0], "B"))
				w.state.Wake()
				if !w.term.execInputPending {
					t.Fatal("a bare prompt redraw acknowledged unechoed typing")
				}
			},
		},
		{
			name: "ctrl-l-with-an-edited-line",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("rm -rf"))
				w.shell.say("rm -rf")
				w.state.Wake()
				w.state.typed(session, []byte{12})
				w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B") + "rm -rf")
				w.state.Wake()
			},
		},
		{
			name: "running-program",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sleep 10\r"))
				w.shell.say("sleep 10\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
			},
		},
		{
			name: "queued-read-typeahead",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sleep 1\r"))
				w.shell.say("sleep 1\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
				// Typed ahead while sleep runs: the shell reads it as soon as
				// its next prompt is drawn and starts it.
				w.state.typed(session, []byte("read answer\r"))
				w.finishToPrompt()
				w.shell.say("read answer\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
			},
		},
		{
			name: "typeahead-after-prompt",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sudo id\r"))
				w.shell.say("sudo id\r\n" + folderSyncMarker(session, "C") + "[sudo] password: ")
				w.state.Wake()
				w.state.typed(session, []byte("secret\r"))
				w.finishToPrompt()
				// A line submitted at the prompt the earlier one left counted
				// has not been answered by the shell yet.
				w.state.typed(session, []byte("read answer\r"))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newIntegratedExecWorld(t, "❯ ")
			tc.act(t, w)
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)
			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("beginExec = %v, %v; want queued", exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if got := w.shell.typed(); got != typedBefore {
				t.Fatalf("command was sent despite %s: %q", tc.name, got)
			}
		})
	}
}
