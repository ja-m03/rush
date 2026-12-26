package manifest

import (
	"strings"
	"testing"
)

func TestPresetsAreFrozen(t *testing.T) {
	// A changed digest means recorded results no longer describe these inputs.
	want := map[string]struct {
		digest string
		buyers int
	}{
		"duel":           {"a08dd8e028297810cc21b28bd9bebf7a67959b0a0567cb6ef15eb954eff61e02", 2},
		"collision":      {"0fce37935f99614f818d9fe94a2d67e0e0a3cb39821d8a31bee330fca155a5e2", 100},
		"payments":       {"72543e4815ad85dae2444357f3efb8445f6e9f01e2b5a5df715a38b7eb22617a", 2},
		"waiting-room":   {"2ef7ed45130fc7ce998c1606905cc1951c3c48dc277573ed1199856de5d8403a", 12},
		"late-approval":  {"daf636623abe435c4ea9a95a0c286ae1e1defeb5810eae12b4b13dcfb4bec1f7", 2},
		"smoke":          {"4d44993717f5297f1b2f78fbe47be216e82db075b395d4805893139156292e9b", 200},
		"soak":           {"0cb348b021c4663c57180c3e893d4dc5177636158efa07d4ec98a33461c9a9d6", 100},
		"show":           {"626b0371b09c09c803ad98dddb6b1d98628683efa7b7635dc251ec38a962ee09", 1500},
		"rung-2500":      {"e49645259b8d15c2184cdf689e6fe2514f8ea9b66704b63de4a82d54a5b6e1cd", 2500},
		"rung-5000":      {"16ce825feb8eb7445943a8c3f60040c7cac8028ccf409bd3d33db4af33b8a392", 5000},
		"release":        {"05e7f8e530a9f82acbfe0990ddf8ae3a5dbf6d80ffe52a6c78c6dd0d9c71618b", 10000},
		"worker-restart": {"86518ee5b66b3fdbf5c22ff2c81d0f264c7740354099ff4f16f0b8240074c704", 2},
	}
	for _, name := range Presets() {
		m, err := Load(name)
		if err != nil {
			t.Fatal(err)
		}
		if m.SHA256 != want[name].digest || len(m.Buyers) != want[name].buyers || m.ID != name {
			t.Errorf("%s: digest %s, %d buyers, id %s", name, m.SHA256, len(m.Buyers), m.ID)
		}
	}
}

func TestLoadRefusesPathsAndUnknownFields(t *testing.T) {
	for _, name := range []string{"", "../duel", "duel.json", "everything"} {
		if _, err := Load(name); err == nil {
			t.Errorf("Load(%q) succeeded", name)
		}
	}
	if _, err := parse([]byte(`{"schema":1,"surprise":true}`)); err == nil || !strings.Contains(err.Error(), "surprise") {
		t.Errorf("unknown field accepted: %v", err)
	}
}

func TestSeatIDs(t *testing.T) {
	for seat, ok := range map[string]bool{"C-07": true, "A-01": true, "Y-40": true, "Z-01": false, "C-7": false, "C-41": false, "C-00": false, "c-07": false, "C-07 ": false, "C-07\n": false} {
		if SeatID.MatchString(seat) != ok {
			t.Errorf("SeatID.MatchString(%q) = %v", seat, !ok)
		}
	}
}
