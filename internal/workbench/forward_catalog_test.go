package workbench

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"motty/internal/ai/tools"
	"motty/internal/configstore"
	"motty/internal/portforward"
)

func persistedForwardRecordID(t *testing.T, entry savedForward) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, entity := range entityFields {
		if entity.field == "forwards" {
			return boundKey(entity.key(fields))
		}
	}
	t.Fatal("forwards entity key not found")
	return ""
}

func TestForwardRecordFromCreateKeepsHostCatalogID(t *testing.T) {
	host := Host{CatalogID: "host-a", Label: "Alpha", Address: "shared.example.com", User: "deploy", Port: 22}
	forward := forwardRecordFromCreate(tools.ForwardCreateArgs{
		Label: "Web", Mode: portforward.ModeLocal, LocalPort: 8080,
		DestinationHost: "10.0.0.5", DestinationPort: 80, BindAddress: "127.0.0.1",
	}, host, 7)

	if forward.HostCatalogID != host.CatalogID {
		t.Fatalf("HostCatalogID = %q, want %q", forward.HostCatalogID, host.CatalogID)
	}
	if entry := savedForwardOf(forward); entry.HostID != host.CatalogID {
		t.Fatalf("saved HostID = %q, want %q", entry.HostID, host.CatalogID)
	}
	if !forward.matchesHost(host) {
		t.Fatal("created forward does not match its host")
	}
	other := host
	other.CatalogID = "host-b"
	if forward.matchesHost(other) {
		t.Fatal("created forward matched another host with the same endpoint")
	}
}

func TestSavedForwardRecordIDMatchesPersistEntityKey(t *testing.T) {
	cases := []savedForward{
		{ID: 1, Label: "Web", Mode: "local", HostID: "host-a", HostLabel: "Alpha", HostAddress: "shared.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.0.5", DestinationPort: 80},
		{ID: 2, Label: "Remote", Mode: "remote", HostID: "host-a", HostLabel: "Alpha", HostAddress: "shared.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 9000, DestinationHost: "127.0.0.1", DestinationPort: 3000},
		{ID: 3, Label: "Proxy", Mode: "socks5", HostID: "host-b", HostLabel: "Beta", HostAddress: "beta.example.com", HostUser: "root", HostPort: 2222, LocalPort: 1080},
		{ID: 4, Label: "Legacy", HostLabel: "Production", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 15432, DestinationHost: "10.0.0.5", DestinationPort: 5432},
		{ID: 5, Label: "Legacy Proxy", Mode: "socks5", HostLabel: "Production", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 1080},
	}
	for _, entry := range cases {
		if got, want := savedForwardRecordID(entry), persistedForwardRecordID(t, entry); got != want {
			t.Errorf("%s record id = %q, persist key = %q", entry.Label, got, want)
		}
	}
	if got, want := savedForwardRecordID(cases[0]), joinKey("host", "host-a", "local", "8080", "10.0.0.5", "80"); got != want {
		t.Fatalf("host-scoped record id = %q, want %q", got, want)
	}
}

func TestSavedForwardRecordIDMatchesStoredConfigKey(t *testing.T) {
	entry := savedForward{
		ID: 1, Label: "Web", Mode: "local", HostID: "host-a", HostLabel: "Alpha",
		HostAddress: "shared.example.com", HostUser: "deploy", HostPort: 22,
		LocalPort: 8080, DestinationHost: "10.0.0.5", DestinationPort: 80,
	}
	path := filepath.Join(t.TempDir(), "config.db")
	if err := saveState(path, savedState{Forwards: []savedForward{entry}}); err != nil {
		t.Fatal(err)
	}
	entries, _, err := configstore.ReadOnly(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	for _, item := range entries {
		if item.Kind == "forward" {
			stored = item.ID
		}
	}
	if want := savedForwardRecordID(entry); stored != want {
		t.Fatalf("stored forward key = %q, savedForwardRecordID = %q", stored, want)
	}
}

func TestValidateNewForwardUsesHostScopedRecordKey(t *testing.T) {
	hostA := Host{CatalogID: "host-a", Label: "Alpha", Address: "shared.example.com", User: "deploy", Port: 22}
	hostB := Host{CatalogID: "host-b", Label: "Beta", Address: "shared.example.com", User: "deploy", Port: 22}
	forwardA := forwardRecordFromCreate(tools.ForwardCreateArgs{
		Label: "Web A", Mode: portforward.ModeLocal, LocalPort: 8080,
		DestinationHost: "10.0.0.5", DestinationPort: 80,
	}, hostA, 1)
	forwardB := forwardRecordFromCreate(tools.ForwardCreateArgs{
		Label: "Web B", Mode: portforward.ModeLocal, LocalPort: 8080,
		DestinationHost: "10.0.0.5", DestinationPort: 80,
	}, hostB, 2)
	if err := validateNewForward([]forwardRecord{forwardA}, forwardB); err != nil {
		t.Fatalf("forward on another host at the same endpoint was refused: %v", err)
	}
	duplicate := forwardRecordFromCreate(tools.ForwardCreateArgs{
		Label: "Web A copy", Mode: portforward.ModeLocal, LocalPort: 8080,
		DestinationHost: "10.0.0.5", DestinationPort: 80,
	}, hostA, 3)
	if err := validateNewForward([]forwardRecord{forwardA}, duplicate); err == nil {
		t.Fatal("duplicate forward on the same host was accepted")
	}
}
