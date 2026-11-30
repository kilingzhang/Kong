package kongproto

import (
	"encoding/json"
	"testing"
)

func TestCreationModeNodeConfigDefaultsAndPersistence(t *testing.T) {
	for _, input := range []string{`{}`, `{"creation_mode_enabled":false}`, `{"creation_mode_enabled":true}`} {
		config := DefaultNodeConfig(ServerSettings{})
		if err := json.Unmarshal([]byte(input), &config); err != nil {
			t.Fatal(err)
		}
		want := input == `{"creation_mode_enabled":true}`
		if config.CreationModeEnabled != want {
			t.Fatalf("config %s: creation mode = %v, want %v", input, config.CreationModeEnabled, want)
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		var restored NodeConfig
		if err := json.Unmarshal(encoded, &restored); err != nil {
			t.Fatal(err)
		}
		if restored.CreationModeEnabled != want {
			t.Fatalf("persisted config did not retain %v", want)
		}
	}
}
