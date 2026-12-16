package workbench

import (
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// twoWindows makes two windows of one group, side by side on a pretend screen:
// the first covers x 0..1399, the second x 1500..2899. wakes counts each one's
// invalidations.
type twoWindows struct {
	first, second   *State
	firstW, secondW *world
	firstWakes      atomic.Int32
	secondWakes     atomic.Int32
	torn            []*State
}

func newTwoWindows(t *testing.T) *twoWindows {
	t.Helper()
	pair := &twoWindows{}
	group := NewGroup()
	// One process reads and writes one store, so a save in one window is what
	// the others have to pick up.
	dir := testProfileDir(t)
	statePath, knownHosts := filepath.Join(dir, "state.json"), filepath.Join(dir, "known_hosts")
	if err := saveState(statePath, savedState{Hosts: sampleHosts}); err != nil {
		t.Fatal(err)
	}
	make1 := func(wakes *atomic.Int32, x float32) (*State, *world) {
		world, options := newWorld(t)
		options.StatePath, options.KnownHostsPath = statePath, knownHosts
		options.Group = group
		options.Invalidate = func() { wakes.Add(1) }
		options.TearOff = func(origin gfx.Point, adopt func(*State)) error {
			_, fresh := newWorld(t)
			fresh.StatePath, fresh.KnownHostsPath = statePath, knownHosts
			fresh.Group, fresh.Blank = group, true
			fresh.Invalidate = func() {}
			window := newTestState(t, fresh)
			pair.torn = append(pair.torn, window)
			window.SetWindow(func() (gfx.Rect, bool) { return gfx.Rect{X: origin.X, Y: origin.Y, Width: 1400, Height: 900}, true }, func() bool { return true })
			adopt(window)
			return nil
		}
		state := newTestState(t, options)
		state.SetWindow(func() (gfx.Rect, bool) { return gfx.Rect{X: x, Width: 1400, Height: 900}, true }, func() bool { return true })
		return state, world
	}
	pair.first, pair.firstW = make1(&pair.firstWakes, 0)
	pair.second, pair.secondW = make1(&pair.secondWakes, 1500)
	return pair
}
