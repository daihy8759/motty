package workbench

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// streamWorld replaces the opener of Telnet and serial streams with one that
// hands out fake shells (or an error), and records what was asked for.
type streamWorld struct {
	mu               sync.Mutex
	recordedRequests []streamRequest
	shells           []*fakeShell
	err              error
	hold             chan struct{} // when set, opening waits for it to close
}

func (world *streamWorld) install(state *State) {
	state.openStream = func(ctx context.Context, request streamRequest) (Shell, error) {
		world.mu.Lock()
		world.recordedRequests = append(world.recordedRequests, request)
		world.mu.Unlock()
		if world.hold != nil {
			select {
			case <-world.hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if world.err != nil {
			return nil, world.err
		}
		shell := &fakeShell{done: make(chan struct{})}
		world.mu.Lock()
		world.shells = append(world.shells, shell)
		world.mu.Unlock()
		return shell, nil
	}
}

func (world *streamWorld) requests() []streamRequest {
	world.mu.Lock()
	defer world.mu.Unlock()
	return append([]streamRequest(nil), world.recordedRequests...)
}

func addStreamHost(state *State, host Host) Host {
	host.ID = state.nextHostID
	state.nextHostID++
	host.normalizeEndpoint()
	host.finish()
	state.hosts = append(state.hosts, host)
	state.selectedHostID = host.ID
	state.hostDataChanged()
	return host
}

func waitUntil(t *testing.T, state *State, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if done() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

var hostChoicePaint = gfx.Size{Width: 1400, Height: 1800}

func clickHostChoice(t testing.TB, state *State, label string) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, hostChoicePaint)
	for _, hit := range canvas.Hits() {
		if hit.Label == label && (hit.Role == gfx.RoleRadio || hit.Role == gfx.RoleButton) {
			var event gfx.Canvas
			event.BeginEventPass(hit.ID, gfx.ClickInfo{})
			state.Paint(&event, hostChoicePaint)
			event.EndEventPass()
			event.RunAfterPaint()
			return
		}
	}
	t.Fatalf("no dialog choice labeled %q", label)
}

func TestHostDialogAddsATelnetHostAndTheSameAddressForSSHIsAnotherHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	clickHostChoice(t, state, state.messages.Tools.ProtocolTelnet)
	if state.editor.value(fieldPort) != "23" {
		t.Fatalf("port = %q", state.editor.value(fieldPort))
	}
	typeInto(state, hitDialogLabel, "Prod telnet")
	typeInto(state, hitDialogAddress, "prod.example.com")
	state.Click(hitDialogSubmit)
	if state.modal == modalNewHost {
		t.Fatalf("dialog stayed open: %q", state.dialogError)
	}
	added := state.hosts[len(state.hosts)-1]
	if added.Protocol != protocolTelnet || added.Port != 23 || added.User != "" || added.CatalogID == catalogIDFor(Host{Address: "prod.example.com", Port: 23}) {
		t.Fatalf("added = %+v", added)
	}
	// A distinct name can share a destination; repeating that name is a duplicate.
	state.Click(hitAddHost)
	clickHostChoice(t, state, state.messages.Tools.ProtocolTelnet)
	typeInto(state, hitDialogLabel, "Prod telnet alt")
	typeInto(state, hitDialogAddress, "prod.example.com")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("a distinct Telnet host at the same address was refused: %q", state.dialogError)
	}
	second := state.hosts[len(state.hosts)-1]
	first := state.hosts[len(state.hosts)-2]
	if second.ID == first.ID || second.CatalogID == first.CatalogID {
		t.Fatalf("second Telnet host is not an independent entry: %+v", second)
	}
	state.Click(hitAddHost)
	clickHostChoice(t, state, state.messages.Tools.ProtocolTelnet)
	typeInto(state, hitDialogLabel, second.Label)
	typeInto(state, hitDialogAddress, second.Address)
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.ErrAddressTaken {
		t.Fatalf("a same-name Telnet duplicate was accepted: %q", state.dialogError)
	}
}
