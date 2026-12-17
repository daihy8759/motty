package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRemoteStartRedactToolResultsWireKey(t *testing.T) {
	data, err := json.Marshal(RemoteStart{RedactText: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"redactToolResults":true`) {
		t.Fatalf("encoded RemoteStart = %s", data)
	}
	if strings.Contains(string(data), `"redactText"`) {
		t.Fatalf("encoded RemoteStart used stale redaction key: %s", data)
	}
	var decoded RemoteStart
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.RedactText {
		t.Fatal("decoded RemoteStart lost RedactText")
	}
}
