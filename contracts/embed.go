// Package contracts embeds the frozen workload inputs.
package contracts

import "embed"

//go:embed manifests/*.json
var Manifests embed.FS

// Drills is the list of experiments the page offers. The page and the service
// read the same file.
//
//go:embed drills.json
var Drills []byte
