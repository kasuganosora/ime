package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

const (
	bWordOffset = int64(4381)
	bConnOffset = int64(8456)
	bLicense    = "BSD-3-Clause"
)

type naistStats struct {
	Rows                        int
	Tokens                      int
	UniqueReadings              int
	UniqueSurfaces              int
	RawReadingKeys              int
	NormalizedReadingKeys       int
	SkippedInvalidReading       int
	SkippedInvalidSurface       int
	SkippedInvalidCost          int
	SkippedInvalidClass         int
	EmptySurfaces               int
	ReadingWhitespaceNormalized int
	WordMinRaw                  int64
	WordMaxRaw                  int64
	WordNegative                int
	MatrixRows                  int
	MatrixCols                  int
	MatrixEntries               int
	MatrixMissing               int
	MatrixNegative              int
	MatrixMinRaw                int64
	MatrixMaxRaw                int64
	POSStrings                  int
	POSLeftRightEqual           bool
}

func eucJPReader(r io.Reader) io.Reader {
	return transform.NewReader(bufio.NewReaderSize(r, 1<<20), japanese.EUCJP.NewDecoder())
}

func validateDecodedText(s string, where string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s: invalid UTF-8 after EUC-JP decode", where)
	}
	if strings.ContainsRune(s, utf8.RuneError) {
		return fmt.Errorf("%s: strict EUC-JP decode produced U+FFFD", where)
	}
	return nil
}

func readEUCJPText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(eucJPReader(f))
	if err != nil {
		return "", err
	}
	s := string(data)
	if err := validateDecodedText(s, path); err != nil {
		return "", err
	}
	return s, nil
}

func parsePOSDefFile(path string) ([]string, error) {
	s, err := readEUCJPText(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(s, "\n")
	var out []string
	for lineNo, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		sp := strings.IndexByte(line, ' ')
		if sp <= 0 || sp == len(line)-1 {
			return nil, fmt.Errorf("%s:%d: malformed id definition", path, lineNo+1)
		}
		id, err := strconv.Atoi(line[:sp])
		if err != nil || id != len(out) {
			return nil, fmt.Errorf("%s:%d: expected id %d, got %q", path, lineNo+1, len(out), line[:sp])
		}
		feature := line[sp+1:]
		if !validPOSForWriter(feature) {
			return nil, fmt.Errorf("%s:%d: POS feature cannot be represented", path, lineNo+1)
		}
		out = append(out, feature)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no POS definitions", path)
	}
	return out, nil
}

func validPOSForWriter(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func loadNaistMatrix(path string) ([]uint16, naistStats, error) {
	var st naistStats
	f, err := os.Open(path)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, st, err
		}
		return nil, st, fmt.Errorf("matrix.def is empty")
	}
	head := strings.Fields(scanner.Text())
	if len(head) != 2 {
		return nil, st, fmt.Errorf("matrix.def: malformed dimensions line")
	}
	rows, err1 := strconv.Atoi(head[0])
	cols, err2 := strconv.Atoi(head[1])
	if err1 != nil || err2 != nil || rows <= 0 || cols <= 0 || rows > 65535 || cols > 65535 {
		return nil, st, fmt.Errorf("matrix.def: invalid dimensions %q", scanner.Text())
	}
	st.MatrixRows, st.MatrixCols = rows, cols
	const unset = 0xFFFF
	cells := make([]uint16, rows*cols)
	for i := range cells {
		cells[i] = unset
	}
	st.MatrixMinRaw = math.MaxInt64
	st.MatrixMaxRaw = math.MinInt64
	lineNo := 1
	for scanner.Scan() {
		lineNo++
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 {
			return nil, st, fmt.Errorf("matrix.def:%d: expected 3 fields", lineNo)
		}
		prev, err1 := strconv.Atoi(fields[0])
		cur, err2 := strconv.Atoi(fields[1])
		cost, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, st, fmt.Errorf("matrix.def:%d: malformed number", lineNo)
		}
		if prev < 0 || prev >= rows || cur < 0 || cur >= cols {
			return nil, st, fmt.Errorf("matrix.def:%d: class index out of range", lineNo)
		}
		enc := cost + bConnOffset
		if enc < 0 || enc > int64(conn.Invalid)-1 {
			return nil, st, fmt.Errorf("matrix.def:%d: cost %d cannot be encoded", lineNo, cost)
		}
		idx := prev*cols + cur
		if cells[idx] != unset {
			return nil, st, fmt.Errorf("matrix.def:%d: duplicate cell (%d,%d)", lineNo, prev, cur)
		}
		cells[idx] = uint16(enc)
		st.MatrixEntries++
		if cost < 0 {
			st.MatrixNegative++
		}
		if cost < st.MatrixMinRaw {
			st.MatrixMinRaw = cost
		}
		if cost > st.MatrixMaxRaw {
			st.MatrixMaxRaw = cost
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, st, err
	}
	for _, cell := range cells {
		if cell == unset {
			st.MatrixMissing++
		}
	}
	if st.MatrixMissing > 0 {
		return nil, st, fmt.Errorf("matrix.def: %d missing cells", st.MatrixMissing)
	}
	if rows != len(cells)/cols {
		return nil, st, fmt.Errorf("matrix.def: internal dimension mismatch")
	}
	return cells, st, nil
}

func loadNaistTokens(csvPath string, rows, cols int, posCount int) ([]jadict.Token, naistStats, error) {
	var st naistStats
	f, err := os.Open(csvPath)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	r := csv.NewReader(eucJPReader(f))
	r.FieldsPerRecord = 15
	// The fixed NAIST CSV embeds raw double quotes inside the unquoted XML
	// comment column (col14). Python's strict csv reader accepts this; Go's
	// encoding/csv needs LazyQuotes for the same interpretation. Field count
	// (15), UTF-8 validity, EUC-JP decode, and used columns remain strict.
	r.LazyQuotes = true
	r.ReuseRecord = false

	rawReadingKeys := make(map[string]bool)
	normalizedReadingKeys := make(map[string]bool)
	var tokens []jadict.Token
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, st, fmt.Errorf("naist-jdic.csv: %w", err)
		}
		st.Rows++
		for _, field := range record {
			if err := validateDecodedText(field, fmt.Sprintf("naist-jdic.csv row %d", st.Rows)); err != nil {
				return nil, st, err
			}
		}
		surface := record[0]
		if surface == "" {
			st.EmptySurfaces++
			st.SkippedInvalidSurface++
			continue
		}
		rawReading := record[11]
		reading, ok := ja.NormalizeReading(rawReading)
		if !ok || !validSourceText(reading) || reading == "" {
			st.SkippedInvalidReading++
			continue
		}
		rawReadingKeys[rawReading] = true
		normalizedReadingKeys[reading] = true
		if rawReading != reading && strings.ContainsFunc(rawReading, func(r rune) bool { return r == ' ' || r == '\u3000' || r == '\t' || r == '\r' || r == '\n' }) {
			st.ReadingWhitespaceNormalized++
		}
		if !validSourceText(surface) {
			st.SkippedInvalidSurface++
			continue
		}
		lid, err1 := strconv.Atoi(record[1])
		rid, err2 := strconv.Atoi(record[2])
		wordCost, err3 := strconv.ParseInt(record[3], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			st.SkippedInvalidCost++
			continue
		}
		if lid < 0 || lid >= cols || rid < 0 || rid >= rows || lid >= posCount || rid >= posCount {
			st.SkippedInvalidClass++
			continue
		}
		enc := wordCost + bWordOffset
		if enc < 0 || enc > int64(jadict.MaxCost) {
			st.SkippedInvalidCost++
			continue
		}
		if len(tokens) == 0 || wordCost < st.WordMinRaw {
			st.WordMinRaw = wordCost
		}
		if len(tokens) == 0 || wordCost > st.WordMaxRaw {
			st.WordMaxRaw = wordCost
		}
		if wordCost < 0 {
			st.WordNegative++
		}
		tokens = append(tokens, jadict.Token{
			Reading: reading,
			Surface: surface,
			Cost:    uint32(enc),
			Lid:     lid,
			Rid:     rid,
			Kind:    0,
		})
	}
	st.RawReadingKeys = len(rawReadingKeys)
	st.NormalizedReadingKeys = len(normalizedReadingKeys)
	st.Tokens = len(tokens)
	readingsWithTokens := make(map[string]bool)
	surfaces := make(map[string]bool)
	for _, t := range tokens {
		readingsWithTokens[t.Reading] = true
		surfaces[t.Surface] = true
	}
	st.UniqueReadings = len(readingsWithTokens)
	st.UniqueSurfaces = len(surfaces)
	st.POSLeftRightEqual = true
	return tokens, st, nil
}

func compileNaist(cfg config, stdout ioWriter) error {
	root := cfg.input
	csvPath := filepath.Join(root, "naist-jdic.csv")
	matrixPath := filepath.Join(root, "matrix.def")
	if _, err := os.Stat(csvPath); err != nil {
		return fmt.Errorf("NAIST-jdic source %q: %w", root, err)
	}
	left, err := parsePOSDefFile(filepath.Join(root, "left-id.def"))
	if err != nil {
		return err
	}
	right, err := parsePOSDefFile(filepath.Join(root, "right-id.def"))
	if err != nil {
		return err
	}
	if len(left) != len(right) {
		return fmt.Errorf("NAIST-jdic left/right POS table lengths differ (%d != %d)", len(left), len(right))
	}
	for i := range left {
		if left[i] != right[i] {
			return fmt.Errorf("NAIST-jdic left/right POS feature differs at id %d; v1 needs a shared POS table", i)
		}
	}
	cells, mstats, err := loadNaistMatrix(matrixPath)
	if err != nil {
		return err
	}
	if len(left) < mstats.MatrixRows || len(left) < mstats.MatrixCols {
		return fmt.Errorf("NAIST-jdic POS table %d smaller than matrix %dx%d", len(left), mstats.MatrixRows, mstats.MatrixCols)
	}
	tokens, tstats, err := loadNaistTokens(csvPath, mstats.MatrixRows, mstats.MatrixCols, len(left))
	if err != nil {
		return err
	}
	tstats.MatrixRows = mstats.MatrixRows
	tstats.MatrixCols = mstats.MatrixCols
	tstats.MatrixEntries = mstats.MatrixEntries
	tstats.MatrixNegative = mstats.MatrixNegative
	tstats.MatrixMinRaw = mstats.MatrixMinRaw
	tstats.MatrixMaxRaw = mstats.MatrixMaxRaw
	tstats.MatrixMissing = mstats.MatrixMissing
	tstats.POSStrings = len(left)
	tstats.POSLeftRightEqual = true
	if len(tokens) == 0 {
		return fmt.Errorf("NAIST-jdic produced no usable tokens")
	}
	licenseBytes, err := os.ReadFile(filepath.Join(root, "COPYING"))
	if err != nil {
		return fmt.Errorf("read NAIST-jdic COPYING: %w", err)
	}
	if err := os.MkdirAll(cfg.out, 0o755); err != nil {
		return err
	}
	if err := jadict.WriteFile(filepath.Join(cfg.out, "system.jadict"), tokens, left); err != nil {
		return fmt.Errorf("write system.jadict: %w", err)
	}
	if err := conn.WriteFile(filepath.Join(cfg.out, "conn.bin"), mstats.MatrixRows, mstats.MatrixCols, cells, conn.WriteOptions{}); err != nil {
		return fmt.Errorf("write conn.bin: %w", err)
	}
	if err := os.WriteFile(filepath.Join(cfg.out, "LICENSE.naist.txt"), licenseBytes, 0o644); err != nil {
		return err
	}
	var files []ja.PackFile
	for _, name := range []string{"system.jadict", "conn.bin", "LICENSE.naist.txt"} {
		sha, size, err := ja.SHA256File(filepath.Join(cfg.out, name))
		if err != nil {
			return err
		}
		files = append(files, ja.PackFile{Name: name, Bytes: size, SHA256: sha})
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
			Namespace:     "naist-jdic.pos.v1",
			MappingSHA256: mappingSHA256(left),
			Rows:          mstats.MatrixRows,
			Cols:          mstats.MatrixCols,
			RowIndex:      "prev_rid",
			ColIndex:      "cur_lid",
			BOSRid:        0,
			EOSPolicy:     "explicit",
			EOSLid:        0,
			InvalidCode:   conn.Invalid,
		},
		Costs: ja.PackCosts{
			Scale:           1,
			Rounding:        "identity",
			WordOffset:      bWordOffset,
			ConnOffset:      bConnOffset,
			ConnScale:       1,
			SourceDirection: "smaller_is_better",
		},
		Decoder: ja.PackDecoder{
			BaseEdgePenalty:   0,
			RuneLengthPenalty: 0,
			UnlistedFixed:     15000,
			UnlistedPerRune:   500,
			ConnUnlistedCost:  5000,
			MaxSegmentRunes:   24,
			MaxFallbackRunes:  32,
			MaxCandidates:     32,
			BOSRid:            0,
			UseEOS:            true,
			EOSLid:            0,
			Calibrated:        false,
		},
		Sources: []ja.PackSource{{
			ID:            "naist-jdic",
			Version:       cfg.sourceVersion,
			URL:           "https://deb.debian.org/debian/pool/main/m/mecab-naist-jdic/",
			License:       bLicense,
			ArchiveSHA256: cfg.archiveSHA256,
			Role:          "integer-reference",
		}},
		Files:        files,
		LicenseFiles: []string{"LICENSE.naist.txt"},
		Capabilities: map[string]bool{
			"pos_connection": true,
			"fallback":       true,
			"predict":        false,
		},
		BuildStats: map[string]any{
			"csv_rows":                      tstats.Rows,
			"tokens":                        tstats.Tokens,
			"unique_readings":               tstats.UniqueReadings,
			"unique_surfaces":               tstats.UniqueSurfaces,
			"raw_reading_keys":              tstats.RawReadingKeys,
			"normalized_reading_keys":       tstats.NormalizedReadingKeys,
			"skipped_invalid_reading":       tstats.SkippedInvalidReading,
			"skipped_invalid_surface":       tstats.SkippedInvalidSurface,
			"skipped_invalid_cost":          tstats.SkippedInvalidCost,
			"skipped_invalid_class":         tstats.SkippedInvalidClass,
			"empty_surfaces":                tstats.EmptySurfaces,
			"reading_whitespace_normalized": tstats.ReadingWhitespaceNormalized,
			"word_min_raw":                  tstats.WordMinRaw,
			"word_max_raw":                  tstats.WordMaxRaw,
			"word_negative":                 tstats.WordNegative,
			"matrix_rows":                   tstats.MatrixRows,
			"matrix_cols":                   tstats.MatrixCols,
			"matrix_entries":                tstats.MatrixEntries,
			"matrix_missing":                tstats.MatrixMissing,
			"matrix_negative":               tstats.MatrixNegative,
			"matrix_min_raw":                tstats.MatrixMinRaw,
			"matrix_max_raw":                tstats.MatrixMaxRaw,
			"pos_strings":                   tstats.POSStrings,
			"pos_left_right_equal":          tstats.POSLeftRightEqual,
		},
		Notes: []string{
			"NAIST-jdic is an integer-cost reference build. Its raw model is preserved with storage offsets, not input-method calibrated.",
			"EOS is explicit via connection column 0; decoder settings are initial and not calibrated.",
		},
	}
	if err := ja.WriteManifest(filepath.Join(cfg.out, "manifest.json"), manifest); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	fmt.Fprintf(stdout, "compiled NAIST-jdic: %d tokens, %d readings, %d surfaces, matrix %dx%d (%d entries)\n",
		tstats.Tokens, tstats.UniqueReadings, tstats.UniqueSurfaces, tstats.MatrixRows, tstats.MatrixCols, tstats.MatrixEntries)
	fmt.Fprintf(stdout, "raw rows=%d word_cost=[%d,%d] negative=%d matrix_cost=[%d,%d] negative=%d skipped(read=%d surface=%d cost=%d class=%d)\n",
		tstats.Rows, tstats.WordMinRaw, tstats.WordMaxRaw, tstats.WordNegative,
		tstats.MatrixMinRaw, tstats.MatrixMaxRaw, tstats.MatrixNegative,
		tstats.SkippedInvalidReading, tstats.SkippedInvalidSurface, tstats.SkippedInvalidCost, tstats.SkippedInvalidClass)
	return nil
}
