package japanese

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/internal/fileutil"
)

const (
	maxCustomDictBytes   = 8 << 20
	maxCustomDictEntries = 50000
	defaultCustomCost    = 500
)

// CustomDict loads a human-editable Japanese custom overlay dictionary
// (custom_ja.dict.yaml) in tab-separated format:
//
//	reading<TAB>surface[<TAB>pos[<TAB>cost]]
//
// Lines starting with '#' and YAML frontmatter before '...' are ignored.
// Reload swaps the lookup table atomically under RWMutex.
type CustomDict struct {
	mu      sync.RWMutex
	path    string
	maxLid  int
	maxRid  int
	entries map[string][]ja.Entry
	count   atomic.Int32
}

// NewCustomDict creates a CustomDict bound to path (which may not exist yet).
// maxLid/maxRid clamp optional POS class IDs to valid matrix bounds.
func NewCustomDict(path string, maxLid, maxRid int) *CustomDict {
	return &CustomDict{
		path:    path,
		maxLid:  maxLid,
		maxRid:  maxRid,
		entries: make(map[string][]ja.Entry),
	}
}

// Path returns the bound file path.
func (c *CustomDict) Path() string {
	if c == nil {
		return ""
	}
	return c.path
}

// Count returns the number of loaded custom entries.
func (c *CustomDict) Count() int {
	if c == nil {
		return 0
	}
	return int(c.count.Load())
}

// IsEmpty implements ja.EmptyLexicon without taking RWMutex.
func (c *CustomDict) IsEmpty() bool {
	return c == nil || c.count.Load() == 0
}

// Reload parses the bound file and atomically replaces the lookup map.
// Missing files clear the dictionary without returning an error.
func (c *CustomDict) Reload() error {
	if c == nil || c.path == "" {
		return nil
	}
	data, err := fileutil.ReadFileLimited(c.path, 0, maxCustomDictBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.mu.Lock()
			c.entries = make(map[string][]ja.Entry)
			c.count.Store(0)
			c.mu.Unlock()
			return nil
		}
		return fmt.Errorf("japanese: read custom dict %s: %w", c.path, err)
	}
	parsed, count, err := parseCustomDict(data, c.maxLid, c.maxRid)
	if err != nil {
		return fmt.Errorf("japanese: parse custom dict %s: %w", c.path, err)
	}
	c.mu.Lock()
	c.entries = parsed
	c.count.Store(int32(count))
	c.mu.Unlock()
	return nil
}

func parseCustomDict(data []byte, maxLid, maxRid int) (map[string][]ja.Entry, int, error) {
	out := make(map[string][]ja.Entry)
	count := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	inYAMLHeader := false
	firstLine := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if firstLine {
			firstLine = false
			line = strings.TrimPrefix(line, "\uFEFF")
			if line == "---" {
				inYAMLHeader = true
				continue
			}
		}
		if inYAMLHeader {
			if line == "..." {
				inYAMLHeader = false
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		norm, ok := ja.NormalizeReading(strings.TrimSpace(parts[0]))
		if !ok {
			continue
		}
		surface := strings.TrimSpace(parts[1])
		if surface == "" || !utf8.ValidString(surface) || strings.ContainsAny(surface, "\t\r\n\x00") {
			continue
		}
		pos := "名詞"
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			pos = strings.TrimSpace(parts[2])
		}
		cost := int64(defaultCustomCost)
		if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
			if v, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64); err == nil {
				cost = v
			}
		}
		lid, rid := 0, 0
		if len(parts) >= 6 {
			if l, err := strconv.Atoi(strings.TrimSpace(parts[4])); err == nil && l >= 0 && (maxLid <= 0 || l <= maxLid) {
				lid = l
			}
			if r, err := strconv.Atoi(strings.TrimSpace(parts[5])); err == nil && r >= 0 && (maxRid <= 0 || r <= maxRid) {
				rid = r
			}
		}
		if count >= maxCustomDictEntries {
			break
		}
		out[norm] = append(out[norm], ja.Entry{
			Surface:  surface,
			Cost:     cost,
			Lid:      lid,
			Rid:      rid,
			POS:      pos,
			POSRight: pos,
		})
		count++
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	return out, count, nil
}

// Lookup implements ja.Lexicon.
func (c *CustomDict) Lookup(reading string) []ja.Entry {
	return c.AppendLookup(nil, reading)
}

// AppendLookup implements ja.AppendLexicon.
func (c *CustomDict) AppendLookup(dst []ja.Entry, reading string) []ja.Entry {
	if c == nil || reading == "" {
		return dst
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.entries[reading]
	if len(src) == 0 {
		return dst
	}
	return append(dst, src...)
}

var (
	_ ja.Lexicon       = (*CustomDict)(nil)
	_ ja.AppendLexicon = (*CustomDict)(nil)
)
