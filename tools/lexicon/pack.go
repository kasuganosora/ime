package lexicon

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	ManifestFile = "manifest.json"
	EntriesFile  = "entries.jsonl"
)

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// WritePack canonicalizes a copy of the entries, fills EntryCount and
// EntriesSHA256 in the written manifest, and writes entries.jsonl and then
// manifest.json. The caller's Pack is not mutated. The output is deterministic:
// equal input packs produce byte-identical entries and manifests.
func WritePack(dir string, pack *Pack) error {
	if pack == nil {
		return errors.New("lexicon: nil pack")
	}
	entries := append([]LexemeRecord(nil), pack.Entries...)
	SortEntries(entries)
	m := pack.Manifest
	m.EntryCount = len(entries)
	m.EntriesSHA256 = ""
	normalized := &Pack{Manifest: m, Entries: entries}
	if err := normalized.Validate(); err != nil {
		return fmt.Errorf("lexicon: %w", err)
	}

	var entriesBuf bytes.Buffer
	enc := json.NewEncoder(&entriesBuf)
	enc.SetEscapeHTML(false)
	for i := range entries {
		if err := enc.Encode(entries[i]); err != nil {
			return fmt.Errorf("lexicon: encode entries[%d]: %w", i, err)
		}
	}
	sum := sha256.Sum256(entriesBuf.Bytes())
	m.EntriesSHA256 = hex.EncodeToString(sum[:])
	if err := m.Validate(); err != nil {
		return fmt.Errorf("lexicon: manifest: %w", err)
	}

	var manifestBuf bytes.Buffer
	menc := json.NewEncoder(&manifestBuf)
	menc.SetEscapeHTML(false)
	menc.SetIndent("", "  ")
	if err := menc.Encode(m); err != nil {
		return fmt.Errorf("lexicon: encode manifest: %w", err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("lexicon: create pack directory: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, EntriesFile), entriesBuf.Bytes()); err != nil {
		return fmt.Errorf("lexicon: write entries: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, ManifestFile), manifestBuf.Bytes()); err != nil {
		return fmt.Errorf("lexicon: write manifest: %w", err)
	}
	return nil
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return fmt.Errorf("trailing data: %w", err)
	}
	return nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyModels(dir string, models []ModelRef) error {
	for _, model := range models {
		if model.Path == "" {
			continue
		}
		// Manifest.Validate has already rejected traversal and absolute paths.
		full := filepath.Join(dir, filepath.FromSlash(model.Path))
		got, err := hashFile(full)
		if err != nil {
			return fmt.Errorf("lexicon: model %q: %w", model.Name, err)
		}
		if got != model.SHA256 {
			return fmt.Errorf("lexicon: model %q sha256 mismatch", model.Name)
		}
	}
	return nil
}

// ReadPack reads manifest.json and entries.jsonl, verifies the entries file
// hash and count, validates every record and checks referenced model files.
func ReadPack(dir string) (*Pack, error) {
	manifestBytes, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, fmt.Errorf("lexicon: read manifest: %w", err)
	}
	var m Manifest
	if err := decodeStrict(manifestBytes, &m); err != nil {
		return nil, fmt.Errorf("lexicon: decode manifest: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("lexicon: manifest: %w", err)
	}
	if m.EntriesSHA256 == "" {
		return nil, errors.New("lexicon: manifest has no entries_sha256")
	}
	f, err := os.Open(filepath.Join(dir, EntriesFile))
	if err != nil {
		return nil, fmt.Errorf("lexicon: read entries: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(f, h))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var entries []LexemeRecord
	line := 0
	for scanner.Scan() {
		line++
		raw := scanner.Bytes()
		if len(raw) == 0 {
			return nil, fmt.Errorf("lexicon: entries line %d is empty", line)
		}
		var r LexemeRecord
		if err := decodeStrict(raw, &r); err != nil {
			return nil, fmt.Errorf("lexicon: entries line %d: %w", line, err)
		}
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("lexicon: entries line %d: %w", line, err)
		}
		entries = append(entries, r)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("lexicon: scan entries: %w", err)
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if gotHash != m.EntriesSHA256 {
		return nil, errors.New("lexicon: entries sha256 mismatch")
	}
	if len(entries) != m.EntryCount {
		return nil, fmt.Errorf("lexicon: entries count %d != manifest entry_count %d", len(entries), m.EntryCount)
	}
	pack := &Pack{Manifest: m, Entries: entries}
	if err := pack.Validate(); err != nil {
		return nil, fmt.Errorf("lexicon: %w", err)
	}
	if err := verifyModels(dir, m.Models); err != nil {
		return nil, err
	}
	return pack, nil
}
