package model

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed testdata/sequences
var corpus embed.FS

const corpusDir = "testdata/sequences"

// Corpus is every sequence that once showed a failure. Tests play them all.
func Corpus() ([]Case, error) {
	files, err := corpus.ReadDir(corpusDir)
	if err != nil {
		return nil, err
	}
	var out []Case
	for _, f := range files {
		raw, err := corpus.ReadFile(corpusDir + "/" + f.Name())
		if err != nil {
			return nil, err
		}
		var c Case
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		if c.Schema != 1 || c.Buyers < 1 || c.Seats < 1 {
			return nil, fmt.Errorf("%s is not a sequence", f.Name())
		}
		if c.Name == "" {
			c.Name = f.Name()
		}
		out = append(out, c)
	}
	return out, nil
}

// Keep writes a sequence where the next test run finds it.
func Keep(dir, name string, c Case) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name+".json")
	return path, os.WriteFile(path, append(raw, '\n'), 0o644)
}
