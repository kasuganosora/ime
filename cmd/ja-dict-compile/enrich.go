package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
	"github.com/kasuganosora/ime/internal/fileutil"
	"github.com/kasuganosora/ime/internal/kana"
	"github.com/kasuganosora/ime/tools/lexicon"
)

const defaultMaxSkipRatio = 0.01

// optimizeStats summarizes deduplication and derived-surface compression
// applied before writing system.jadict.
type optimizeStats struct {
	InputTokens        int
	OutputTokens       int
	DeduplicatedTokens int
	KindHiraganaTokens int
	KindKatakanaTokens int
	SupplementTokens   int
}

// optimizeTokens deduplicates identical (Reading, Surface, Lid, Rid,
// SpellingCorrection) tuples keeping the minimum Cost, then converts
// hiragana-equal and katakana-equal surfaces to jadict derived kinds (1 / 2)
// to shrink the value block while preserving jadict's valueCount > 0 invariant.
func optimizeTokens(tokens []jadict.Token) ([]jadict.Token, optimizeStats) {
	st := optimizeStats{InputTokens: len(tokens)}
	if len(tokens) == 0 {
		return nil, st
	}

	type dedupeKey struct {
		reading string
		surface string
		lid     int
		rid     int
		spell   bool
	}
	bestIdx := make(map[dedupeKey]int, len(tokens))
	deduped := make([]jadict.Token, 0, len(tokens))

	for _, tok := range tokens {
		surf := tok.Surface
		switch tok.Kind {
		case 1:
			surf = tok.Reading
		case 2:
			surf = kana.HiraganaToKatakana(tok.Reading)
		}
		k := dedupeKey{
			reading: tok.Reading,
			surface: surf,
			lid:     tok.Lid,
			rid:     tok.Rid,
			spell:   tok.SpellingCorrection,
		}
		if prev, exists := bestIdx[k]; exists {
			st.DeduplicatedTokens++
			if tok.Cost < deduped[prev].Cost {
				deduped[prev].Cost = tok.Cost
			}
			continue
		}
		tok.Surface = surf
		tok.Kind = 0
		bestIdx[k] = len(deduped)
		deduped = append(deduped, tok)
	}

	// Count how many entries genuinely require stored values (Kind == 0).
	nonDerivedCount := 0
	for i := range deduped {
		t := &deduped[i]
		if t.Surface != t.Reading && t.Surface != kana.HiraganaToKatakana(t.Reading) {
			nonDerivedCount++
		}
	}

	// Convert hiragana/katakana surfaces to compact derived kinds (1 / 2).
	// If every token in a tiny synthetic set would become derived, keep the
	// first token as Kind=0 so jadict's valueCount > 0 requirement holds.
	keptLiteral := nonDerivedCount > 0
	for i := range deduped {
		t := &deduped[i]
		if t.Surface == t.Reading {
			if !keptLiteral {
				keptLiteral = true
				continue
			}
			t.Kind = 1
			t.Surface = ""
			st.KindHiraganaTokens++
		} else if t.Surface == kana.HiraganaToKatakana(t.Reading) {
			if !keptLiteral {
				keptLiteral = true
				continue
			}
			t.Kind = 2
			t.Surface = ""
			st.KindKatakanaTokens++
		}
	}

	st.OutputTokens = len(deduped)
	return deduped, st
}

// loadSupplements reads one or more supplementary lexicons (either a
// tools/lexicon IR pack directory or a tab-separated file with columns
// reading<TAB>surface[<TAB>pos_category[<TAB>cost[<TAB>spelling_correction]]])
// and maps their POS categories and costs into the target pack domain.
func loadSupplements(paths []string, posIdx *lexicon.POSIndex, codec ja.CostCodec, scale float64) ([]jadict.Token, []ja.PackSource, error) {
	if len(paths) == 0 {
		return nil, nil, nil
	}
	var added []jadict.Token
	var sources []ja.PackSource
	seenSourceID := make(map[string]bool)

	for _, rawPath := range paths {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			return nil, nil, fmt.Errorf("supplement %q: %w", p, err)
		}
		if info.IsDir() {
			irPack, err := lexicon.ReadPack(p)
			if err != nil {
				return nil, nil, fmt.Errorf("supplement IR pack %q: %w", p, err)
			}
			for _, src := range irPack.Manifest.Sources {
				if seenSourceID[src.SourceID] {
					continue
				}
				seenSourceID[src.SourceID] = true
				ver := src.Version
				if ver == "" {
					ver = irPack.Manifest.ProfileVersion
				}
				lic := src.License
				if lic == "" {
					lic = "supplement"
				}
				sources = append(sources, ja.PackSource{
					ID:            src.SourceID,
					Version:       ver,
					URL:           src.URL,
					License:       lic,
					ArchiveSHA256: src.SHA256,
					Role:          "supplement-ir",
				})
			}
			for _, rec := range irPack.Entries {
				reading, ok := ja.NormalizeReading(rec.Reading)
				if !ok || !validSourceText(reading) || !validSourceText(rec.Surface) {
					continue
				}
				var rawCost int64
				switch rec.UnigramCost.Kind {
				case lexicon.CostI64:
					v, err := rec.UnigramCost.Int64()
					if err != nil {
						return nil, nil, fmt.Errorf("supplement IR %q lexeme %q: %w", p, rec.LexemeID, err)
					}
					rawCost = v
				case lexicon.CostF32Bits:
					f, err := rec.UnigramCost.Float32()
					if err != nil {
						return nil, nil, fmt.Errorf("supplement IR %q lexeme %q: %w", p, rec.LexemeID, err)
					}
					v, err := ja.QuantizeNegatedFloat32(f, scale)
					if err != nil {
						return nil, nil, fmt.Errorf("supplement IR %q lexeme %q: %w", p, rec.LexemeID, err)
					}
					rawCost = v
				default:
					return nil, nil, fmt.Errorf("supplement IR %q lexeme %q: unsupported cost kind %q", p, rec.LexemeID, rec.UnigramCost.Kind)
				}
				encCost, err := codec.EncodeWord(rawCost)
				if err != nil {
					return nil, nil, fmt.Errorf("supplement IR %q lexeme %q: %w", p, rec.LexemeID, err)
				}
				pair := posIdx.Resolve(lexicon.POSNounCommon)
				if rawCat, ok := rec.Extensions["pos_category"]; ok {
					var catStr string
					if json.Unmarshal(rawCat, &catStr) == nil {
						pair = posIdx.Resolve(lexicon.ParseCategoryName(catStr))
					}
				} else if rec.LeftClass != nil && rec.RightClass != nil {
					l, r := int(*rec.LeftClass), int(*rec.RightClass)
					if l >= 0 && l < posIdx.Cols && r >= 0 && r < posIdx.Rows {
						pair = lexicon.POSClassPair{Lid: l, Rid: r}
					}
				}
				spell := false
				if rawSpell, ok := rec.Extensions["spelling_correction"]; ok {
					_ = json.Unmarshal(rawSpell, &spell)
				}
				added = append(added, jadict.Token{
					Reading:            reading,
					Surface:            rec.Surface,
					Cost:               encCost,
					Lid:                pair.Lid,
					Rid:                pair.Rid,
					SpellingCorrection: spell,
				})
			}
			continue
		}

		// Tab-separated supplement file.
		sha, _, err := ja.SHA256File(p)
		if err != nil {
			return nil, nil, fmt.Errorf("supplement TSV %q: %w", p, err)
		}
		f, err := os.Open(p)
		if err != nil {
			return nil, nil, fmt.Errorf("supplement TSV %q: %w", p, err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4<<20)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Split(line, "\t")
			if len(parts) < 2 {
				_ = f.Close()
				return nil, nil, fmt.Errorf("supplement TSV %s:%d: expected reading<TAB>surface", p, lineNo)
			}
			reading, ok := ja.NormalizeReading(strings.TrimSpace(parts[0]))
			surface := strings.TrimSpace(parts[1])
			if !ok || !validSourceText(reading) || !validSourceText(surface) {
				_ = f.Close()
				return nil, nil, fmt.Errorf("supplement TSV %s:%d: invalid reading/surface", p, lineNo)
			}
			cat := lexicon.POSNounCommon
			if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
				cat = lexicon.ParseCategoryName(parts[2])
			}
			rawCost := int64(3000)
			if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
				v, err := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
				if err != nil {
					_ = f.Close()
					return nil, nil, fmt.Errorf("supplement TSV %s:%d: bad cost %q", p, lineNo, parts[3])
				}
				rawCost = v
			}
			spell := false
			if len(parts) >= 5 {
				v := strings.TrimSpace(parts[4])
				spell = v == "1" || strings.EqualFold(v, "true")
			}
			encCost, err := codec.EncodeWord(rawCost)
			if err != nil {
				_ = f.Close()
				return nil, nil, fmt.Errorf("supplement TSV %s:%d: %w", p, lineNo, err)
			}
			pair := posIdx.Resolve(cat)
			added = append(added, jadict.Token{
				Reading:            reading,
				Surface:            surface,
				Cost:               encCost,
				Lid:                pair.Lid,
				Rid:                pair.Rid,
				SpellingCorrection: spell,
			})
		}
		scanErr := sc.Err()
		_ = f.Close()
		if scanErr != nil {
			return nil, nil, fmt.Errorf("supplement TSV %q: %w", p, scanErr)
		}
		srcID := "supplement:" + filepath.Base(p)
		if !seenSourceID[srcID] {
			seenSourceID[srcID] = true
			sources = append(sources, ja.PackSource{
				ID:            srcID,
				Version:       sha[:12],
				License:       "supplement",
				ArchiveSHA256: sha,
				Role:          "supplement-tsv",
			})
		}
	}
	return added, sources, nil
}

// checkSkipRatio enforces a fail-closed upper bound on skipped records so
// schema drift or corrupted upstream files cannot silently drop half a dict.
func checkSkipRatio(totalRaw, skipped int, maxRatio float64) error {
	if maxRatio <= 0 {
		maxRatio = defaultMaxSkipRatio
	}
	if totalRaw <= 0 || skipped <= 0 {
		return nil
	}
	ratio := float64(skipped) / float64(totalRaw)
	if ratio > maxRatio {
		return fmt.Errorf("skip ratio %.4f (%d/%d) exceeds -max-skip-ratio %.4f", ratio, skipped, totalRaw, maxRatio)
	}
	return nil
}

// packEmitSpec holds the common inputs for emitting a validated Sora JA pack.
type packEmitSpec struct {
	OutDir       string
	Tokens       []jadict.Token
	POSStrings   []string
	MatrixRows   int
	MatrixCols   int
	MatrixCells  []uint16
	LicenseName  string
	LicenseBytes []byte
	Manifest     *ja.PackManifest
}

// emitPack atomically writes system.jadict, conn.bin, LICENSE.*.txt, computes
// file digests, and atomically writes manifest.json.
func emitPack(spec packEmitSpec) error {
	if err := os.MkdirAll(spec.OutDir, 0o755); err != nil {
		return err
	}
	if err := jadict.WriteFile(filepath.Join(spec.OutDir, "system.jadict"), spec.Tokens, spec.POSStrings); err != nil {
		return fmt.Errorf("write system.jadict: %w", err)
	}
	if err := conn.WriteFile(filepath.Join(spec.OutDir, "conn.bin"), spec.MatrixRows, spec.MatrixCols, spec.MatrixCells, conn.WriteOptions{}); err != nil {
		return fmt.Errorf("write conn.bin: %w", err)
	}
	if err := fileutil.WriteAtomic(filepath.Join(spec.OutDir, spec.LicenseName), spec.LicenseBytes, 0o644, 0o755, false); err != nil {
		return fmt.Errorf("write %s: %w", spec.LicenseName, err)
	}
	names := []string{"system.jadict", "conn.bin", spec.LicenseName}
	files := make([]ja.PackFile, 0, len(names))
	for _, name := range names {
		sha, size, err := ja.SHA256File(filepath.Join(spec.OutDir, name))
		if err != nil {
			return err
		}
		files = append(files, ja.PackFile{Name: name, Bytes: size, SHA256: sha})
	}
	spec.Manifest.Files = files
	spec.Manifest.LicenseFiles = []string{spec.LicenseName}
	if err := ja.WriteManifest(filepath.Join(spec.OutDir, "manifest.json"), spec.Manifest); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

// azooKeyIRItem carries source-exact fields for optional tools/lexicon IR export.
type azooKeyIRItem struct {
	RawReading string
	Reading    string
	Surface    string
	Lid        int32
	Rid        int32
	Mid        uint16
	RawScore   float32
	Order      int64
}

func writeAzooKeyIR(irOut string, cfg config, items []azooKeyIRItem) error {
	entries := make([]lexicon.LexemeRecord, 0, len(items))
	for i, it := range items {
		l, r := it.Lid, it.Rid
		ext := map[string]json.RawMessage{
			"azookey_mid": json.RawMessage(strconv.FormatUint(uint64(it.Mid), 10)),
		}
		entries = append(entries, lexicon.LexemeRecord{
			LexemeID:      fmt.Sprintf("azookey:%d", i),
			SourceID:      "azookey_dictionary_storage",
			SourceEntryID: fmt.Sprintf("rec:%d", it.Order),
			SourceOrder:   it.Order,
			RawReading:    it.RawReading,
			Surface:       it.Surface,
			Reading:       it.Reading,
			UnigramCost:   lexicon.Float32Cost(it.RawScore),
			CostDomain:    "azookey.logprob.f32",
			LeftClass:     &l,
			RightClass:    &r,
			Extensions:    ext,
		})
	}
	pack := &lexicon.Pack{
		Manifest: lexicon.Manifest{
			SchemaVersion:  lexicon.SchemaVersion,
			PackID:         cfg.packID,
			LanguageTag:    "ja",
			ProfileVersion: "sora-ja-profile-v1",
			CostDomains:    []string{"azookey.logprob.f32"},
			Capabilities: map[string]bool{
				"pos_connection": true,
				"fallback":       true,
			},
			Sources: []lexicon.SourceRef{{
				SourceID: "azookey_dictionary_storage",
				Version:  cfg.sourceVersion,
				License:  aLicense,
				SHA256:   cfg.archiveSHA256,
				Role:     "public-source",
			}},
		},
		Entries: entries,
	}
	return lexicon.WritePack(irOut, pack)
}

func writeNaistIR(irOut string, cfg config, items []naistRawToken) error {
	entries := make([]lexicon.LexemeRecord, 0, len(items))
	for i, it := range items {
		l, r := int32(it.lid), int32(it.rid)
		entries = append(entries, lexicon.LexemeRecord{
			LexemeID:      fmt.Sprintf("naist:%d", i),
			SourceID:      "naist-jdic",
			SourceEntryID: fmt.Sprintf("row:%d", it.row),
			SourceOrder:   int64(it.row),
			RawReading:    it.rawReading,
			Surface:       it.surface,
			Reading:       it.reading,
			UnigramCost:   lexicon.IntCost(it.rawCost),
			CostDomain:    "naist-jdic.cost.i64",
			LeftClass:     &l,
			RightClass:    &r,
		})
	}
	pack := &lexicon.Pack{
		Manifest: lexicon.Manifest{
			SchemaVersion:  lexicon.SchemaVersion,
			PackID:         cfg.packID,
			LanguageTag:    "ja",
			ProfileVersion: "sora-ja-profile-v1",
			CostDomains:    []string{"naist-jdic.cost.i64"},
			Capabilities: map[string]bool{
				"pos_connection": true,
				"fallback":       true,
			},
			Sources: []lexicon.SourceRef{{
				SourceID: "naist-jdic",
				Version:  cfg.sourceVersion,
				License:  bLicense,
				SHA256:   cfg.archiveSHA256,
				Role:     "integer-reference",
			}},
		},
		Entries: entries,
	}
	return lexicon.WritePack(irOut, pack)
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

// countUniqueReadingsAndSurfaces computes unique reading/surface stats across
// finalized tokens (resolving derived kinds 1 and 2 back to their surfaces).
func countUniqueReadingsAndSurfaces(tokens []jadict.Token) (uniqueReadings, uniqueSurfaces int) {
	readings := make(map[string]struct{}, len(tokens)/2)
	surfaces := make(map[string]struct{}, len(tokens)/2)
	for _, t := range tokens {
		readings[t.Reading] = struct{}{}
		switch t.Kind {
		case 1:
			surfaces[t.Reading] = struct{}{}
		case 2:
			surfaces[kana.HiraganaToKatakana(t.Reading)] = struct{}{}
		default:
			surfaces[t.Surface] = struct{}{}
		}
	}
	return len(readings), len(surfaces)
}

// sortPackSources keeps manifest.Sources deterministic across supplement order.
func appendUniqueSources(base []ja.PackSource, extra []ja.PackSource) []ja.PackSource {
	seen := make(map[string]bool, len(base))
	out := append([]ja.PackSource(nil), base...)
	for _, s := range base {
		seen[s.ID] = true
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i].ID < extra[j].ID })
	for _, s := range extra {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	return out
}
