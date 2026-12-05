package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/tools"
	"motty/internal/localshell"
)

func TestAssistantExecAfterClearingALocalZshRightPrompt(t *testing.T) {
	skipWithoutUnixShell(t)
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("needs zsh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("PROMPT='❯ '\nRPROMPT='right-prompt'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	session := state.openLocalTerminalWith(localshell.Choice{Name: "zsh", Path: zsh})
	closeShells(t, state)
	waitUntil(t, state, "zsh's primary prompt and right prompt", func() bool {
		_, row, ok := session.term.screen.LiveCursorRow()
		return session.term.promptIdle() && ok && strings.HasSuffix(row, "right-prompt")
	})
	if !state.typed(session, []byte{12}) {
		t.Fatal("the shell did not accept Ctrl-L")
	}
	command, err := state.beginExec(tools.TerminalExecArgs{Command: "printf 'assistant-output\\n'"})
	if err != nil {
		t.Fatal(err)
	}
	if command.sent {
		t.Fatal("the command was sent before zsh confirmed the redraw")
	}
	result, err := awaitAIExec(t, state, command, 5*time.Second, nil)
	if err != nil || result.ExitCode != 0 || result.Output != "assistant-output" {
		t.Fatalf("terminal_exec after Ctrl-L = %+v, %v", result, err)
	}
}
