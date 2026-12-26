package imecore

// trigram.go — Clean-room 26^3 (17,576-bit = 2,200-byte = [275]uint64) Pinyin
// letter-trigram bitmaps derived at init() time from the open-source syllable
// inventory. Fits in L1 cache and provides O(1) anomaly detection, swap-23
// transposition detection, fast O(L) edit pre-filtering, and disjoint typo
// span localization for multi-typo sentence repair.

type trigramBitmap [275]uint64

var (
	strictTrigramBits   trigramBitmap // standard syllables + orthographic ü/v
	phoneticTrigramBits trigramBitmap // strict + phonetic typo rules & lu/nu->lv/nv
	fuzzyTrigramBits    trigramBitmap // strict + fuzzy initial/final rules
	allValidTrigramBits trigramBitmap // strict + phonetic + fuzzy
	swap23TrigramBits   trigramBitmap // (c1,c2,c3)=1 iff (c1,c3,c2) in strictTrigramBits
)

func trigramIdx(c1, c2, c3 byte) int {
	if c1 < 'a' || c1 > 'z' || c2 < 'a' || c2 > 'z' || c3 < 'a' || c3 > 'z' {
		return -1
	}
	return int(c1-'a')*676 + int(c2-'a')*26 + int(c3-'a')
}

func (b *trigramBitmap) set(c1, c2, c3 byte) {
	idx := trigramIdx(c1, c2, c3)
	if idx >= 0 {
		b[idx>>6] |= 1 << uint(idx&63)
	}
}

func (b *trigramBitmap) has(c1, c2, c3 byte) bool {
	idx := trigramIdx(c1, c2, c3)
	if idx < 0 {
		return false
	}
	return (b[idx>>6]>>uint(idx&63))&1 != 0
}

func (b *trigramBitmap) count() int {
	n := 0
	for _, w := range b {
		for x := w; x != 0; x &= x - 1 {
			n++
		}
	}
	return n
}

func buildTrigramBitmapFromSyllables(syls []string) trigramBitmap {
	var bm trigramBitmap
	var oneChar []string
	for _, s := range syls {
		if len(s) == 1 {
			oneChar = append(oneChar, s)
		}
		for i := 0; i+2 < len(s); i++ {
			bm.set(s[i], s[i+1], s[i+2])
		}
	}
	// Cross-boundary trigrams across any pair of syllables s1 + s2: only the
	// last 2 bytes of s1 and first 2 bytes of s2 can participate.
	tails := make(map[string]bool, 256)
	heads := make(map[string]bool, 256)
	for _, s := range syls {
		if len(s) >= 2 {
			tails[s[len(s)-2:]] = true
			heads[s[:2]] = true
		} else if len(s) == 1 {
			tails[s] = true
			heads[s] = true
		}
	}
	tailList := make([]string, 0, len(tails))
	for t := range tails {
		tailList = append(tailList, t)
	}
	headList := make([]string, 0, len(heads))
	for h := range heads {
		headList = append(headList, h)
	}
	for _, t := range tailList {
		for _, h := range headList {
			c := t + h
			for i := 0; i+2 < len(c); i++ {
				bm.set(c[i], c[i+1], c[i+2])
			}
		}
	}
	// 3-syllable chains where the middle syllable has length 1 (a, e, o).
	for _, t := range tailList {
		last := t[len(t)-1]
		for _, mid := range oneChar {
			m := mid[0]
			for _, h := range headList {
				bm.set(last, m, h[0])
			}
		}
	}
	return bm
}

func initTrigramBitmaps() {
	strictSet := make(map[string]bool, len(baseSyllables)+32)
	for _, s := range baseSyllables {
		strictSet[s] = true
	}
	for _, s := range orthographicUmlautSyllables {
		strictSet[s] = true
	}
	strictList := make([]string, 0, len(strictSet))
	for s := range strictSet {
		strictList = append(strictList, s)
	}
	strictTrigramBits = buildTrigramBitmapFromSyllables(strictList)

	// Generate inverse phonetic forms (e.g., *ng -> *gn/*mg, *un -> *uen, *iu -> *iou, *ui -> *uei)
	phoneticSet := make(map[string]bool, len(strictSet)+260)
	for s := range strictSet {
		phoneticSet[s] = true
		for _, inv := range inversePhoneticForms(s) {
			phoneticSet[inv] = true
		}
	}
	phoneticList := make([]string, 0, len(phoneticSet))
	for s := range phoneticSet {
		phoneticList = append(phoneticList, s)
	}
	phoneticTrigramBits = buildTrigramBitmapFromSyllables(phoneticList)

	// Generate fuzzy forms
	fuzzySet := make(map[string]bool, len(strictSet)+128)
	for s := range strictSet {
		fuzzySet[s] = true
		var inits [2]string
		ni := initialFuzzy(s, &inits)
		for i := 0; i < ni; i++ {
			fuzzySet[inits[i]] = true
		}
		var fins [2]string
		nf := finalFuzzy(s, &fins)
		for i := 0; i < nf; i++ {
			fuzzySet[fins[i]] = true
		}
	}
	fuzzyList := make([]string, 0, len(fuzzySet))
	for s := range fuzzySet {
		fuzzyList = append(fuzzyList, s)
	}
	fuzzyTrigramBits = buildTrigramBitmapFromSyllables(fuzzyList)

	allSet := make(map[string]bool, len(phoneticSet)+len(fuzzySet))
	for s := range phoneticSet {
		allSet[s] = true
	}
	for s := range fuzzySet {
		allSet[s] = true
		for _, inv := range inversePhoneticForms(s) {
			allSet[inv] = true
		}
	}
	allList := make([]string, 0, len(allSet))
	for s := range allSet {
		allList = append(allList, s)
	}
	allValidTrigramBits = buildTrigramBitmapFromSyllables(allList)

	// Swap-23 bitmap: bit(c1,c2,c3)=1 iff (c1,c3,c2) is a valid strict trigram.
	for c1 := byte('a'); c1 <= 'z'; c1++ {
		for c2 := byte('a'); c2 <= 'z'; c2++ {
			for c3 := byte('a'); c3 <= 'z'; c3++ {
				if strictTrigramBits.has(c1, c3, c2) {
					swap23TrigramBits.set(c1, c2, c3)
				}
			}
		}
	}
}

func inversePhoneticForms(s string) []string {
	var out []string
	if len(s) >= 3 && s[len(s)-2:] == "ng" {
		base := s[:len(s)-2]
		out = append(out, base+"gn", base+"mg")
	}
	if len(s) >= 3 && s[len(s)-2:] == "un" {
		out = append(out, s[:len(s)-2]+"uen")
	}
	if len(s) >= 3 && s[len(s)-2:] == "iu" {
		out = append(out, s[:len(s)-2]+"iou")
	}
	if len(s) >= 3 && s[len(s)-2:] == "ui" {
		out = append(out, s[:len(s)-2]+"uei")
	}
	switch s {
	case "wen":
		out = append(out, "uen")
	case "you":
		out = append(out, "iou")
	case "wei":
		out = append(out, "uei")
	case "lv":
		out = append(out, "lu")
	case "nv":
		out = append(out, "nu")
	}
	return out
}

func selectTrigramBitmap(enableFuzzy, enablePhoneticCor bool) *trigramBitmap {
	switch {
	case enableFuzzy && enablePhoneticCor:
		return &allValidTrigramBits
	case enablePhoneticCor:
		return &phoneticTrigramBits
	case enableFuzzy:
		return &fuzzyTrigramBits
	default:
		return &strictTrigramBits
	}
}

// IsValidPinyinTrigram reports whether (c1, c2, c3) can appear in any valid
// standard or orthographic-umlaut Mandarin Pinyin sequence.
func IsValidPinyinTrigram(c1, c2, c3 byte) bool {
	return strictTrigramBits.has(c1, c2, c3)
}

// IsSwap23ValidTrigram reports whether transposing the last two bytes (c2, c3)
// produces a valid Mandarin Pinyin trigram (c1, c3, c2).
func IsSwap23ValidTrigram(c1, c2, c3 byte) bool {
	return swap23TrigramBits.has(c1, c2, c3)
}

// allKeyTrigramsValid checks in O(len(keys)) with zero allocations whether every
// contiguous 3-letter window (not crossing apostrophes) is valid under the active
// phonetic/fuzzy configuration.
func allKeyTrigramsValid(keys string, enableFuzzy, enablePhoneticCor bool) bool {
	if len(keys) < 3 {
		return true
	}
	bm := selectTrigramBitmap(enableFuzzy, enablePhoneticCor)
	run := 0
	for i := 0; i < len(keys); i++ {
		ch := keys[i]
		if ch == '\'' || ch == ' ' {
			run = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			return false
		}
		run++
		if run >= 3 && !bm.has(keys[i-2], keys[i-1], ch) {
			return false
		}
	}
	return true
}

// trigramSpan records the first and last invalid-trigram start offsets [minIdx, maxIdx]
// within a cluster of impossible trigrams.
type trigramSpan struct {
	minIdx int
	maxIdx int
}

func isValidPinyinFinalByte(ch byte) bool {
	switch ch {
	case 'a', 'e', 'i', 'o', 'u', 'v', 'n', 'g', 'r':
		return true
	}
	return false
}

// findInvalidTrigramSpans returns clustered invalid-trigram start positions in keys,
// including trailing non-final consonants (such as 'w' at the end of "nihsoxiexiw")
// and splitting wide multi-syllable clusters (such as "jintisntisnqibucuo") into
// two local repair windows.
func findInvalidTrigramSpans(keys string, enableFuzzy, enablePhoneticCor bool) []trigramSpan {
	if len(keys) < 3 {
		return nil
	}
	bm := selectTrigramBitmap(enableFuzzy, enablePhoneticCor)
	var spans []trigramSpan
	push := func(start int) {
		if len(spans) > 0 && start <= spans[len(spans)-1].maxIdx+2 {
			spans[len(spans)-1].maxIdx = start
		} else {
			spans = append(spans, trigramSpan{minIdx: start, maxIdx: start})
		}
	}
	run := 0
	for i := 0; i < len(keys); i++ {
		ch := keys[i]
		if ch == '\'' || ch == ' ' {
			run = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			continue
		}
		run++
		if run >= 3 && !bm.has(keys[i-2], keys[i-1], ch) {
			push(i - 2)
		}
	}
	last := keys[len(keys)-1]
	if last >= 'a' && last <= 'z' && !isValidPinyinFinalByte(last) {
		push(len(keys) - 2)
	} else if len(keys) >= 3 && keys[len(keys)-2] == 'o' && last == 'n' {
		// No Mandarin Pinyin syllable ends in "-on" (only "-ong", e.g. "donxihenhaoyon").
		push(len(keys) - 2)
	}
	// If two consecutive syllables both have typos (e.g. "jintisntisnqibucuo"),
	// their invalid trigrams can chain into one wide span (width >= 4); split it
	// into its left and right sub-spans so 2-edit span repair can fix both.
	if len(spans) == 1 && spans[0].maxIdx-spans[0].minIdx >= 4 {
		s := spans[0]
		spans = []trigramSpan{
			{minIdx: s.minIdx, maxIdx: s.minIdx + 1},
			{minIdx: s.maxIdx - 1, maxIdx: s.maxIdx},
		}
	}
	return spans
}
