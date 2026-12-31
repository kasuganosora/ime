// Command ja-dict-compile builds a Sora Japanese JDCT v1 dictionary,
// IMCN v1 connection matrix and manifest from a pinned public source, with
// optional supplementary overlay lexicons (TSV or tools/lexicon IR packs) and
// optional IR export.
package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
	"github.com/kasuganosora/ime/tools/lexicon"
)

const (
	builderVersion = "sora-ja-dict-compile/0.2"
	aCommit        = "4d418525b090cf49c219819d05a7e3cc2a4346eb"
	aArchiveSHA256 = "9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026"
	aLicense       = "Apache-2.0"
	// Dev-only calibration (docs/ja-quality-gate.md): UnlistedFixed=16000 keeps
	// short unknown katakana loanwords intact, while UnlistedPerRune=1400 and
	// MaxFallbackRunes=16 prevent long multi-clause sentences (25+ runes) from
	// collapsing into a single unlisted katakana span.
	aUnlistedFixed    = 16000
	aUnlistedPerRune  = 1400
	aMaxFallbackRunes = 16
	bVersion          = "0.6.3.b-20111013"
	bArchiveSHA256    = "cb37700dc9a77b953f2bf3b15b49cfecd67848530a2cf8abcb09b594ca5628cc"
	bPackID           = "sora-ja-open-naist-0.6.3b"
)

type config struct {
	source        string
	input         string
	out           string
	packID        string
	sourceVersion string
	archiveSHA256 string
	scale         float64
	supplements   []string
	irOut         string
	maxSkipRatio  float64
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ja-dict-compile:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout ioWriter) error {
	fs := flag.NewFlagSet("ja-dict-compile", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	source := fs.String("source", "azookey", "public source profile (azookey or naist)")
	input := fs.String("input", "", "extracted source directory")
	out := fs.String("out", "", "output pack directory")
	packID := fs.String("pack-id", "", "manifest pack_id (source-specific default)")
	version := fs.String("source-version", "", "source snapshot commit/version (source-specific default)")
	archiveSHA := fs.String("archive-sha256", "", "source archive SHA-256 (source-specific default)")
	scale := fs.Float64("scale", 0, "negated-score quantization scale (azookey default 500; naist fixed at 1)")
	irOut := fs.String("ir-out", "", "optional output directory for canonical tools/lexicon IR pack")
	maxSkipRatio := fs.Float64("max-skip-ratio", defaultMaxSkipRatio, "maximum allowed skipped-record ratio before aborting (0..1)")
	var supplements stringListFlag
	fs.Var(&supplements, "supplement", "optional supplementary lexicon TSV file or tools/lexicon IR pack directory (repeatable or comma-separated)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *input == "" || *out == "" {
		return fmt.Errorf("both -input and -out are required")
	}
	switch *source {
	case "azookey":
		if *packID == "" {
			*packID = "sora-ja-open-azookey-" + aCommit[:12]
		}
		if *version == "" {
			*version = aCommit
		}
		if *archiveSHA == "" {
			*archiveSHA = aArchiveSHA256
		}
		if *scale == 0 {
			*scale = 500
		}
	case "naist":
		if *packID == "" {
			*packID = bPackID
		}
		if *version == "" {
			*version = bVersion
		}
		if *archiveSHA == "" {
			*archiveSHA = bArchiveSHA256
		}
		if *scale == 0 {
			*scale = 1
		}
		if *scale != 1 {
			return fmt.Errorf("naist-jdic keeps integer costs and requires -scale 1")
		}
	default:
		return fmt.Errorf("unsupported source profile %q (use azookey or naist)", *source)
	}
	if *scale <= 0 || math.IsNaN(*scale) || math.IsInf(*scale, 0) {
		return fmt.Errorf("invalid scale %v", *scale)
	}
	if *maxSkipRatio <= 0 || *maxSkipRatio > 1 || math.IsNaN(*maxSkipRatio) {
		return fmt.Errorf("invalid -max-skip-ratio %v (must be in (0, 1])", *maxSkipRatio)
	}
	if *archiveSHA != "" {
		if len(*archiveSHA) != 64 || strings.ToLower(*archiveSHA) != *archiveSHA {
			return fmt.Errorf("archive SHA-256 must be 64 lowercase hex digits")
		}
		if _, err := hex.DecodeString(*archiveSHA); err != nil {
			return err
		}
	}
	cfg := config{
		source: *source, input: *input, out: *out, packID: *packID,
		sourceVersion: *version, archiveSHA256: *archiveSHA, scale: *scale,
		supplements: supplements, irOut: *irOut, maxSkipRatio: *maxSkipRatio,
	}
	switch cfg.source {
	case "azookey":
		return compileAzooKey(cfg, stdout)
	default:
		return compileNaist(cfg, stdout)
	}
}

// ioWriter avoids importing io in callers just for testable output.
type ioWriter interface {
	Write([]byte) (int, error)
}

type loudsStats struct {
	Files                 int
	GroupsTotal           int
	GroupsNonEmpty        int
	RawRecords            int
	EmptySurfaces         int
	SkippedInvalidReading int
	SkippedInvalidSurface int
	SkippedInvalidScore   int
	SkippedInvalidClass   int
	NonZeroMidCount       int
	RawReadingKeys        int
	NormalizedReadingKeys int
	Tokens                int
	UniqueReadings        int
	UniqueSurfaces        int
	WordMinQuantized      int64
	WordMaxQuantized      int64
}

type matrixStats struct {
	Rows           int
	Cols           int
	Pairs          int
	DefaultRows    int
	MissingDefault int
	RawScoreMin    float32
	RawScoreMax    float32
	MinQuantized   int64
	MaxQuantized   int64
	Invalid        int
}

type cbRow struct {
	id     int
	def    uint16
	values map[int]uint16
}

func validSourceText(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	units := 0
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
		if r <= 0xFFFF {
			units++
		} else {
			units += 2
		}
	}
	return units > 0 && units <= 255
}

func quantizeScore(score float32, scale float64) (int64, error) {
	return ja.QuantizeNegatedFloat32(score, scale)
}

func findAzooKeyRoots(input string) (root, dictDir string, err error) {
	input = filepath.Clean(input)
	if st, e := os.Stat(filepath.Join(input, "Dictionary", "louds")); e == nil && st.IsDir() {
		return input, filepath.Join(input, "Dictionary"), nil
	}
	if st, e := os.Stat(filepath.Join(input, "louds")); e == nil && st.IsDir() {
		return filepath.Dir(input), input, nil
	}
	return "", "", fmt.Errorf("input %q has neither Dictionary/louds nor louds/", input)
}

func loadAzooKeyMatrix(cbDir string, scale float64) ([]uint16, int, int, matrixStats, error) {
	var ms matrixStats
	ms.RawScoreMin = float32(math.Inf(1))
	ms.RawScoreMax = float32(math.Inf(-1))
	codec := ja.CostCodec{ConnScale: 1}
	entries, err := os.ReadDir(cbDir)
	if err != nil {
		return nil, 0, 0, ms, err
	}
	var rows []cbRow
	ids := make(map[int]bool)
	maxLCID := -1
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".binary") {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ".binary")
		id, err := strconv.Atoi(stem)
		if err != nil || id < 0 || strconv.Itoa(id) != stem {
			return nil, 0, 0, ms, fmt.Errorf("cb: unexpected matrix file name %q", entry.Name())
		}
		if ids[id] {
			return nil, 0, 0, ms, fmt.Errorf("cb: duplicate row %d", id)
		}
		ids[id] = true
		b, err := os.ReadFile(filepath.Join(cbDir, entry.Name()))
		if err != nil {
			return nil, 0, 0, ms, err
		}
		if len(b)%8 != 0 || len(b) == 0 {
			return nil, 0, 0, ms, fmt.Errorf("cb: row %d has invalid byte length %d", id, len(b))
		}
		defSet := false
		row := cbRow{id: id, values: make(map[int]uint16)}
		for p := 0; p < len(b); p += 8 {
			key := int(int32(binary.LittleEndian.Uint32(b[p : p+4])))
			score := math.Float32frombits(binary.LittleEndian.Uint32(b[p+4 : p+8]))
			if score < ms.RawScoreMin {
				ms.RawScoreMin = score
			}
			if score > ms.RawScoreMax {
				ms.RawScoreMax = score
			}
			q, err := quantizeScore(score, scale)
			if err != nil {
				return nil, 0, 0, ms, fmt.Errorf("cb: row %d key %d: %w", id, key, err)
			}
			enc, err := codec.EncodeConn(q)
			if err != nil {
				return nil, 0, 0, ms, fmt.Errorf("cb: row %d key %d: %w", id, key, err)
			}
			if q < ms.MinQuantized || ms.Pairs == 0 {
				ms.MinQuantized = q
			}
			if q > ms.MaxQuantized || ms.Pairs == 0 {
				ms.MaxQuantized = q
			}
			ms.Pairs++
			if key == -1 {
				if defSet {
					return nil, 0, 0, ms, fmt.Errorf("cb: row %d has duplicate default", id)
				}
				defSet = true
				row.def = uint16(enc)
				continue
			}
			if key < 0 {
				return nil, 0, 0, ms, fmt.Errorf("cb: row %d has negative key %d", id, key)
			}
			if _, exists := row.values[key]; exists {
				return nil, 0, 0, ms, fmt.Errorf("cb: row %d has duplicate key %d", id, key)
			}
			row.values[key] = uint16(enc)
			if key > maxLCID {
				maxLCID = key
			}
		}
		if !defSet {
			ms.MissingDefault++
			return nil, 0, 0, ms, fmt.Errorf("cb: row %d has no -1 default", id)
		}
		ms.DefaultRows++
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, 0, 0, ms, fmt.Errorf("cb: no matrix rows")
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].id < rows[j].id })
	if rows[0].id != 0 || rows[len(rows)-1].id != len(rows)-1 {
		return nil, 0, 0, ms, fmt.Errorf("cb: row ids are not contiguous 0..%d", len(rows)-1)
	}
	for i, row := range rows {
		if row.id != i {
			return nil, 0, 0, ms, fmt.Errorf("cb: missing row %d", i)
		}
	}
	rsize := len(rows)
	lsize := rsize
	if maxLCID+1 > lsize {
		lsize = maxLCID + 1
	}
	if rsize > 0xFFFF || lsize > 0xFFFF {
		return nil, 0, 0, ms, fmt.Errorf("cb: dimensions %dx%d exceed u16", rsize, lsize)
	}
	cells := make([]uint16, rsize*lsize)
	for r, row := range rows {
		base := r * lsize
		for c := 0; c < lsize; c++ {
			cells[base+c] = row.def
		}
		for c, q := range row.values {
			if c >= lsize {
				return nil, 0, 0, ms, fmt.Errorf("cb: row %d key %d outside columns", r, c)
			}
			cells[base+c] = q
		}
	}
	ms.Rows, ms.Cols = rsize, lsize
	for _, v := range cells {
		if v == conn.Invalid {
			ms.Invalid++
		}
	}
	return cells, rsize, lsize, ms, nil
}

func mappingSHA256(posStrings []string) string {
	h := sha256.New()
	for i, s := range posStrings {
		fmt.Fprintf(h, "%d\t%s\n", i, s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func compileAzooKey(cfg config, stdout ioWriter) error {
	root, dictDir, err := findAzooKeyRoots(cfg.input)
	if err != nil {
		return err
	}
	licensePath := filepath.Join(root, "LICENSE")
	licenseBytes, err := os.ReadFile(licensePath)
	if err != nil {
		return fmt.Errorf("read source LICENSE: %w", err)
	}
	cells, rows, cols, mstats, err := loadAzooKeyMatrix(filepath.Join(dictDir, "cb"), cfg.scale)
	if err != nil {
		return err
	}
	codec := ja.CostCodec{ConnScale: 1}
	// Single-pass LOUDS trie validation + .loudstxt3 extraction (halving disk I/O).
	tokens, irItems, lstats, tstats, err := loadAndValidateAzooKeyLouds(
		filepath.Join(dictDir, "louds"),
		rows, cols, cfg.scale, codec, true, cfg.irOut != "",
	)
	if err != nil {
		return fmt.Errorf("validate azooKey trie: %w", err)
	}
	if len(tokens) == 0 {
		return fmt.Errorf("no valid dictionary tokens were produced")
	}
	skipped := lstats.SkippedInvalidReading + lstats.SkippedInvalidSurface + lstats.SkippedInvalidScore + lstats.SkippedInvalidClass
	if err := checkSkipRatio(lstats.RawRecords, skipped, cfg.maxSkipRatio); err != nil {
		return fmt.Errorf("azooKey: %w", err)
	}

	maxID := rows
	if cols > maxID {
		maxID = cols
	}
	posStrings := make([]string, 0, maxID)
	for i := 0; i < maxID; i++ {
		posStrings = append(posStrings, fmt.Sprintf("azooKey.CID.%d", i))
	}

	posIdx := lexicon.BuildTargetPOSIndex("azookey.cid.v1", posStrings, rows, cols)
	suppTokens, suppSources, err := loadSupplements(cfg.supplements, posIdx, codec, cfg.scale)
	if err != nil {
		return err
	}
	if len(suppTokens) > 0 {
		tokens = append(tokens, suppTokens...)
	}

	tokens, optStats := optimizeTokens(tokens)
	optStats.SupplementTokens = len(suppTokens)
	lstats.Tokens = len(tokens)
	lstats.UniqueReadings, lstats.UniqueSurfaces = countUniqueReadingsAndSurfaces(tokens)

	eosLid := 1316
	if eosLid >= cols {
		eosLid = cols - 1
	}

	manifest := &ja.PackManifest{
		SchemaVersion:  ja.PackSchemaVersion,
		PackID:         cfg.packID,
		Variant:        "sora-ja-open",
		LanguageTag:    "ja",
		ProfileVersion: "sora-ja-profile-v1",
		BuilderVersion: builderVersion,
		Encoding:       ja.PackEncoding{JadictVersion: jadict.Version, ConnVersion: conn.Version},
		Connection: ja.PackConnection{
			Namespace:     "azookey.cid.v1",
			MappingSHA256: mappingSHA256(posStrings),
			Rows:          rows,
			Cols:          cols,
			RowIndex:      "prev_rid",
			ColIndex:      "cur_lid",
			BOSRid:        0,
			EOSPolicy:     "none",
			EOSLid:        eosLid,
			InvalidCode:   conn.Invalid,
		},
		Costs: ja.PackCosts{
			Scale:           cfg.scale,
			Rounding:        "round_to_even",
			WordOffset:      0,
			ConnOffset:      0,
			ConnScale:       1,
			SourceDirection: "higher_is_better",
		},
		Decoder: ja.PackDecoder{
			BaseEdgePenalty:   0,
			RuneLengthPenalty: 0,
			UnlistedFixed:     aUnlistedFixed,
			UnlistedPerRune:   aUnlistedPerRune,
			ConnUnlistedCost:  5000,
			MaxSegmentRunes:   24,
			MaxFallbackRunes:  aMaxFallbackRunes,
			MaxCandidates:     32,
			BOSRid:            0,
			UseEOS:            false,
			EOSLid:            eosLid,
			Calibrated:        true,
		},
		Sources: appendUniqueSources([]ja.PackSource{{
			ID:            "azookey_dictionary_storage",
			Version:       cfg.sourceVersion,
			URL:           "https://github.com/azooKey/azooKey_dictionary_storage/tree/" + cfg.sourceVersion,
			License:       aLicense,
			ArchiveSHA256: cfg.archiveSHA256,
			Role:          "public-source",
		}}, suppSources),
		Capabilities: map[string]bool{
			"pos_connection": true,
			"fallback":       true,
			"predict":        false,
		},
		BuildStats: map[string]any{
			"loudstxt3_files":           lstats.Files,
			"groups_total":              lstats.GroupsTotal,
			"groups_non_empty":          lstats.GroupsNonEmpty,
			"raw_records":               lstats.RawRecords,
			"empty_surfaces_backfilled": lstats.EmptySurfaces,
			"non_zero_mid_records":      lstats.NonZeroMidCount,
			"supplement_tokens":         optStats.SupplementTokens,
			"deduplicated_tokens":       optStats.DeduplicatedTokens,
			"kind_hiragana_tokens":      optStats.KindHiraganaTokens,
			"kind_katakana_tokens":      optStats.KindKatakanaTokens,
			"tokens":                    lstats.Tokens,
			"unique_readings":           lstats.UniqueReadings,
			"unique_surfaces":           lstats.UniqueSurfaces,
			"raw_reading_keys":          lstats.RawReadingKeys,
			"normalized_reading_keys":   lstats.NormalizedReadingKeys,
			"skipped_invalid_reading":   lstats.SkippedInvalidReading,
			"skipped_invalid_surface":   lstats.SkippedInvalidSurface,
			"skipped_invalid_score":     lstats.SkippedInvalidScore,
			"skipped_invalid_class":     lstats.SkippedInvalidClass,
			"word_quantized_min":        lstats.WordMinQuantized,
			"word_quantized_max":        lstats.WordMaxQuantized,
			"matrix_rows":               mstats.Rows,
			"matrix_cols":               mstats.Cols,
			"matrix_rows_with_default":  mstats.DefaultRows,
			"matrix_raw_pairs":          mstats.Pairs,
			"matrix_raw_score_min":      mstats.RawScoreMin,
			"matrix_raw_score_max":      mstats.RawScoreMax,
			"matrix_quantized_min":      mstats.MinQuantized,
			"matrix_quantized_max":      mstats.MaxQuantized,
			"matrix_invalid_cells":      mstats.Invalid,
			"trie_char_ids":             tstats.CharIDs,
			"trie_shards":               tstats.TrieShards,
			"trie_loudstxt3_shards":     tstats.LoudsTxtShards,
			"trie_nodes":                tstats.TrieNodes,
			"trie_shard_slots":          tstats.ShardSlots,
			"trie_non_empty_groups":     tstats.NonEmptyGroups,
			"trie_records":              tstats.Records,
			"trie_empty_slots":          tstats.EmptySlots,
		},
		Notes: []string{
			"Built from a pinned public azooKey data snapshot. Review upstream composition notices before release.",
			"Decoder calibration used the frozen v1 dev split (unlisted_fixed=16000, unlisted_per_rune=1400, max_fallback_runes=16); the holdout gate passed. See docs/ja-quality-gate.md.",
		},
	}

	if err := emitPack(packEmitSpec{
		OutDir:       cfg.out,
		Tokens:       tokens,
		POSStrings:   posStrings,
		MatrixRows:   rows,
		MatrixCols:   cols,
		MatrixCells:  cells,
		LicenseName:  "LICENSE.azookey.txt",
		LicenseBytes: licenseBytes,
		Manifest:     manifest,
	}); err != nil {
		return err
	}

	if cfg.irOut != "" {
		if err := writeAzooKeyIR(cfg.irOut, cfg, irItems); err != nil {
			return fmt.Errorf("write IR pack: %w", err)
		}
	}

	fmt.Fprintf(stdout, "compiled %d tokens (dedup=%d, hira=%d, kata=%d, supp=%d), %d readings, %d surfaces into %s (rows=%d cols=%d, invalid=%d)\n",
		lstats.Tokens, optStats.DeduplicatedTokens, optStats.KindHiraganaTokens, optStats.KindKatakanaTokens, optStats.SupplementTokens,
		lstats.UniqueReadings, lstats.UniqueSurfaces, cfg.out, rows, cols, mstats.Invalid)
	fmt.Fprintf(stdout, "raw records=%d groups=%d empty_surface=%d skipped(read=%d surface=%d score=%d class=%d)\n",
		lstats.RawRecords, lstats.GroupsNonEmpty, lstats.EmptySurfaces, lstats.SkippedInvalidReading,
		lstats.SkippedInvalidSurface, lstats.SkippedInvalidScore, lstats.SkippedInvalidClass)
	fmt.Fprintf(stdout, "trie char_ids=%d shards=%d loudstxt3_shards=%d nodes=%d slots=%d non_empty=%d records=%d empty_slots=%d\n",
		tstats.CharIDs, tstats.TrieShards, tstats.LoudsTxtShards, tstats.TrieNodes,
		tstats.ShardSlots, tstats.NonEmptyGroups, tstats.Records, tstats.EmptySlots)
	return nil
}
