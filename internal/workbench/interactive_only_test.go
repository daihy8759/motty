package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
)

// A server that refuses a probe while the connection stays up confines the
// host as soon as the refusal is reported, not only when the transport later
// closes, and says so once on the screen.
func TestALiveProbeRefusalConfinesTheHostAtOnce(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.Method = "password"
		status.ServerVersion = "SSH-2.0-OpenSSH_9.6p1"
	})
	state.Wake()
	if state.hosts[0].InteractiveOnly {
		t.Fatal("the host was confined before the server refused a probe")
	}
	connection.set(func(status *sshconn.Status) { status.ProbeRefused = true })
	state.Wake()
	if !state.hosts[0].InteractiveOnly || !state.sessions[0].host.InteractiveOnly {
		t.Fatal("the refusal while connected did not confine the host")
	}
	screen := state.sessions[0].term.screen.Text()
	if !strings.Contains(screen, state.messages.ConnProbeRefused) {
		t.Fatalf("the user was not told why the host was confined: %q", screen)
	}
	if strings.Count(screen, state.messages.ConnProbeRefused) != 1 {
		t.Fatalf("the notice was written more than once: %q", screen)
	}
	again := New(state.options)
	defer again.Close()
	if len(again.hosts) == 0 || !again.hosts[0].InteractiveOnly {
		t.Fatal("the confinement was not saved")
	}
}

// A host kept to its interactive session is off until the user or a refusing
// server turns it on, and the choice survives a restart: a gateway that permits
// only an interactive login must not be asked for probes again.
func TestInteractiveOnlyIsOffUntilSwitchedOnAndSurvivesARestart(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	state.editor.label.Insert("Gateway")
	state.editor.address.Insert("gateway.example.com")
	state.Click(hitDialogSubmit)
	find := func(s *State) Host {
		for _, host := range s.hosts {
			if host.Label == "Gateway" {
				return host
			}
		}
		t.Fatal("host missing")
		return Host{}
	}
	if find(state).InteractiveOnly {
		t.Fatal("a new host was confined to its interactive session")
	}

	state.selectedHostID = find(state).ID
	state.openEditHost()
	state.Click(hitDialogInteractiveOnly)
	state.Click(hitDialogSendLocale)
	if !state.editor.interactiveOnly {
		t.Fatal("the switch did not turn on")
	}
	state.Click(hitDialogSubmit)
	if !find(state).InteractiveOnly {
		t.Fatal("the choice was not saved")
	}
	if !find(state).SendLocale {
		t.Fatal("the locale choice was not saved")
	}
	again := New(state.options)
	defer again.Close()
	if !find(again).InteractiveOnly {
		t.Fatal("the choice did not survive a restart")
	}
	if !find(again).SendLocale {
		t.Fatal("the locale choice did not survive a restart")
	}
}

func TestInteractiveOnlyHostsUseTCPKeepAlive(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.restoreSettings(savedState{
		ConnectionKeepAliveSeconds: 30,
		Hosts: []savedHost{
			{ID: "gateway", Label: "Gateway", Address: "gateway.example.com", User: "gateway", Port: 22, savedTransport: savedTransport{InteractiveOnly: true}},
			{ID: "target", Label: "Target", Address: "target.example.com", User: "deploy", Port: 22},
		},
		Proxies: []savedProxy{{
			TargetID: "target", JumpID: "gateway",
			TargetAddress: "target.example.com", TargetUser: "deploy", TargetPort: 22,
			JumpAddress: "gateway.example.com", JumpUser: "gateway", JumpPort: 22,
		}},
	})
	find := func(label string) Host {
		for _, host := range state.hosts {
			if host.Label == label {
				return host
			}
		}
		t.Fatalf("host %q missing", label)
		return Host{}
	}
	gateway := find("Gateway")
	direct, _, valid := state.hostCatalog.sshConfigFor(gateway, gateway, connectEnv{})
	if !valid || direct.KeepAlive.Interval != 30*time.Second || !direct.KeepAlive.UseTCP {
		t.Fatalf("direct gateway keepalive = %+v, valid=%v", direct.KeepAlive, valid)
	}
	target := find("Target")
	through, _, valid := state.hostCatalog.sshConfigFor(target, target, connectEnv{})
	if !valid || through.KeepAlive.UseTCP || len(through.ProxyJumps) != 1 {
		t.Fatalf("target connection = %+v, valid=%v", through, valid)
	}
	jump := through.EndpointKeepAlive[through.ProxyJumps[0]]
	if jump.Interval != 30*time.Second || !jump.UseTCP {
		t.Fatalf("jump host keepalive = %+v", jump)
	}
}

// The file panel explains that interactive-session-only mode does not open it
// instead of showing the raw internal error.
func TestSFTPPanelExplainsInteractiveOnlyMode(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	fake.mu.Lock()
	fake.sftpErr = sshconn.ErrInteractiveOnly
	fake.mu.Unlock()
	state.Click(hitSFTPOpen)
	waitSFTP(t, state, session, func(view *sftpView) bool { return view.errorText != "" })
	want := strings.Replace(state.messages.SFTPErrorFmt, "%s", state.messages.SFTPErrInteractiveOnly, 1)
	if session.files.errorText != want {
		t.Fatalf("file panel error = %q, want %q", session.files.errorText, want)
	}
}
