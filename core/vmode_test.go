package imecore

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func resignIMCRv1Header(b []byte) []byte {
	sum := imcrHeaderChecksum(b[:imcrHeaderSize])
	binary.LittleEndian.PutUint64(b[48:56], sum)
	return b
}

func buildMinimalIMCR(t *testing.T) []byte {
	t.Helper()
	// Syllables (sorted): 0="ao", 1="huo", 2="yan"
	var sec0 []byte
	for _, s := range []string{"ao", "huo", "yan"} {
		sec0 = append(sec0, byte(len(s)))
		sec0 = append(sec0, s...)
	}

	// Comp 0: '火' (U+706B), primarySyl=1 ("huo"), strokeLen=4
	var sec1 []byte
	sec1 = binary.LittleEndian.AppendUint32(sec1, uint32('火'))
	sec1 = binary.LittleEndian.AppendUint16(sec1, 1)
	sec1 = binary.LittleEndian.AppendUint16(sec1, imcrNoSyl)
	sec1 = binary.LittleEndian.AppendUint16(sec1, imcrNoSyl)
	sec1 = append(sec1, 0, byte(4<<1))

	// ToneBlob: "yán" (0..4), "yàn" (4..8), "āo" (8..11)
	t0, t1, t2 := "yán", "yàn", "āo"
	sec3 := []byte(t0 + t1 + t2)

	// StrokeBlob: "nppnnppnnppn" (12B), "szszh" (5B)
	sYan3 := "nppnnppnnppn"
	sAo := "szszh"
	sec4 := []byte(sYan3 + sAo)

	// Char 0: '炎' cost=1031 learn=2("yan") tone=t0 stroke=sYan3[:8] in8105=1
	// Char 1: '焱' cost=1229 learn=2("yan") tone=t1 stroke=sYan3 in8105=1
	// Char 2: '凹' cost=1184 learn=0("ao")  tone=t2 stroke=sAo   in8105=1 strokeTarget=1
	var sec2 []byte
	appendChar := func(r rune, cost, learn uint16, toff, tlen, soff, slen uint32, in8105, target bool) {
		tref := (toff & 0x00FFFFFF) | (tlen << 24)
		sref := (soff & 0x00FFFFFF) | ((slen & 0x3F) << 24)
		if in8105 {
			sref |= 1 << 30
		}
		if target {
			sref |= 1 << 31
		}
		sec2 = binary.LittleEndian.AppendUint32(sec2, uint32(r))
		sec2 = binary.LittleEndian.AppendUint16(sec2, cost)
		sec2 = binary.LittleEndian.AppendUint16(sec2, learn)
		sec2 = binary.LittleEndian.AppendUint32(sec2, tref)
		sec2 = binary.LittleEndian.AppendUint32(sec2, sref)
	}
	appendChar('炎', 1031, 2, 0, uint32(len(t0)), 0, 8, true, false)
	appendChar('焱', 1229, 2, uint32(len(t0)), uint32(len(t1)), 0, 12, true, false)
	appendChar('凹', 1184, 0, uint32(len(t0)+len(t1)), uint32(len(t2)), uint32(len(sYan3)), uint32(len(sAo)), true, true)

	// StrokeIndex (sorted lexicographically: "nppnnppn" < "nppnnppnnppn" < "szszh")
	var sec5 []byte
	appendStroke := func(soff, slen, cidx uint32) {
		sec5 = binary.LittleEndian.AppendUint32(sec5, (soff&0x00FFFFFF)|(slen<<24))
		sec5 = binary.LittleEndian.AppendUint32(sec5, cidx)
	}
	appendStroke(0, 8, 0)
	appendStroke(0, 12, 1)
	appendStroke(uint32(len(sYan3)), uint32(len(sAo)), 2)

	// Decomps: 0 -> 炎 [0,0], 1 -> 焱 [0,0,0]
	var sec7 []byte
	for _, cid := range []uint16{0, 0, 0, 0, 0} {
		sec7 = binary.LittleEndian.AppendUint16(sec7, cid)
	}
	var sec6 []byte
	sec6 = binary.LittleEndian.AppendUint32(sec6, 0|(2<<20))
	sec6 = binary.LittleEndian.AppendUint32(sec6, 0)
	sec6 = binary.LittleEndian.AppendUint32(sec6, 1|(3<<20))
	sec6 = binary.LittleEndian.AppendUint32(sec6, 2)

	encodeSingleHashCSR := func(items [][2]uint64) ([]byte, uint32) {
		// items: [h64, didx], distinct h32
		type rec struct {
			h32  uint32
			didx uint32
		}
		recs := make([]rec, len(items))
		for i, it := range items {
			recs[i] = rec{h32: uint32(it[0] >> 32), didx: uint32(it[1])}
		}
		// bubble sort 2 items
		for i := 0; i < len(recs); i++ {
			for j := i + 1; j < len(recs); j++ {
				if recs[j].h32 < recs[i].h32 {
					recs[i], recs[j] = recs[j], recs[i]
				}
			}
		}
		var out []byte
		cur := 0
		for b := 0; b <= 65536; b++ {
			for cur < len(recs) && int(recs[cur].h32>>16) < b {
				cur++
			}
			out = binary.LittleEndian.AppendUint32(out, uint32(cur))
		}
		for _, r := range recs {
			out = binary.LittleEndian.AppendUint32(out, 0x80000000|r.didx)
		}
		for _, r := range recs {
			out = binary.LittleEndian.AppendUint16(out, uint16(r.h32))
		}
		return out, uint32(len(recs))
	}

	h2 := fnv64aU16Slice([]uint16{1, 1})
	h3 := fnv64aU16Slice([]uint16{1, 1, 1})
	sec8, k8 := encodeSingleHashCSR([][2]uint64{{h2, 0}, {h3, 1}})
	sec9, k9 := encodeSingleHashCSR([][2]uint64{{h2, 0}, {h3, 1}})

	// ByFirstSylCSR: 3 syllables -> offsets [0, 0, 2, 2], values [0, 1]
	var sec10 []byte
	for _, v := range []uint32{0, 0, 2, 2, 0, 1} {
		sec10 = binary.LittleEndian.AppendUint32(sec10, v)
	}

	sec11, k11 := encodeSingleHashCSR([][2]uint64{
		{fnv64aBytes([]byte("hh")), 0},
		{fnv64aBytes([]byte("hhh")), 1},
	})

	type secPair struct {
		b   []byte
		cnt uint32
	}
	rawSecs := [imcrSectionCount]secPair{
		{sec0, 3}, {sec1, 1}, {sec2, 3}, {sec3, 3},
		{sec4, 2}, {sec5, 3}, {sec6, 2}, {sec7, 5},
		{sec8, k8}, {sec9, k9}, {sec10, 2}, {sec11, k11},
	}

	var body []byte
	var descs [imcrSectionCount]imcrSectionDesc
	curOff := uint64(imcrHeaderSize)
	for i, sp := range rawSecs {
		if pad := (64 - (curOff % 64)) % 64; pad > 0 {
			body = append(body, make([]byte, pad)...)
			curOff += pad
		}
		descs[i] = imcrSectionDesc{offset: curOff, length: uint32(len(sp.b)), count: sp.cnt}
		body = append(body, sp.b...)
		curOff += uint64(len(sp.b))
	}

	hdr := make([]byte, imcrHeaderSize)
	copy(hdr[0:4], imcrMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], imcrVersionV1)
	binary.LittleEndian.PutUint32(hdr[12:16], imcrHeaderSize)
	binary.LittleEndian.PutUint64(hdr[16:24], imcrHeaderSize+uint64(len(body)))
	binary.LittleEndian.PutUint32(hdr[24:28], 3) // sylCount
	binary.LittleEndian.PutUint32(hdr[28:32], 1) // compCount
	binary.LittleEndian.PutUint32(hdr[32:36], 3) // charCount
	binary.LittleEndian.PutUint32(hdr[36:40], 2) // decompCount
	binary.LittleEndian.PutUint32(hdr[40:44], 3) // strokeEntryCount
	binary.LittleEndian.PutUint32(hdr[44:48], imcrSectionCount)
	for i, d := range descs {
		off := 64 + i*16
		binary.LittleEndian.PutUint64(hdr[off:off+8], d.offset)
		binary.LittleEndian.PutUint32(hdr[off+8:off+12], d.length)
		binary.LittleEndian.PutUint32(hdr[off+12:off+16], d.count)
	}
	resignIMCRv1Header(hdr)
	return append(hdr, body...)
}

func TestVModeRealDictQueriesRankingsAndAnnotations(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	if !eng.Stats().HasRadical || !eng.HasRadicalDict() {
		t.Fatal("expected LoadDataDir(../dicts) to map imecore_radical.bin")
	}

	top1Cases := []struct {
		query    string
		wantWord string
		wantSyl  string
		wantTone string
		wantAux  string
	}{
		// Core benchmark queries
		{"vhuohuo", "炎", "yan", "yán", "拆字: 炎 (yán)"},
		{"vhuohuohuo", "焱", "yan", "yàn", "拆字: 焱 (yàn)"},
		{"vmamama", "骉", "biao", "biāo", "拆字: 骉 (biāo)"},
		{"vwenwubei", "赟", "yun", "yūn", "拆字: 赟 (yūn)"},
		{"vshoufen", "掰", "bai", "bāi", "拆字: 掰 (bāi)"},
		{"vsanshuiqing", "清", "qing", "qīng", "拆字: 清 (qīng)"},
		{"vhhh", "焱", "yan", "yàn", "拆字: 焱 (yàn)"},
		{"vszszh", "凹", "ao", "āo", "笔画: 丨𠃍丨𠃍一 · āo"},
		{"vshszh", "凸", "tu", "tū", "笔画: 丨一丨𠃍一 · tū"},
		{"vzsh", "孑", "jie", "jié", "笔画: 𠃍丨一 · jié"},
		// Colloquial radical aliases, unordered bags, trailing prefixes, wildcards, mixed radical+stroke
		{"vtishoufen", "扮", "ban", "bàn", "拆字: 扮 (bàn)"},
		{"vdanrenmen", "们", "men", "men", "拆字: 们 (men)"},
		{"vcaotouhua", "花", "hua", "huā", "拆字: 花 (huā)"},
		{"vshuxinqing", "情", "qing", "qíng", "拆字: 情 (qíng)"},
		{"vbaogaizi", "字", "zi", "zì", "拆字: 字 (zì)"},
		{"vjiaosigong", "红", "hong", "hóng", "拆字: 红 (hóng)"},
		{"vfanquanmiao", "猫", "mao", "māo", "拆字: 猫 (māo)"},
		{"vzouwen", "这", "zhe", "zhè/zhèi", "拆字: 这 (zhè/zhèi)"},
		{"vzhichuowen", "这", "zhe", "zhè/zhèi", "拆字: 这 (zhè/zhèi)"},
		{"verdaoren", "队", "dui", "duì", "拆字: 队 (duì)"},
		{"vzhesidian", "煮", "zhu", "zhǔ", "拆字: 煮 (zhǔ)"},
		{"vsidianzhe", "煮", "zhu", "zhǔ", "拆字: 煮 (zhǔ)"},
		{"vqingshui", "清", "qing", "qīng", "拆字: 清 (qīng)"},
		{"vbeiwuwen", "赟", "yun", "yūn", "拆字: 赟 (yūn)"},
		{"vhuohuoh", "焱", "yan", "yàn", "拆字: 焱 (yàn)"},
		{"vs?szh", "凹", "ao", "āo", "笔画: 丨𠃍丨𠃍一 · āo"},
		{"vsz?zh", "凹", "ao", "āo", "笔画: 丨𠃍丨𠃍一 · āo"},
		{"vshuisz", "油", "you", "yóu", "拆字: 油 (yóu)"},
		{"vshuiszhhh", "泪", "lei", "lèi", "拆字: 泪 (lèi)"},
		{"vmmm", "森", "sen", "sēn", "拆字: 森 (sēn)"},
		{"vjjj", "鑫", "xin", "xīn", "拆字: 鑫 (xīn)"},
	}

	for _, tc := range top1Cases {
		cands := eng.Convert(tc.query)
		if len(cands) == 0 {
			t.Errorf("Convert(%q) returned 0 candidates", tc.query)
			continue
		}
		top := cands[0]
		if top.Word != tc.wantWord {
			t.Errorf("Convert(%q) top1 Word = %q, want %q (top4=%v)", tc.query, top.Word, tc.wantWord, topWords(cands, 4))
			continue
		}
		if !top.IsVMode() || top.IsCorrected() {
			t.Errorf("Convert(%q)[0] flags IsVMode=%v IsCorrected=%v, want true/false", tc.query, top.IsVMode(), top.IsCorrected())
		}
		if top.Pinyin != tc.wantSyl {
			t.Errorf("Convert(%q)[0].Pinyin = %q, want %q", tc.query, top.Pinyin, tc.wantSyl)
		}
		if !strings.HasPrefix(top.ReadingAnnotation, tc.wantTone) {
			t.Errorf("Convert(%q)[0].ReadingAnnotation = %q, want prefix %q", tc.query, top.ReadingAnnotation, tc.wantTone)
		}
		wantDisp := tc.wantWord + " (" + top.ReadingAnnotation + ")"
		if top.DisplayWord() != wantDisp {
			t.Errorf("Convert(%q)[0].DisplayWord() = %q, want %q", tc.query, top.DisplayWord(), wantDisp)
		}
		if !strings.HasPrefix(top.AuxHint(), tc.wantAux) {
			t.Errorf("Convert(%q)[0].AuxHint() = %q, want prefix %q", tc.query, top.AuxHint(), tc.wantAux)
		}
	}

	// Smart coexistence with first-key 'v' typo correction & mid-word {j,q,x,y,l,n}+v umlaut:
	for _, typoTC := range []struct {
		query string
		want  string
	}{
		{"vhi", "吃"},
		{"vhifan", "吃饭"},
		{"viannao", "电脑"},
	} {
		got := eng.Convert(typoTC.query)
		if rank := candidateRank(got, typoTC.want); rank != 1 {
			t.Errorf("first-key v-typo fallback Convert(%q) %q rank = %d, want 1 (got=%v)", typoTC.query, typoTC.want, rank, topWords(got, 5))
		} else if got[0].IsVMode() || !got[0].IsCorrected() {
			t.Errorf("Convert(%q)[0] should be typo correction (not v-mode): %+v", typoTC.query, got[0])
		}
	}
	for _, umlautTC := range []struct {
		query string
		want  string
	}{
		{"xvexi", "学习"},
		{"hulve", "忽略"},
		{"nvedai", "虐待"},
		{"lvse", "绿色"},
		{"qvanbu", "全部"},
	} {
		got := eng.Convert(umlautTC.query)
		if len(got) == 0 || got[0].Word != umlautTC.want || got[0].IsVMode() {
			t.Errorf("umlaut Convert(%q) = %v, want %q", umlautTC.query, topWords(got, 3), umlautTC.want)
		}
	}
}

func TestVModeSessionPureCommitLearningWildcardTraditionalAndToggle(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	oldUser := eng.user
	eng.user = NewUserDict()
	t.Cleanup(func() { eng.user = oldUser })

	sess := eng.NewSession()

	// 1. Bare "v" shows helpful usage guide in CorrectionHint and commits literal "v" on Space.
	if res := sess.ProcessKey('v', false, false); !res.Handled || res.Done {
		t.Fatalf("ProcessKey('v') = %+v, want Handled && !Done", res)
	}
	st := sess.State()
	if !st.Composing || st.Preedit != "v" || !strings.Contains(st.CorrectionHint, "vhuohuo") {
		t.Fatalf("bare 'v' SessionState = %+v, want usage guide in CorrectionHint", st)
	}
	if res := sess.ProcessKey(' ', false, false); !res.Handled || !res.Done || res.Committed != "v" {
		t.Fatalf("Space on bare 'v' = %+v, want Committed='v'", res)
	}

	// 2. Selecting a v-mode candidate commits ONLY pure Hanzi ("焱") and learns under true syllable ("yan"), NEVER "v...".
	for _, ch := range []byte("vhuohuohuo") {
		if !sess.PushKey(ch) {
			t.Fatalf("PushKey(%q) returned false", ch)
		}
	}
	st = sess.State()
	if len(st.Candidates) == 0 || st.Candidates[0].Word != "焱" || st.Candidates[0].DisplayWord() != "焱 (yàn)" {
		t.Fatalf("vhuohuohuo candidates = %+v", st.Candidates)
	}
	if sess.CandidateReading(0) != "yàn" {
		t.Fatalf("CandidateReading(0) = %q, want yàn", sess.CandidateReading(0))
	}
	if st.CorrectionHint != "拆字: 焱 (yàn)" {
		t.Fatalf("CorrectionHint = %q, want '拆字: 焱 (yàn)'", st.CorrectionHint)
	}
	sel := sess.ProcessKey(' ', false, false)
	if !sel.Handled || !sel.Done || sel.Committed != "焱" {
		t.Fatalf("Space commit on vhuohuohuo = %+v, want pure '焱'", sel)
	}
	if eng.UserDict().WordCount("焱") != 1 {
		t.Fatalf("UserDict.WordCount('焱') = %d, want 1", eng.UserDict().WordCount("焱"))
	}
	if uHits := eng.UserDict().lookupOptsLimit([]string{"yan"}, false, false, false, 10); len(uHits) == 0 || uHits[0].Word != "焱" {
		t.Fatalf("UserDict lookup(['yan']) = %+v, want '焱' learned under 'yan'", uHits)
	}
	if badHits := eng.UserDict().bucket(eng.UserDict().byInput, "vhuohuohuo", 10); len(badHits) != 0 {
		t.Fatalf("UserDict polluted with raw v-mode input key: %+v", badHits)
	}

	// 3. '?' wildcard key inside ProcessKey during v-mode stroke composition (vs?szh -> 凹, 凸)
	for _, r := range "vs?szh" {
		res := sess.ProcessKey(uint32(r), r == '?', false)
		if !res.Handled || res.Done {
			t.Fatalf("ProcessKey(%q) during vs?szh = %+v, want Handled && !Done", r, res)
		}
	}
	st = sess.State()
	if st.RawKeys != "vs?szh" || len(st.Candidates) < 2 || st.Candidates[0].Word != "凹" || st.Candidates[1].Word != "凸" {
		t.Fatalf("vs?szh state = %+v", st)
	}
	if !strings.HasPrefix(st.CorrectionHint, "笔画: 丨𠃍丨𠃍一 · āo") {
		t.Fatalf("vs?szh CorrectionHint = %q", st.CorrectionHint)
	}
	// Move highlight down to 凸 and check dynamic CorrectionHint update
	sess.ProcessKey(keyDown, false, false)
	st = sess.State()
	if st.Highlighted != 1 || !strings.HasPrefix(st.CorrectionHint, "笔画: 丨一丨𠃍一 · tū") {
		t.Fatalf("after Down on vs?szh: Highlighted=%d CorrectionHint=%q", st.Highlighted, st.CorrectionHint)
	}
	if res := sess.ProcessKey(' ', false, false); !res.Done || res.Committed != "凸" {
		t.Fatalf("commit highlighted 凸 = %+v, want pure '凸'", res)
	}

	// 4. Glyph fidelity in Traditional mode: decomposing "云" (二+厶 -> versi) must preserve "云" rather than converting to "雲".
	sess.SetModes(false, false, true)
	sess.SetInput("versi")
	st = sess.State()
	if len(st.Candidates) == 0 || st.Candidates[0].Word != "云" {
		t.Fatalf("Traditional mode v-mode versi top = %+v, want exact glyph '云'", st.Candidates)
	}
	if res := sess.SelectOnPage(0); res.Committed != "云" {
		t.Fatalf("Traditional mode v-mode versi committed %q, want exact glyph '云'", res.Committed)
	}
	sess.SetModes(false, false, false)

	// 5. Preferences.VMode = false disables v-mode cleanly while keeping typo fallback & '?' punctuation.
	prefs := DefaultPreferences()
	prefs.VMode = false
	sess.ApplyPreferences(prefs)
	t.Cleanup(func() {
		p := DefaultPreferences()
		sess.ApplyPreferences(p)
	})
	if cands := eng.Convert("vhuohuohuo"); len(cands) > 0 && cands[0].Word == "焱" {
		t.Fatalf("VMode=false still produced 焱 for vhuohuohuo: %+v", cands)
	}
	if got := eng.Convert("vhi"); len(got) == 0 || got[0].Word != "吃" {
		t.Fatalf("VMode=false broke vhi->吃 typo fallback: %v", topWords(got, 4))
	}
	sess.Reset()
	sess.ProcessKey('v', false, false)
	if qRes := sess.ProcessKey('?', true, false); !qRes.Done || !strings.HasSuffix(qRes.Committed, "？") {
		t.Fatalf("with VMode=false, '?' after 'v' should commit punctuation, got %+v", qRes)
	}
}

func TestMalformedIMCRv1ResilienceAndZeroCopyFootprint(t *testing.T) {
	base := buildMinimalIMCR(t)

	// Unaligned slice data[1:] must pass under -race checkptr
	padded := append([]byte{0xAA}, base...)
	rdUnaligned, err := ParseRadicalDict(padded[1:])
	if err != nil {
		t.Fatalf("ParseRadicalDict(unaligned): %v", err)
	}
	if got := rdUnaligned.Query("vhuohuo", 5); len(got) == 0 || got[0].Word != "炎" {
		t.Fatalf("minimal IMCR Query(vhuohuo) = %+v, want 炎", got)
	}
	if got := rdUnaligned.Query("vszszh", 5); len(got) == 0 || got[0].Word != "凹" {
		t.Fatalf("minimal IMCR Query(vszszh) = %+v, want 凹", got)
	}
	// Idempotent Close() & post-Close() safe empty queries + heap-cloned Candidate safety
	savedCand := rdUnaligned.Query("vhuohuohuo", 5)
	if err := rdUnaligned.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := rdUnaligned.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if rdUnaligned.CharCount() != 0 || len(rdUnaligned.Query("vhuohuo", 5)) != 0 {
		t.Fatal("expected empty results after RadicalDict.Close()")
	}
	if len(savedCand) == 0 || savedCand[0].DisplayWord() != "焱 (yàn)" || savedCand[0].AuxHint() != "拆字: 焱 (yàn)" {
		t.Fatalf("heap-cloned candidate corrupted after Close(): %+v", savedCand)
	}

	expectReject := func(name string, mutate func(b []byte) []byte) {
		t.Helper()
		cp := append([]byte(nil), base...)
		cp = mutate(cp)
		if _, err := ParseRadicalDict(cp); err == nil {
			t.Errorf("ParseRadicalDict(%s): expected error, got nil", name)
		}
	}

	expectReject("truncated_header", func(b []byte) []byte { return b[:100] })
	expectReject("bad_magic", func(b []byte) []byte { copy(b[0:4], "BAD!"); return resignIMCRv1Header(b) })
	expectReject("bad_version", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[4:8], 99); return resignIMCRv1Header(b) })
	expectReject("bad_hdr_size", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[12:16], 128); return b })
	expectReject("bad_filesize", func(b []byte) []byte { return append(b, 0) })
	expectReject("bad_checksum", func(b []byte) []byte { b[48] ^= 0xFF; return b })
	expectReject("unaligned_sec_offset", func(b []byte) []byte {
		off := binary.LittleEndian.Uint64(b[64:72])
		binary.LittleEndian.PutUint64(b[64:72], off+1)
		return resignIMCRv1Header(b)
	})
	expectReject("sec_oob", func(b []byte) []byte {
		binary.LittleEndian.PutUint32(b[64+8:64+12], uint32(len(b)))
		return resignIMCRv1Header(b)
	})
	expectNoPanicOrReject := func(name string, mutate func(b []byte) []byte) {
		t.Helper()
		cp := append([]byte(nil), base...)
		cp = mutate(cp)
		rd, err := ParseRadicalDict(cp)
		if err != nil {
			return
		}
		defer rd.Close()
		for _, q := range []string{"vhuohuo", "vhuohuohuo", "vhhh", "vszszh", "vs?szh", "vhuos"} {
			_ = rd.Query(q, 5)
		}
	}

	expectNoPanicOrReject("char_learn_syl_oob", func(b []byte) []byte {
		chOff := binary.LittleEndian.Uint64(b[64+secRadCharTable*16 : 64+secRadCharTable*16+8])
		binary.LittleEndian.PutUint16(b[chOff+6:chOff+8], 999)
		return b
	})
	expectNoPanicOrReject("stroke_char_idx_oob", func(b []byte) []byte {
		siOff := binary.LittleEndian.Uint64(b[64+secRadStrokeIndex*16 : 64+secRadStrokeIndex*16+8])
		binary.LittleEndian.PutUint32(b[siOff+4:siOff+8], 999)
		return b
	})
	expectNoPanicOrReject("comp_stream_cid_oob", func(b []byte) []byte {
		csOff := binary.LittleEndian.Uint64(b[64+secRadCompStream*16 : 64+secRadCompStream*16+8])
		binary.LittleEndian.PutUint16(b[csOff:csOff+2], 999)
		return b
	})
	expectReject("hashcsr_huge_k_overflow", func(b []byte) []byte {
		kOff := 64 + secRadByOrdSyl*16 + 12
		binary.LittleEndian.PutUint32(b[kOff:kOff+4], 0x7FFFFFFF)
		return resignIMCRv1Header(b)
	})

	// Real dicts/imecore_radical.bin < 1ms load & zero-copy heap footprint + 8-goroutine race test
	radPath := filepath.Join("..", "dicts", "imecore_radical.bin")
	fi, err := os.Stat(radPath)
	if err != nil {
		t.Skipf("real imecore_radical.bin not found at %s: %v", radPath, err)
	}
	if fi.Size() >= 95_000_000 {
		t.Fatalf("imecore_radical.bin size %d >= 95 MB limit", fi.Size())
	}

	runtime.GC()
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	t0 := time.Now()
	rd, err := LoadRadicalDict(radPath)
	loadDur := time.Since(t0)
	if err != nil {
		t.Fatalf("LoadRadicalDict(%s): %v", radPath, err)
	}
	defer rd.Close()
	runtime.GC()
	runtime.ReadMemStats(&ms1)

	var heapDelta int64
	if ms1.HeapAlloc > ms0.HeapAlloc {
		heapDelta = int64(ms1.HeapAlloc - ms0.HeapAlloc)
	}
	t.Logf("IMCR v1: size=%.2f MiB (%d B), chars=%d, load=%d µs (%.3f ms), LiveHeapΔ=%.2f KB",
		float64(fi.Size())/(1024*1024), fi.Size(), rd.CharCount(),
		loadDur.Microseconds(), float64(loadDur.Nanoseconds())/1e6,
		float64(heapDelta)/1024.0,
	)
	if heapDelta > 256*1024 {
		t.Fatalf("IMCR v1 LiveHeapΔ = %d B, want < 256 KB zero-copy mmap footprint", heapDelta)
	}

	queries := []string{"vhuohuo", "vhuohuohuo", "vmamama", "vwenwubei", "vshoufen", "vsanshuiqing", "vhhh", "vszszh", "vshszh", "vzsh", "vs?szh", "vshuisz"}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				q := queries[(id+i)%len(queries)]
				got := rd.Query(q, 10)
				if len(got) == 0 || got[0].Word == "" || got[0].ReadingAnnotation == "" {
					t.Errorf("concurrent rd.Query(%q) invalid: %+v", q, got)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestVModeAdversarialDoSAndWildcardFloodLatency(t *testing.T) {
	eng := loadRealEngineWithMLP(t)

	adversarial := []struct {
		name  string
		query string
	}{
		{"repeat_huo30_tail_v", "v" + strings.Repeat("huo", 30) + "v"},
		{"repeat_huo20_tail_digit", "v" + strings.Repeat("huo", 20) + "1"},
		{"repeat_xian30_tail_digit", "v" + strings.Repeat("xian", 30) + "1"},
		{"repeat_xian25_tail_v", "v" + strings.Repeat("xian", 25) + "v"},
		{"repeat_huo30_valid", "v" + strings.Repeat("huo", 30)},
		{"wildcard_25", "v" + strings.Repeat("?", 25)},
		{"wildcard_40", "v" + strings.Repeat("?", 40)},
		{"wildcard_mid_sz14zh", "vsz??????????????zh"},
		{"wildcard_lead_15_zh", "v" + strings.Repeat("?", 15) + "zh"},
	}

	const maxAllowed = 5 * time.Millisecond
	for _, tc := range adversarial {
		t0 := time.Now()
		got := eng.Convert(tc.query)
		dur := time.Since(t0)
		t.Logf("adversarial %-26s (len=%3d): %6d µs (%.3f ms), cands=%d",
			tc.name, len(tc.query), dur.Microseconds(), float64(dur.Nanoseconds())/1e6, len(got))
		if dur > maxAllowed {
			t.Errorf("adversarial %s Convert(len=%d) took %v, want <= %v", tc.name, len(tc.query), dur, maxAllowed)
		}
	}
}

