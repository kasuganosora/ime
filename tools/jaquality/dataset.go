// Package jaquality evaluates a compiled Sora Japanese pack against the
// frozen quality-gate sample in testdata. It is an offline diagnostic tool;
// nothing in this package is used by the input runtime.
package jaquality

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
)

const DatasetSchema = "sora-ja-quality-v1"

//go:embed testdata/quality-gate-v1.json
var datasetFS embed.FS

// Dataset is the frozen quality sample. Splits are independent: readings and
// sentence templates never cross dev/holdout.
type Dataset struct {
	Schema          string `json:"schema"`
	FrozenAt        string `json:"frozen_at"`
	Description     string `json:"description"`
	ReferencePolicy string `json:"reference_policy"`
	Counts          any    `json:"counts,omitempty"`
	Cases           []Case `json:"cases"`
}

// Case is one reading with its accepted written surfaces. Boundaries are
// cumulative kana rune offsets where every token except the last ends.
type Case struct {
	ID         string   `json:"id"`
	Split      string   `json:"split"`
	Group      string   `json:"group"`
	Reading    string   `json:"reading"`
	Accept     []string `json:"accept"`
	Boundaries []int    `json:"boundaries,omitempty"`
	Template   string   `json:"template,omitempty"`
	Note       string   `json:"note,omitempty"`
}

// GroupOrder fixes report ordering.
var GroupOrder = []string{
	"core-word", "common-sentence", "multi-answer", "inflection",
	"loanword", "name", "mixed-unknown", "symbol",
}

// SplitOrder fixes report ordering.
var SplitOrder = []string{"dev", "holdout"}

var extraGroups = []string{"multi-answer", "inflection", "loanword", "name", "mixed-unknown", "symbol"}

// DefaultDataset returns the embedded frozen dataset and its SHA-256.
func DefaultDataset() (*Dataset, string, error) {
	b, err := datasetFS.ReadFile("testdata/quality-gate-v1.json")
	if err != nil {
		return nil, "", err
	}
	ds, err := ParseDataset(b)
	if err != nil {
		return nil, "", err
	}
	return ds, sha256Hex(b), nil
}

// LoadDatasetFile reads, parses and validates a frozen dataset.
func LoadDatasetFile(path string) (*Dataset, string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	ds, err := ParseDataset(b)
	if err != nil {
		return nil, "", err
	}
	return ds, sha256Hex(b), nil
}

// ParseDataset decodes a dataset and validates its frozen-set invariants.
func ParseDataset(data []byte) (*Dataset, error) {
	var ds Dataset
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ds); err != nil {
		return nil, fmt.Errorf("quality dataset: %w", err)
	}
	if err := ds.Validate(); err != nil {
		return nil, err
	}
	return &ds, nil
}

// Validate checks reading uniqueness, split/group counts, accepted surfaces,
// boundaries and template isolation.
func (d *Dataset) Validate() error {
	if d == nil {
		return errors.New("nil quality dataset")
	}
	if d.Schema != DatasetSchema {
		return fmt.Errorf("unsupported quality dataset schema %q", d.Schema)
	}
	if d.FrozenAt == "" {
		return errors.New("quality dataset has no frozen_at date")
	}
	ids := make(map[string]bool, len(d.Cases))
	readings := make(map[string]string, len(d.Cases))
	templates := make(map[string]string)
	groupSplit := make(map[string]map[string]int)
	groupTotal := make(map[string]int)
	for i := range d.Cases {
		c := &d.Cases[i]
		if c.ID == "" || ids[c.ID] {
			return fmt.Errorf("quality dataset: empty or duplicate id %q", c.ID)
		}
		ids[c.ID] = true
		if c.Split != "dev" && c.Split != "holdout" {
			return fmt.Errorf("%s: unsupported split %q", c.ID, c.Split)
		}
		if !isGroup(c.Group) {
			return fmt.Errorf("%s: unsupported group %q", c.ID, c.Group)
		}
		if c.Reading == "" || !utf8.ValidString(c.Reading) {
			return fmt.Errorf("%s: invalid reading", c.ID)
		}
		norm, ok := ja.NormalizeReading(c.Reading)
		if !ok || norm != c.Reading {
			return fmt.Errorf("%s: reading %q is not normalized", c.ID, c.Reading)
		}
		if previous, exists := readings[c.Reading]; exists {
			return fmt.Errorf("%s: reading %q duplicates %s", c.ID, c.Reading, previous)
		}
		readings[c.Reading] = c.ID
		if len(c.Accept) == 0 {
			return fmt.Errorf("%s: no accepted surface", c.ID)
		}
		seenAccept := make(map[string]bool, len(c.Accept))
		for _, surface := range c.Accept {
			if surface == "" || !utf8.ValidString(surface) {
				return fmt.Errorf("%s: invalid accepted surface %q", c.ID, surface)
			}
			if seenAccept[surface] {
				return fmt.Errorf("%s: duplicate accepted surface %q", c.ID, surface)
			}
			seenAccept[surface] = true
		}
		if c.Template != "" {
			if previous, exists := templates[c.Template]; exists && previous != c.Split {
				return fmt.Errorf("%s: template %q crosses %s and %s", c.ID, c.Template, previous, c.Split)
			}
			templates[c.Template] = c.Split
		}
		if len(c.Boundaries) > 0 {
			previous := 0
			length := utf8.RuneCountInString(c.Reading)
			for _, boundary := range c.Boundaries {
				if boundary <= previous || boundary >= length {
					return fmt.Errorf("%s: boundary %d outside 1..%d", c.ID, boundary, length-1)
				}
				previous = boundary
			}
		}
		if groupSplit[c.Group] == nil {
			groupSplit[c.Group] = make(map[string]int)
		}
		groupSplit[c.Group][c.Split]++
		groupTotal[c.Group]++
	}
	if groupTotal["core-word"] < 200 {
		return fmt.Errorf("quality dataset: %d core words, need at least 200", groupTotal["core-word"])
	}
	if groupTotal["common-sentence"] < 100 {
		return fmt.Errorf("quality dataset: %d common sentences, need at least 100", groupTotal["common-sentence"])
	}
	for _, group := range append([]string{"core-word", "common-sentence"}, extraGroups...) {
		if groupSplit[group]["dev"] == 0 || groupSplit[group]["holdout"] == 0 {
			return fmt.Errorf("quality dataset: group %q needs both dev and holdout cases", group)
		}
	}
	for _, group := range extraGroups {
		if groupTotal[group] == 0 {
			return fmt.Errorf("quality dataset: missing additional group %q", group)
		}
	}
	return nil
}

func isGroup(group string) bool {
	for _, g := range GroupOrder {
		if group == g {
			return true
		}
	}
	return false
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
