// Package drill runs the page's experiments: a fixed list of short sales in
// which one thing goes wrong. Its buyers are HTTP clients that can only reach
// this machine. What happened is then read from the databases, not remembered.
package drill

import (
	"encoding/json"
	"time"

	"rush/contracts"
)

// Spec is one entry of contracts/drills.json.
type Spec struct {
	Name     string `json:"name"`
	Scenario string `json:"scenario"`
	Preset   string `json:"preset"`
	LimitMs  int    `json:"limitMs"`
	Fault    string `json:"fault"`
	Title    string `json:"title"`
	Happens  string `json:"happens"`
	Trigger  string `json:"trigger"`
	Expect   string `json:"expect"`
}

func (s Spec) limit() time.Duration { return time.Duration(s.LimitMs) * time.Millisecond }

// Catalog is every experiment there is.
var Catalog = func() []Spec {
	var file struct {
		Drills []Spec `json:"drills"`
	}
	if err := json.Unmarshal(contracts.Drills, &file); err != nil {
		panic(err)
	}
	return file.Drills
}()

// Find returns a drill by name. A name is all that anybody can choose.
func Find(name string) (Spec, bool) {
	for _, s := range Catalog {
		if s.Name == name {
			return s, true
		}
	}
	return Spec{}, false
}

// Needs says which optional programs an experiment cannot do without.
func (s Spec) Needs() (provider, harness bool) {
	return s.Name == "late-approval" || s.Name == "spectator" || s.Name == "worker-restart", s.Name == "worker-restart"
}
