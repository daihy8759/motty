package workbench

import (
	"testing"

	"github.com/vivaui/viva/text"
)

func nestedHostGroupState(t *testing.T) *State {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.hosts[0].Group = "Team/Prod/EU"
	state.hosts[1].Group = "Team/Dev"
	state.hosts[2].Group = "Team2"
	state.hostDataChanged()
	return state
}

func chooseHostGroupAction(t *testing.T, state *State, path, action string) {
	t.Helper()
	index := state.hostGroupIndex(path)
	if index < 0 {
		t.Fatalf("missing group %q", path)
	}
	feature := tree.Feature("host-group-actions")
	state.Click(tree.Sub(feature, tree.Name("more")).At(index))
	chooseMenu(t, state, tree.ID(feature, action))
}

func submitHostGroupName(state *State, name string) {
	state.hostGroupEditor = text.Editor{}
	state.hostGroupEditor.Insert(name)
	state.Click(hitMoveGroupSubmit)
}
