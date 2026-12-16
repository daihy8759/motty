package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

// lister is a provider that only lists models. It records the key it was made
// with and can be held until released.
type lister struct {
	mu        sync.Mutex
	models    []llm.ModelInfo
	err       error
	hold      chan struct{} // when set, Models waits for it or for cancellation
	calls     int
	key       string
	cancelled chan struct{}
}

// newLister creates a test provider for the supplied model IDs.
func newLister(names ...string) *lister {
	models := make([]llm.ModelInfo, 0, len(names))
	for _, name := range names {
		models = append(models, llm.ModelInfo{ID: name})
	}
	return &lister{models: models, cancelled: make(chan struct{}, 4)}
}

func (l *lister) Stream(context.Context, llm.Request) (<-chan llm.Event, error) {
	return nil, errors.New("not used")
}

// Models returns the configured model list after any test-controlled wait.
func (l *lister) Models(ctx context.Context) ([]llm.ModelInfo, error) {
	l.mu.Lock()
	l.calls++
	hold, models, err := l.hold, l.models, l.err
	l.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			l.cancelled <- struct{}{}
			return nil, ctx.Err()
		}
	}
	return models, err
}

// settingsWorld is a window on the Settings page with the assistant pointed at
// a temporary database and a fake provider.
type settingsWorld struct {
	state   *State
	options Options
	lister  *lister
	changed int
	clip    []string
}

func newSettingsWorld(t *testing.T, fake *lister) *settingsWorld {
	t.Helper()
	return newSettingsWorldWith(t, fake, nil)
}

// newSettingsWorldWith is newSettingsWorld with the options adjusted before the
// window is created, which is where a test installs a seam.
func newSettingsWorldWith(t *testing.T, fake *lister, adjust func(*Options)) *settingsWorld {
	t.Helper()
	world := &settingsWorld{lister: fake}
	world.options = freshOptions(t)
	world.options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	world.options.Invalidate = func() {}
	world.options.Keystore = &memKeys{} // never the real keychain
	world.options.AISettingsChanged = func() { world.changed++ }
	world.options.SetClipboardText = func(text string) error {
		world.clip = append(world.clip, text)
		return nil
	}
	if fake != nil {
		world.options.AIProvider = func(provider store.Provider) llm.Provider {
			fake.mu.Lock()
			fake.key = provider.APIKey
			fake.mu.Unlock()
			return fake
		}
	}
	if adjust != nil {
		adjust(&world.options)
	}
	world.state = world.open(t)
	return world
}

// open makes a window on the same database.
func (world *settingsWorld) open(t *testing.T) *State {
	t.Helper()
	state := New(world.options)
	t.Cleanup(state.Close)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	return state
}

func (world *settingsWorld) paint() (*gfx.Canvas, []string) {
	var canvas gfx.Canvas
	world.state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return &canvas, texts
}

// typeInto puts text into the field behind a hit the way the runtime does: the
// form's page owns its editors, so it is painted first.
func (world *settingsWorld) typeInto(t *testing.T, hit gfx.ID, value string) {
	t.Helper()
	world.paint()
	config := world.state.WindowConfig(app.Config{})
	if input := config.TextInput(app.TextInputContext{ID: hit}); input != nil {
		input.Editor.Insert(value)
		return
	}
	editor := world.state.EditorFor(hit)
	if editor == nil {
		t.Fatalf("hit %d has no editor", hit)
	}
	editor.Insert(value)
}

func (world *settingsWorld) db(t *testing.T) *store.Store {
	t.Helper()
	db, err := world.state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// pumpSettings runs the window thread's wake-ups until the condition holds.
func pumpSettings(t *testing.T, state *State, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

// aiScopeModelIndex finds a model in the chip's offer.
func aiScopeModelIndex(t *testing.T, state *State, model string) (int, int) {
	t.Helper()
	for providerIndex, provider := range state.aiMenuProviders() {
		for modelIndex, entry := range provider.models {
			if entry.name == model {
				return providerIndex, modelIndex
			}
		}
	}
	t.Fatalf("model %q is not offered by the chip", model)
	return -1, -1
}
