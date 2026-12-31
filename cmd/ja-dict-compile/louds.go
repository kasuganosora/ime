package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

const (
	azooKeyShardShift      = 11
	azooKeyEntriesPerShard = 1 << azooKeyShardShift
	azooKeyLocalMask       = azooKeyEntriesPerShard - 1
)

type trieStats struct {
	CharIDs        int
	TrieShards     int
	LoudsTxtShards int
	TrieNodes      int
	ShardSlots     int
	NonEmptyGroups int
	Records        int
	EmptySlots     int
}

type loudsTrie struct {
	chars          []byte
	onesBeforeZero []int
	nodes          int
}

func loadCharIDs(path string) (map[rune]byte, int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if !utf8.Valid(b) {
		return nil, 0, fmt.Errorf("charID file is invalid UTF-8")
	}
	runes := []rune(string(b))
	if len(runes) == 0 || len(runes) > 256 {
		return nil, 0, fmt.Errorf("charID count %d outside 1..256", len(runes))
	}
	m := make(map[rune]byte, len(runes))
	for i, r := range runes {
		if _, exists := m[r]; exists {
			return nil, 0, fmt.Errorf("duplicate character U+%04X in charID table", r)
		}
		m[r] = byte(i)
	}
	return m, len(runes), nil
}

func loadLoudsTrie(loudsPath, charsPath string, charCount int) (*loudsTrie, error) {
	chars, err := os.ReadFile(charsPath)
	if err != nil {
		return nil, err
	}
	if len(chars) < 2 || chars[0] != 0 || chars[1] != 0 {
		return nil, fmt.Errorf("%s: node character table has no root sentinels", charsPath)
	}
	for i, c := range chars {
		if int(c) >= charCount {
			return nil, fmt.Errorf("%s: node %d uses char id %d outside table %d", charsPath, i, c, charCount)
		}
	}
	nodes := len(chars) - 1 // root is index 1, index 0 is a sentinel
	if nodes <= 0 {
		return nil, fmt.Errorf("%s: no trie nodes", charsPath)
	}
	b, err := os.ReadFile(loudsPath)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || len(b)%8 != 0 {
		return nil, fmt.Errorf("%s: LOUDS length %d is not whole UInt64 words", loudsPath, len(b))
	}
	logicalBits := 2*nodes + 1
	wantWords := (logicalBits + 63) / 64
	if len(b)/8 != wantWords {
		return nil, fmt.Errorf("%s: %d words for %d nodes, want %d", loudsPath, len(b)/8, nodes, wantWords)
	}
	words := make([]uint64, len(b)/8)
	for i := range words {
		words[i] = binary.LittleEndian.Uint64(b[8*i : 8*i+8])
	}
	bitAt := func(i int) bool {
		return words[i/64]&(uint64(1)<<uint(63-i%64)) != 0
	}
	if !bitAt(0) || bitAt(1) {
		return nil, fmt.Errorf("%s: LOUDS does not start with root marker [1,0]", loudsPath)
	}
	// The builder pads every word with 1 bits after the logical bitstream.
	for i := logicalBits; i < len(words)*64; i++ {
		if !bitAt(i) {
			return nil, fmt.Errorf("%s: non-one padding bit at %d", loudsPath, i)
		}
	}
	ones := 0
	onesBeforeZero := make([]int, 0, nodes+1)
	for i := 0; i < logicalBits; i++ {
		if bitAt(i) {
			ones++
		} else {
			onesBeforeZero = append(onesBeforeZero, ones)
		}
	}
	if ones != nodes || len(onesBeforeZero) != nodes+1 {
		return nil, fmt.Errorf("%s: bit counts ones=%d zeros=%d for %d nodes", loudsPath, ones, len(onesBeforeZero), nodes)
	}
	if onesBeforeZero[0] != 1 {
		return nil, fmt.Errorf("%s: first zero does not follow the root marker", loudsPath)
	}
	trie := &loudsTrie{chars: chars, onesBeforeZero: onesBeforeZero, nodes: nodes}
	// Every node's child range must stay in the node table and must not repeat
	// a character ID (a repeated edge would make the trie ambiguous).
	for p := 1; p <= nodes; p++ {
		start, end, ok := trie.childRange(p)
		if !ok || start < 2 || end < start || end > nodes+1 {
			return nil, fmt.Errorf("%s: node %d has invalid child range [%d,%d)", loudsPath, p, start, end)
		}
		seen := make(map[byte]bool, end-start)
		for c := start; c < end; c++ {
			if int(c) >= len(chars) {
				return nil, fmt.Errorf("%s: child node %d outside character table", loudsPath, c)
			}
			id := chars[c]
			if seen[id] {
				return nil, fmt.Errorf("%s: node %d has duplicate child char id %d", loudsPath, p, id)
			}
			seen[id] = true
		}
	}
	return trie, nil
}

func (t *loudsTrie) childRange(node int) (start, end int, ok bool) {
	if t == nil || node < 1 || node > t.nodes || node >= len(t.onesBeforeZero) {
		return 0, 0, false
	}
	return t.onesBeforeZero[node-1] + 1, t.onesBeforeZero[node] + 1, true
}

func (t *loudsTrie) search(ids []byte) (int, bool) {
	if t == nil || len(ids) == 0 {
		return 0, false
	}
	node := 1
	for _, id := range ids {
		start, end, ok := t.childRange(node)
		if !ok {
			return 0, false
		}
		found := 0
		for c := start; c < end; c++ {
			if c >= len(t.chars) {
				return 0, false
			}
			if t.chars[c] == id {
				found = c
				break
			}
		}
		if found == 0 {
			return 0, false
		}
		node = found
	}
	return node, true
}

func escapedIdentifierForFirstRune(r rune) string {
	units := utf16.Encode([]rune{r})
	parts := make([]string, 0, len(units))
	for _, unit := range units {
		parts = append(parts, fmt.Sprintf("%04X", unit))
	}
	return "[" + strings.Join(parts, "_") + "]"
}

// loadAndValidateAzooKeyLouds validates the LOUDS trie, character table, and
// every .loudstxt3 shard in a SINGLE I/O pass, optionally extracting tokens
// (when extractTokens is true) and source-exact IR items (when collectIR is
// true, including azooKey's mid field rec[4:6]).
func loadAndValidateAzooKeyLouds(
	loudsDir string,
	rows, cols int,
	scale float64,
	codec ja.CostCodec,
	extractTokens bool,
	collectIR bool,
) ([]jadict.Token, []azooKeyIRItem, loudsStats, trieStats, error) {
	var st trieStats
	var ls loudsStats
	entries, err := os.ReadDir(loudsDir)
	if err != nil {
		return nil, nil, ls, st, err
	}
	var chidFile string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".chid") || strings.HasSuffix(entry.Name(), ".charID") {
			if chidFile != "" {
				return nil, nil, ls, st, fmt.Errorf("multiple charID files in %s", loudsDir)
			}
			chidFile = entry.Name()
		}
	}
	if chidFile == "" {
		return nil, nil, ls, st, fmt.Errorf("%s: charID.chid not found", loudsDir)
	}
	charIDs, charCount, err := loadCharIDs(filepath.Join(loudsDir, chidFile))
	if err != nil {
		return nil, nil, ls, st, err
	}
	st.CharIDs = charCount

	loudsFiles := make(map[string]string)
	charsFiles := make(map[string]string)
	var txtFiles []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".louds"):
			id := strings.TrimSuffix(name, ".louds")
			loudsFiles[id] = filepath.Join(loudsDir, name)
		case strings.HasSuffix(name, ".loudschars2"):
			id := strings.TrimSuffix(name, ".loudschars2")
			charsFiles[id] = filepath.Join(loudsDir, name)
		case strings.HasSuffix(name, ".loudstxt3"):
			txtFiles = append(txtFiles, name)
		}
	}
	if len(loudsFiles) == 0 || len(txtFiles) == 0 {
		return nil, nil, ls, st, fmt.Errorf("%s: incomplete trie shard set", loudsDir)
	}
	if len(loudsFiles) != len(charsFiles) {
		return nil, nil, ls, st, fmt.Errorf("%s: %d .louds vs %d .loudschars2", loudsDir, len(loudsFiles), len(charsFiles))
	}
	identifiers := make([]string, 0, len(loudsFiles))
	for id := range loudsFiles {
		if _, ok := charsFiles[id]; !ok {
			return nil, nil, ls, st, fmt.Errorf("%s: %s.louds has no .loudschars2", loudsDir, id)
		}
		identifiers = append(identifiers, id)
	}
	sort.Strings(identifiers)
	st.TrieShards = len(identifiers)
	// Longest-prefix match avoids accidental prefix collisions on hex identifiers.
	sort.Slice(identifiers, func(i, j int) bool {
		if len(identifiers[i]) != len(identifiers[j]) {
			return len(identifiers[i]) > len(identifiers[j])
		}
		return identifiers[i] < identifiers[j]
	})
	type txtShard struct {
		shard int
		name  string
	}
	shardsByIdentifier := make(map[string][]txtShard)
	for _, name := range txtFiles {
		stem := strings.TrimSuffix(name, ".loudstxt3")
		matched := ""
		for _, id := range identifiers {
			if strings.HasPrefix(stem, id) {
				matched = id
				break
			}
		}
		if matched == "" {
			return nil, nil, ls, st, fmt.Errorf("%s: cannot map %s to a .louds identifier", loudsDir, name)
		}
		rest := strings.TrimPrefix(stem, matched)
		shard, err := strconv.Atoi(rest)
		if err != nil || rest == "" || strconv.Itoa(shard) != rest || shard < 0 {
			return nil, nil, ls, st, fmt.Errorf("%s: invalid shard suffix %q", name, rest)
		}
		shardsByIdentifier[matched] = append(shardsByIdentifier[matched], txtShard{shard: shard, name: name})
	}
	sort.Strings(identifiers)

	rawReadings := make(map[string]bool)
	normalizedReadings := make(map[string]bool)
	var tokens []jadict.Token
	var irItems []azooKeyIRItem
	var order int64

	for _, id := range identifiers {
		shards := shardsByIdentifier[id]
		if len(shards) == 0 {
			return nil, nil, ls, st, fmt.Errorf("%s: trie %s has no .loudstxt3 shards", loudsDir, id)
		}
		sort.Slice(shards, func(i, j int) bool { return shards[i].shard < shards[j].shard })
		for i, sh := range shards {
			if sh.shard != i {
				return nil, nil, ls, st, fmt.Errorf("%s: trie %s shards are not contiguous at %d (got %d)", loudsDir, id, i, sh.shard)
			}
		}
		trie, err := loadLoudsTrie(loudsFiles[id], charsFiles[id], charCount)
		if err != nil {
			return nil, nil, ls, st, err
		}
		wantShards := (trie.nodes >> azooKeyShardShift) + 1
		if len(shards) != wantShards {
			return nil, nil, ls, st, fmt.Errorf("%s: trie %s has %d .loudstxt3 shards for %d nodes, want %d", loudsDir, id, len(shards), trie.nodes, wantShards)
		}
		st.TrieNodes += trie.nodes
		st.LoudsTxtShards += len(shards)
		ls.Files += len(shards)

		for _, sh := range shards {
			shardPath := filepath.Join(loudsDir, sh.name)
			b, err := os.ReadFile(shardPath)
			if err != nil {
				return nil, nil, ls, st, err
			}
			if len(b) < 2 {
				return nil, nil, ls, st, fmt.Errorf("%s: too short", sh.name)
			}
			groupCount := int(binary.LittleEndian.Uint16(b[0:2]))
			if groupCount != azooKeyEntriesPerShard {
				return nil, nil, ls, st, fmt.Errorf("%s: slot count %d, want %d", sh.name, groupCount, azooKeyEntriesPerShard)
			}
			headerSize := 2 + 4*groupCount
			if headerSize > len(b) {
				return nil, nil, ls, st, fmt.Errorf("%s: offset table truncated", sh.name)
			}
			offsets := make([]int, groupCount)
			for i := range offsets {
				offsets[i] = int(binary.LittleEndian.Uint32(b[2+4*i : 6+4*i]))
				if offsets[i] < headerSize || offsets[i] > len(b) {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d offset %d out of range", sh.name, i, offsets[i])
				}
				if i > 0 && offsets[i] < offsets[i-1] {
					return nil, nil, ls, st, fmt.Errorf("%s: slot offsets decrease at %d", sh.name, i)
				}
			}
			for slot := 0; slot < groupCount; slot++ {
				start := offsets[slot]
				end := len(b)
				if slot+1 < groupCount {
					end = offsets[slot+1]
				}
				if end < start {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d end before start", sh.name, slot)
				}
				st.ShardSlots++
				ls.GroupsTotal++
				if start == end {
					st.EmptySlots++
					continue
				}
				if end-start < 2 {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d too short", sh.name, slot)
				}
				m := int(binary.LittleEndian.Uint16(b[start : start+2]))
				if m == 0 {
					if end-start != 2 {
						return nil, nil, ls, st, fmt.Errorf("%s: slot %d has trailing bytes after empty count", sh.name, slot)
					}
					st.EmptySlots++
					continue
				}
				cut := start + 2 + 10*m
				if cut > end {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d records exceed payload", sh.name, slot)
				}
				text := b[cut:end]
				if !utf8.Valid(text) {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d has invalid UTF-8 text", sh.name, slot)
				}
				fields := strings.Split(string(text), "\t")
				if len(fields) != m+1 || fields[0] == "" {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d has malformed ruby/text fields", sh.name, slot)
				}
				ruby := fields[0]
				ids := make([]byte, 0, len([]rune(ruby)))
				for _, r := range ruby {
					cid, ok := charIDs[r]
					if !ok {
						return nil, nil, ls, st, fmt.Errorf("%s: slot %d ruby contains unmapped character U+%04X", sh.name, slot, r)
					}
					ids = append(ids, cid)
				}
				nodeIndex, ok := trie.search(ids)
				if !ok {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d ruby %q is unreachable in LOUDS", sh.name, slot, ruby)
				}
				expected := (sh.shard << azooKeyShardShift) | slot
				if nodeIndex != expected {
					return nil, nil, ls, st, fmt.Errorf("%s: slot %d maps to trie node %d, want %d", sh.name, slot, nodeIndex, expected)
				}
				first, _ := utf8.DecodeRuneInString(ruby)
				if wantID := escapedIdentifierForFirstRune(first); wantID != id {
					return nil, nil, ls, st, fmt.Errorf("%s: first character %q maps to %s, file belongs to %s", sh.name, first, wantID, id)
				}
				st.NonEmptyGroups++
				st.Records += m
				ls.GroupsNonEmpty++
				ls.RawRecords += m

				if !extractTokens {
					continue
				}
				reading, ok := ja.NormalizeReading(ruby)
				if !ok || !validSourceText(ruby) || !validSourceText(reading) {
					ls.SkippedInvalidReading++
					continue
				}
				rawReadings[ruby] = true
				normalizedReadings[reading] = true
				for i := 0; i < m; i++ {
					rec := b[start+2+10*i : start+2+10*i+10]
					l := int(binary.LittleEndian.Uint16(rec[0:2]))
					r := int(binary.LittleEndian.Uint16(rec[2:4]))
					mid := binary.LittleEndian.Uint16(rec[4:6])
					score := math.Float32frombits(binary.LittleEndian.Uint32(rec[6:10]))
					if mid != 0 {
						ls.NonZeroMidCount++
					}
					q, err := quantizeScore(score, scale)
					if err != nil {
						ls.SkippedInvalidScore++
						continue
					}
					encCost, err := codec.EncodeWord(q)
					if err != nil {
						ls.SkippedInvalidScore++
						continue
					}
					if l < 0 || l >= cols || r < 0 || r >= rows {
						ls.SkippedInvalidClass++
						continue
					}
					word := fields[i+1]
					if word == "" {
						ls.EmptySurfaces++
						word = ruby
					}
					if !validSourceText(word) {
						ls.SkippedInvalidSurface++
						continue
					}
					tokens = append(tokens, jadict.Token{
						Reading: reading,
						Surface: word,
						Cost:    encCost,
						Lid:     l,
						Rid:     r,
						Kind:    0,
					})
					if collectIR {
						irItems = append(irItems, azooKeyIRItem{
							RawReading: ruby,
							Reading:    reading,
							Surface:    word,
							Lid:        int32(l),
							Rid:        int32(r),
							Mid:        mid,
							RawScore:   score,
							Order:      order,
						})
						order++
					}
					if len(tokens) == 1 || q < ls.WordMinQuantized {
						ls.WordMinQuantized = q
					}
					if q > ls.WordMaxQuantized {
						ls.WordMaxQuantized = q
					}
				}
			}
		}
	}
	if extractTokens {
		ls.RawReadingKeys = len(rawReadings)
		ls.NormalizedReadingKeys = len(normalizedReadings)
		ls.Tokens = len(tokens)
		ls.UniqueReadings, ls.UniqueSurfaces = countUniqueReadingsAndSurfaces(tokens)
	}
	return tokens, irItems, ls, st, nil
}

func validateAzooKeyTrie(loudsDir string) (trieStats, error) {
	_, _, _, st, err := loadAndValidateAzooKeyLouds(loudsDir, 0, 0, 1, ja.CostCodec{}, false, false)
	return st, err
}

func parseAzooKeyLouds(loudsDir string, rows, cols int, scale float64) ([]jadict.Token, loudsStats, error) {
	tokens, _, ls, _, err := loadAndValidateAzooKeyLouds(loudsDir, rows, cols, scale, ja.CostCodec{ConnScale: 1}, true, false)
	return tokens, ls, err
}
