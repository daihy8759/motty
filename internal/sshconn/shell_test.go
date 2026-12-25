package sshconn

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/buildinfo"
	"motty/internal/termsize"
)

// connect dials a test server and waits for the connection to be usable.
func connect(t *testing.T, server *testServer) *harness {
	t.Helper()
	h := dial(t, server, nil)
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	return h
}

// shellOutput collects a shell's output until want is present or time runs out.
type shellWatcher struct {
	t       *testing.T
	shell   *Shell
	wakes   chan struct{}
	buffer  []byte
	scratch []byte
}

func openShell(t *testing.T, h *harness, cols, rows int) *shellWatcher {
	t.Helper()
	return openShellWith(t, h, ShellConfig{Cols: cols, Rows: rows})
}

func openShellWith(t *testing.T, h *harness, config ShellConfig) *shellWatcher {
	t.Helper()
	watcher := &shellWatcher{t: t, wakes: make(chan struct{}, 1)}
	config.Notify = func() {
		select {
		case watcher.wakes <- struct{}{}:
		default:
		}
	}
	shell, err := h.conn.OpenShell(config)
	if err != nil {
		t.Fatal(err)
	}
	watcher.shell = shell
	t.Cleanup(shell.Close)
	return watcher
}

func (w *shellWatcher) until(description string, ready func(output string) bool) string {
	w.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		w.buffer = w.shell.Drain(w.buffer)
		if ready(string(w.buffer)) {
			return string(w.buffer)
		}
		select {
		case <-w.wakes:
		case <-deadline:
			w.t.Fatalf("timed out waiting for %s; output so far %q", description, w.buffer)
		}
	}
}

func (w *shellWatcher) waitDone() {
	w.t.Helper()
	select {
	case <-w.shell.Done():
	case <-time.After(10 * time.Second):
		w.t.Fatal("the shell did not end")
	}
}

// echoShell greets, then echoes input in upper case until it reads "exit\r".
func echoShell(shell *fakeShell) {
	shell.Channel.Write([]byte("welcome\r\n$ "))
	buffer := make([]byte, 256)
	for {
		n, err := shell.Channel.Read(buffer)
		if err != nil {
			return
		}
		text := string(buffer[:n])
		if strings.Contains(text, "exit\r") {
			shell.exit(0)
			return
		}
		shell.Channel.Write([]byte(strings.ToUpper(text)))
	}
}

func passwordServer(t *testing.T, shell func(*fakeShell)) *testServer {
	return startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = shell
	})
}

// A restricted gateway ends the connection when it is asked for a second
// channel, so neither the system probe nor the shell-integration probe may
// run on one.
func TestARestrictedGatewayIsAskedForNoChannelBeyondItsShell(t *testing.T) {
	for _, banner := range []string{"SSH-2.0-BHostSSH_7.0", "SSH-2.0-SSHD_0.7.6"} {
		t.Run(banner, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.version = banner
				server.oneChannel = true
				server.shell = echoShell
			})
			h := connect(t, server)
			w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
			w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
			if system := h.conn.Status().System; system != SystemUnknown {
				t.Fatalf("the gateway was probed for its system anyway: %v", system)
			}
			if !w.shell.Write([]byte("exit\r")) {
				t.Fatal("writing to the shell failed")
			}
			w.waitDone()
		})
	}
}

// A gateway with a menu of its own may end the connection on an env request it
// does not implement, before the shell starts. An unrecognized banner must be
// sent only the pty and shell requests that Xshell and ssh send.
func TestAGatewayThatRejectsLocaleRequestsStillStartsAShell(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-Erlang"
		server.envFatal = true
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("the gateway was sent LANG=%q", locale)
	}
	if value, ok := env["COLORTERM"]; ok {
		t.Fatalf("the gateway was sent COLORTERM=%q", value)
	}
	if value, ok := env["TERM_PROGRAM"]; ok {
		t.Fatalf("the gateway was sent TERM_PROGRAM=%q", value)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

// A gateway may advertise an OpenSSH banner and still permit only an
// interactive login. The probe that makes it end the connection is then the
// only sign that the probes were what it refused, and the connection must say
// so: the host can only be reached again without them.
func TestAGatewayThatLooksLikeOpenSSHIsRecognizedByItsProbeRefusal(t *testing.T) {
	for _, test := range []struct {
		name      string
		banner    string
		integrate bool
		envFatal  bool
	}{
		{name: "shell probe", banner: ubuntuBanner},
		{name: "shell integration", banner: ubuntuBanner, integrate: true},
		{name: "locale", banner: ubuntuBanner, integrate: true, envFatal: true},
		{name: "generic OpenSSH locale", banner: "SSH-2.0-OpenSSH_8.9p1", integrate: true, envFatal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.version = test.banner
				server.execFatal = true
				server.envFatal = test.envFatal
				server.shell = echoShell
			})
			h := connect(t, server)
			shell, err := h.conn.OpenShell(ShellConfig{Cols: 80, Rows: 24, IntegrateShell: test.integrate, IntegrationToken: "integration"})
			if test.envFatal {
				if err == nil {
					shell.Close()
					t.Fatal("a gateway that ends the transport on a locale request started a shell")
				}
			} else {
				if err != nil {
					t.Fatalf("the gateway's shell did not start: %v", err)
				}
				if test.integrate {
					if _, err := h.conn.UploadIntegration(context.Background(), "/bin/bash", "integration", ""); err == nil {
						t.Fatal("a gateway that ends the transport started shell integration")
					}
				} else {
					h.conn.ProbeShell(context.Background())
				}
				shell.Close()
			}
			status := h.phase(PhaseClosed)
			if !status.ProbeRefused {
				t.Fatalf("the refused probe was not reported: %+v", status)
			}
			if !errors.Is(status.Err, ErrDisconnected) {
				t.Fatalf("close error = %v, want a disconnect", status.Err)
			}

			retry := dial(t, server, func(config *Config) { config.InteractiveOnly = status.ProbeRefused })
			retry.phase(PhaseHostKeyPrompt)
			retry.conn.TrustHostKey(false)
			retry.phase(PhasePasswordPrompt)
			retry.conn.SubmitPassword("secret")
			retry.phase(PhaseConnected)
			watcher := openShellWith(t, retry, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
			watcher.until("the gateway's greeting after retry", func(output string) bool {
				return strings.Contains(output, "welcome\r\n$ ")
			})
			_, _, _, env, _ := fakeShellState(server)
			if locale, ok := env["LANG"]; ok {
				t.Fatalf("the interactive-only retry sent LANG=%q", locale)
			}
		})
	}
}

func TestAUserCommandDisconnectDoesNotDisableProbes(t *testing.T) {
	for _, test := range []struct {
		name      string
		refuseEnv bool
	}{
		{name: "accepted locale"},
		{name: "refused locale", refuseEnv: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.version = ubuntuBanner
				server.execFatal = true
				server.refuseEnv = test.refuseEnv
				server.shell = echoShell
			})
			h := connect(t, server)
			shell, err := h.conn.OpenShell(ShellConfig{Cols: 80, Rows: 24, Command: "custom-login", IntegrateShell: true})
			if err == nil {
				shell.Close()
				t.Fatal("a gateway that ends the transport started a command")
			}
			status := h.phase(PhaseClosed)
			if status.ProbeRefused {
				t.Fatalf("a user command was mistaken for an optional probe: %+v", status)
			}
			if !errors.Is(status.Err, ErrDisconnected) {
				t.Fatalf("close error = %v, want a disconnect", status.Err)
			}
		})
	}
}

// A host confined to the interactive session is sent the pty and shell requests
// only, as Xshell and ssh are, even when its banner names an implementation the
// probes usually trust.
func TestAnInteractiveOnlyHostGetsOnlyPtyAndShell(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.execFatal = true
		server.shell = echoShell
	})
	h := dial(t, server, func(config *Config) { config.InteractiveOnly = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	if system := h.conn.Status().System; system != SystemUnknown {
		t.Fatalf("an interactive-only host was probed for its system: %v", system)
	}
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true, IntegrationToken: "integration"})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("an interactive-only host was sent LANG=%q", locale)
	}
	if value, ok := env["COLORTERM"]; ok {
		t.Fatalf("an interactive-only host was sent COLORTERM=%q", value)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

func TestInteractiveOnlyCanRequestUTF8Locale(t *testing.T) {
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LANG", "en_US.UTF-8")
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.execFatal = true
		server.shell = echoShell
	})
	harness := dial(t, server, func(config *Config) {
		config.InteractiveOnly = true
		config.SendLocale = true
	})
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.TrustHostKey(false)
	harness.phase(PhasePasswordPrompt)
	harness.conn.SubmitPassword("secret")
	harness.phase(PhaseConnected)
	shell := openShellWith(t, harness, ShellConfig{Cols: 80, Rows: 24, IntegrateShell: true})
	shell.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	_, _, _, env, _ := fakeShellState(server)
	if !strings.Contains(strings.ToLower(env["LANG"]), "utf") {
		t.Fatalf("LANG = %q, want UTF-8", env["LANG"])
	}
}

// A connection that carries one service of its own — a file transport, say —
// sends no system probe beside it: where a server allows only the session the
// connection is for, a probe could take its place.
func TestANoProbesConnectionIsNotProbedForItsSystem(t *testing.T) {
	probed := make(chan struct{}, 1)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_8.9p1"
		server.execChannel = func(ssh.Channel) { probed <- struct{}{} }
	})
	h := dial(t, server, func(config *Config) { config.NoProbes = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	select {
	case <-probed:
		t.Fatal("a no-probes connection was sent a system probe")
	case <-time.After(200 * time.Millisecond):
	}
	if system := h.conn.Status().System; system != SystemUnknown {
		t.Fatalf("a no-probes connection was probed for its system: %v", system)
	}
}

func TestShellRunsOnAPtyAndCarriesDataBothWays(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShell(t, h, 80, 24)

	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome\r\n$ ") })
	term, cols, rows, env, _ := fakeShellState(server)
	if term != "xterm-256color" || cols != 80 || rows != 24 {
		t.Errorf("pty = %q %dx%d, want xterm-256color 80x24", term, cols, rows)
	}
	if !strings.Contains(strings.ToLower(env["LANG"]), "utf") {
		t.Errorf("LANG = %q, want a UTF-8 locale", env["LANG"])
	}
	if env["COLORTERM"] != "truecolor" {
		t.Errorf("COLORTERM = %q, want truecolor", env["COLORTERM"])
	}
	if env["TERM_PROGRAM"] != buildinfo.TerminalProgram || env["TERM_PROGRAM_VERSION"] != buildinfo.Version {
		t.Errorf("TERM_PROGRAM = %q %q, want %q %q",
			env["TERM_PROGRAM"], env["TERM_PROGRAM_VERSION"], buildinfo.TerminalProgram, buildinfo.Version)
	}

	if !w.shell.Write([]byte("ls\r")) {
		t.Fatal("Write refused")
	}
	w.until("the echo", func(output string) bool { return strings.HasSuffix(output, "LS\r") })

	w.shell.Resize(termsize.Size{Cols: 132, Rows: 43, PixelWidth: 1320, PixelHeight: 731})
	w.shell.Resize(termsize.Size{Cols: 100, Rows: 30, PixelWidth: 1000, PixelHeight: 510}) // queued behind the first: only the last needs to arrive
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, _, _, _, resizes := fakeShellState(server)
		if len(resizes) > 0 && resizes[len(resizes)-1] == [4]int{100, 30, 1000, 510} {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window changes = %v, want ending in 100x30 cells and 1000x510 pixels", resizes)
		}
		time.Sleep(5 * time.Millisecond)
	}

	w.shell.Write([]byte("exit\r"))
	w.waitDone()
	if err := w.shell.Err(); err != nil {
		t.Errorf("clean exit reported %v", err)
	}
	if w.shell.Write([]byte("x")) {
		t.Error("Write succeeded after the shell ended")
	}
}

// A host with a remote charset keeps the server's own locale, but the color
// depth belongs to this terminal, not to the charset: COLORTERM still reaches
// the shell.
func TestARemoteCharsetHostStillGetsTheColorDepth(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 80, Rows: 24, SkipUTF8Locale: true})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	_, _, _, env, _ := fakeShellState(server)
	if locale, ok := env["LANG"]; ok {
		t.Fatalf("a remote-charset host was sent LANG=%q", locale)
	}
	if env["COLORTERM"] != "truecolor" {
		t.Fatalf("COLORTERM = %q, want truecolor", env["COLORTERM"])
	}
	if env["TERM_PROGRAM"] != buildinfo.TerminalProgram {
		t.Fatalf("TERM_PROGRAM = %q, want %q", env["TERM_PROGRAM"], buildinfo.TerminalProgram)
	}
	if !w.shell.Write([]byte("exit\r")) {
		t.Fatal("writing to the shell failed")
	}
	w.waitDone()
}

func TestCommandShellUsesItsOwnPTYAndCarriesInteractiveInput(t *testing.T) {
	const command = "docker exec -it 0f1e2d3c4b5a /bin/sh"
	seen := make(chan string, 1)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		// A Windows banner keeps the system probe away from this test.
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
	})
	server.command = func(got string, channel ssh.Channel) {
		seen <- got
		_, _ = channel.Write([]byte("inside$ "))
		buffer := make([]byte, 64)
		n, _ := channel.Read(buffer)
		_, _ = channel.Write(buffer[:n])
		_ = channel.Close()
	}
	h := connect(t, server)
	w := openShellWith(t, h, ShellConfig{Cols: 92, Rows: 30, Command: command})
	w.until("container prompt", func(output string) bool { return strings.Contains(output, "inside$ ") })
	if got := <-seen; got != command {
		t.Fatalf("executed %q, want %q", got, command)
	}
	term, cols, rows, env, _ := fakeShellState(server)
	if term != "xterm-256color" || cols != 92 || rows != 30 || !strings.Contains(strings.ToLower(env["LANG"]), "utf") {
		t.Fatalf("PTY=%s %dx%d environment=%v", term, cols, rows, env)
	}
	if !w.shell.Write([]byte("echo ok\r")) {
		t.Fatal("command PTY rejected input")
	}
	w.until("interactive echo", func(output string) bool { return strings.Contains(output, "echo ok\r") })
}

// A server whose terminals erase with Control+H by default, AIX for one, echoes
// Backspace as ^? unless the pty request says which byte erases.
func TestPtyRequestNamesTheByteBackspaceSends(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_for_Windows_9.5"
		server.shell = echoShell
	})
	w := openShell(t, connect(t, server), 80, 24)
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if erase := ptyErase(server); erase != 0x7f {
		t.Fatalf("pty erase = %#x, want the DEL that Backspace sends", erase)
	}
}

// A host whose Backspace key sends Ctrl+H asks for that byte as the pty's erase
// character too, so the server's line editor and the key agree.
func TestPtyRequestNamesTheEraseByteAHostChose(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
	})
	w := openShellWith(t, connect(t, server), ShellConfig{Cols: 80, Rows: 24, Erase: 0x08})
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if erase := ptyErase(server); erase != 0x08 {
		t.Fatalf("pty erase = %#x, want the Ctrl+H the host chose", erase)
	}
}

// ptyMode reads the value of opcode from the server's most recent pty-req.
func ptyMode(server *testServer, opcode uint8) (uint32, bool) {
	server.mu.Lock()
	shell := server.lastShell
	server.mu.Unlock()
	shell.mu.Lock()
	modes := []byte(shell.modes)
	shell.mu.Unlock()
	for ; len(modes) >= 5 && modes[0] != 0; modes = modes[5:] {
		if modes[0] == opcode {
			return binary.BigEndian.Uint32(modes[1:5]), true
		}
	}
	return 0, false
}

// ptyErase reads the erase character the pty request named for the server's
// shell session.
func ptyErase(server *testServer) uint32 {
	erase, _ := ptyMode(server, ssh.VERASE)
	return erase
}

// Default SSH shells request RFC 8160 IUTF8 so canonical-mode line editing
// erases multibyte UTF-8 characters atomically; hosts with SkipUTF8Locale
// omit it.
func TestPtyRequestEnablesIUTF8ByDefaultAndSkipsForLegacyCharset(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
	})
	w := openShell(t, connect(t, server), 80, 24)
	w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if value, ok := ptyMode(server, ttyOpIUTF8); !ok || value != 1 {
		t.Fatalf("default SSH shell pty IUTF8 = (%d, %v), want (1, true)", value, ok)
	}

	legacy := openShellWith(t, connect(t, server), ShellConfig{Cols: 80, Rows: 24, SkipUTF8Locale: true})
	legacy.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	if value, ok := ptyMode(server, ttyOpIUTF8); ok {
		t.Fatalf("SkipUTF8Locale shell should not send IUTF8, got (%d, true)", value)
	}
}

func TestOpenShellLangLocale(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.version = "SSH-2.0-OpenSSH_9.0"
		server.password = "secret"
		server.shell = echoShell
		// A standard OpenSSH server answers the system probe; refusing it
		// would mark command sessions refused and drop the env request.
		server.exec = func(string) (string, uint32) { return "kernel=Linux\n", 0 }
	})

	t.Run("omits LANG without local UTF-8 locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "")
		w := openShell(t, connect(t, server), 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if value, ok := env["LANG"]; ok {
			t.Fatalf("OpenShell sent LANG=%q without a local UTF-8 locale; want omitted so server keeps its default locale", value)
		}
	})

	t.Run("forwards local UTF-8 locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "zh_CN.UTF-8")
		w := openShell(t, connect(t, server), 80, 24)
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if got := env["LANG"]; got != "zh_CN.UTF-8" {
			t.Fatalf("OpenShell sent LANG=%q, want zh_CN.UTF-8", got)
		}
	})

	t.Run("SetEnv overrides LANG", func(t *testing.T) {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_CTYPE", "")
		t.Setenv("LANG", "en_US.UTF-8")
		w := openShellWith(t, connect(t, server), ShellConfig{
			Cols:   80,
			Rows:   24,
			SetEnv: map[string]string{"LANG": "zh_CN.UTF-8"},
		})
		w.until("the greeting", func(output string) bool { return strings.Contains(output, "welcome") })
		_, _, _, env, _ := fakeShellState(server)
		if got := env["LANG"]; got != "zh_CN.UTF-8" {
			t.Fatalf("OpenShell sent LANG=%q, want zh_CN.UTF-8 from SetEnv", got)
		}
	})
}

// fakeShellState reads the single shell session the server is running.
func fakeShellState(server *testServer) (term string, cols, rows int, env map[string]string, resizes [][4]int) {
	server.mu.Lock()
	shell := server.lastShell
	server.mu.Unlock()
	if shell == nil {
		return "", 0, 0, nil, nil
	}
	return shell.state()
}

type dispatchProbe struct {
	wrote chan struct{}
	done  chan struct{}
}

func (probe *dispatchProbe) Write(p []byte) (int, error) {
	probe.wrote <- struct{}{}
	return len(p), nil
}

func (probe *dispatchProbe) Close() error {
	close(probe.done)
	return nil
}

var _ = io.EOF
