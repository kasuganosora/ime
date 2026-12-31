package japanese

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func loadRealPackRuntimeForBench(tb testing.TB, skipHash bool) *Runtime {
	tb.Helper()
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		tb.Skip("SORA_JA_PACK_DIR not set")
	}
	rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
		EnableSymbols:      true,
		EnableCollocations: true,
		EnableDateTime:     true,
		EnablePredict:      true,
		SkipFileHash:       skipHash,
	})
	if err != nil {
		tb.Fatalf("LoadRuntimeWithOptions: %v", err)
	}
	return rt
}

func readProcRssAnonKB() int64 {
	for _, path := range []string{"/proc/self/smaps_rollup", "/proc/self/status"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var vmRSS int64 = -1
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "RssAnon:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
						return v
					}
				}
			} else if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
						vmRSS = v
					}
				}
			}
		}
		if vmRSS >= 0 {
			return vmRSS
		}
	}
	return -1
}

var (
	benchShortHiragana = []string{
		"にほんご", "とうきょう", "がっこう", "ありがとう", "しんかんせん",
		"きょう", "あした", "でんしゃ", "かいぎ", "しごと",
		"ぱそこん", "てんき", "べんきょう", "せんせい", "ともだち",
		"えき", "ほん", "みず", "りょこう", "やくそく",
	}
	benchLongHiragana = []string{
		"きょうはいいてんきですね",
		"わたしはまいにちにほんごをべんきょうします",
		"あしたはしんかんせんでおおさかへいきます",
		"きのうともだちといっしょにえいがをみました",
		"あたらしいぱそこんをかったのでとてもうれしいです",
		"らいしゅうのげつようびにかいぎがあります",
		"でんしゃがおくれたのでかいしゃにちこくしました",
		"このれすとらんのりょうりはとてもおいしいです",
		"じかんがあるときにほんをよむのがすきです",
		"よろしくおねがいいたします",
	}
	benchParagraph64 = []string{
		"ほんじつはおいそがしいところおあつまりいただきまことにありがとうございますひきつづきよろしくおねがいいたします",
		"あしたのごぜんちゅうにとうきょうえきのちかくのかいぎしつであたらしいぷろじぇくとのうちあわせをおこないます",
		"てんぷふぁいるをごかくにんのうえごふめいなてんがございましたらおきがるにおといあわせくださいますようおねがいもうしあげます",
	}
	benchInteractiveRomaji = []string{
		"nihongo",
		"toukyoueki",
		"arigatougozaimasu",
		"yoroshikuonegaiitashimasu",
		"kyouhaiitenkidesune",
		"ashitahashinkansendeoosakaheikimasu",
		"watashihamainichinihongowobenkyoushimasu",
		"taionwohakarimasu",
		"madowoshimetekudasai",
		"shashinwotorimasu",
	}
)

func BenchmarkRealPackLoadFullVerify(b *testing.B) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		b.Skip("SORA_JA_PACK_DIR not set")
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
			EnableSymbols:      true,
			EnableCollocations: true,
			EnableDateTime:     true,
			EnablePredict:      true,
			SkipFileHash:       false,
		})
		if err != nil {
			b.Fatal(err)
		}
		_ = rt.Close()
	}
}

func BenchmarkRealPackLoadFast(b *testing.B) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		b.Skip("SORA_JA_PACK_DIR not set")
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
			EnableSymbols:      true,
			EnableCollocations: true,
			EnableDateTime:     true,
			EnablePredict:      true,
			SkipFileHash:       true,
		})
		if err != nil {
			b.Fatal(err)
		}
		_ = rt.Close()
	}
}

func BenchmarkRealDictLookup(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	d := rt.Dict()
	queries := []string{"にほん", "にほんご", "とうきょう", "がっこう", "ありがとう", "がっこうへ", "おねがいします", "存在しないよみ"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		_ = d.AppendLookup(nil, q, false)
	}
}

func BenchmarkRealDictSearchPrefixTop(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	d := rt.Dict()
	prefixes := []string{"かい", "とう", "しょう", "こう", "たい", "ありが", "よろし", "おねが", "にほん", "しんか"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := prefixes[i%len(prefixes)]
		_ = d.SearchPrefixTop(p, prefixSearchLimit, 2)
	}
}

func BenchmarkRealConvertShort(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := benchShortHiragana[i%len(benchShortHiragana)]
		cands := rt.VisibleCandidates(q, DefaultMaxCandidates)
		if len(cands) == 0 {
			b.Fatalf("empty candidates for %q", q)
		}
	}
}

func BenchmarkRealConvertLong(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := benchLongHiragana[i%len(benchLongHiragana)]
		cands := rt.VisibleCandidates(q, DefaultMaxCandidates)
		if len(cands) == 0 {
			b.Fatalf("empty candidates for %q", q)
		}
	}
}

func BenchmarkRealConvertParagraph64(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := benchParagraph64[i%len(benchParagraph64)]
		cands := rt.VisibleCandidates(q, DefaultMaxCandidates)
		if len(cands) == 0 {
			b.Fatalf("empty candidates for %q", q)
		}
	}
}

func BenchmarkRealSessionInteractiveTyping(b *testing.B) {
	rt := loadRealPackRuntimeForBench(b, true)
	defer rt.Close()
	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		word := benchInteractiveRomaji[i%len(benchInteractiveRomaji)]
		for k := 0; k < len(word); k++ {
			_ = s.ProcessKey(uint32(word[k]), false, false)
			_ = s.PageSnapshot()
		}
		_ = s.ProcessKey(' ', false, false)
		_ = s.PageSnapshot()
		_ = s.ProcessKey(keyReturn, false, false)
	}
}

func BenchmarkRealConcurrentSessions16(b *testing.B) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		b.Skip("SORA_JA_PACK_DIR not set")
	}
	rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
		UserDictPath:       "",
		EnableSymbols:      true,
		EnableCollocations: true,
		EnableDateTime:     true,
		EnablePredict:      true,
		SkipFileHash:       true,
	})
	if err != nil {
		b.Fatal(err)
	}
	// Attach an ephemeral in-memory UserDict to stress concurrent learning & lookup too.
	rt.userDict = NewUserDict("")
	defer rt.Close()

	b.SetParallelism(4) // 4 * GOMAXPROCS(4) = 16 concurrent workers
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		s, err := NewSession(rt, SessionOptions{})
		if err != nil {
			b.Error(err)
			return
		}
		idx := 0
		for pb.Next() {
			word := benchInteractiveRomaji[idx%len(benchInteractiveRomaji)]
			idx++
			for k := 0; k < len(word); k++ {
				_ = s.ProcessKey(uint32(word[k]), false, false)
			}
			_ = s.ProcessKey(' ', false, false)
			if idx%3 == 0 {
				_ = s.ProcessKey(keyLeft, true, false)
				_ = s.ProcessKey(keyRight, true, false)
			}
			_ = s.ProcessKey(keyReturn, false, false)
			_ = s.PredictNext(5)
		}
	})
}

func TestRealPackStressAndLatencyProfile(t *testing.T) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		t.Skip("SORA_JA_PACK_DIR not set")
	}

	runtime.GC()
	var msBefore, msAfter runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	rssBefore := readProcRssAnonKB()

	t0 := time.Now()
	rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
		EnableSymbols:      true,
		EnableCollocations: true,
		EnableDateTime:     true,
		EnablePredict:      true,
		SkipFileHash:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	loadFastDur := time.Since(t0)
	defer rt.Close()
	rt.userDict = NewUserDict("")

	runtime.GC()
	runtime.ReadMemStats(&msAfter)
	rssAfter := readProcRssAnonKB()

	var heapDeltaKB int64
	if msAfter.HeapAlloc > msBefore.HeapAlloc {
		heapDeltaKB = int64(msAfter.HeapAlloc-msBefore.HeapAlloc) / 1024
	}
	t.Logf("[LOAD & MEMORY] fast_load=%v heap_delta=%d KB rss_anon_before=%d KB rss_anon_after=%d KB rss_delta=%d KB",
		loadFastDur, heapDeltaKB, rssBefore, rssAfter, rssAfter-rssBefore)

	// Measure per-keystroke latency distribution across interactive typing + conversion.
	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var keyLatencies []time.Duration
	var convertLatencies []time.Duration
	var paraLatencies []time.Duration

	for round := 0; round < 25; round++ {
		for _, word := range benchInteractiveRomaji {
			for k := 0; k < len(word); k++ {
				ks := time.Now()
				_ = s.ProcessKey(uint32(word[k]), false, false)
				_ = s.PageSnapshot()
				keyLatencies = append(keyLatencies, time.Since(ks))
			}
			cs := time.Now()
			_ = s.ProcessKey(' ', false, false)
			_ = s.PageSnapshot()
			convertLatencies = append(convertLatencies, time.Since(cs))
			_ = s.ProcessKey(keyReturn, false, false)
		}
	}
	for round := 0; round < 20; round++ {
		for _, p := range benchParagraph64 {
			ps := time.Now()
			cands := rt.VisibleCandidates(p, DefaultMaxCandidates)
			paraLatencies = append(paraLatencies, time.Since(ps))
			if len(cands) == 0 {
				t.Fatalf("paragraph produced 0 candidates: %q", p)
			}
		}
	}

	reportQuantiles := func(label string, durs []time.Duration) {
		cp := append([]time.Duration(nil), durs...)
		sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
		n := len(cp)
		var sum time.Duration
		for _, d := range cp {
			sum += d
		}
		t.Logf("[LATENCY %s] n=%d mean=%v p50=%v p95=%v p99=%v max=%v",
			label, n, sum/time.Duration(n),
			cp[n*50/100], cp[n*95/100], cp[n*99/100], cp[n-1])
	}
	reportQuantiles("keystroke", keyLatencies)
	reportQuantiles("space_convert", convertLatencies)
	reportQuantiles("paragraph_55_70_kana", paraLatencies)

	// Concurrent 16-goroutine stress test verifying race-free execution & invariants.
	var wg sync.WaitGroup
	const workers = 16
	const iters = 40
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			sess, err := NewSession(rt, SessionOptions{})
			if err != nil {
				t.Errorf("NewSession: %v", err)
				return
			}
			for it := 0; it < iters; it++ {
				sess.SetContext("本日はお忙しい中お待たせ")
				_ = sess.PredictNext(5)
				word := benchInteractiveRomaji[(id+it)%len(benchInteractiveRomaji)]
				for k := 0; k < len(word); k++ {
					_ = sess.ProcessKey(uint32(word[k]), false, false)
				}
				_ = sess.ProcessKey(' ', false, false)
				_ = sess.ProcessKey(keyReturn, false, false)
			}
		}(w)
	}
	wg.Wait()
}

func TestRealAssociationAndPredictionQuality(t *testing.T) {
	rt := loadRealPackRuntimeForBench(t, true)
	defer rt.Close()
	rt.userDict = NewUserDict("")

	containsAny := func(cands []JapaneseCandidate, limit int, wants []string) (bool, int) {
		if limit > len(cands) {
			limit = len(cands)
		}
		for i := 0; i < limit; i++ {
			for _, w := range wants {
				if cands[i].Surface == w {
					return true, i
				}
			}
		}
		return false, -1
	}

	// =========================================================================
	// Suite A1: Isolated Post-Commit Next-Word Association (30 cases)
	// =========================================================================
	type assocCase struct {
		context string
		wants   []string
	}
	isolatedAssoc := []assocCase{
		{"よろしく", []string{"お願いします", "お願いいたします"}},
		{"よろしくお願い", []string{"いたします", "します"}},
		{"ありがとう", []string{"ございます", "ございました"}},
		{"お疲れ", []string{"様です", "様でした"}},
		{"お世話", []string{"になります", "になっております"}},
		{"お世話に", []string{"なっております", "なります"}},
		{"お手数", []string{"をおかけしますが", "ですが"}},
		{"ご確認", []string{"ください", "のほど", "お願いいたします"}},
		{"申し訳", []string{"ございません", "ありません"}},
		{"ご迷惑", []string{"をおかけします", "をおかけして"}},
		{"引き続き", []string{"よろしくお願いいたします", "よろしくお願いします"}},
		{"何卒", []string{"よろしくお願いいたします", "よろしくお願い申し上げます"}},
		{"添付", []string{"ファイル", "資料"}},
		{"問題", []string{"ありません", "ございません"}},
		{"大丈夫", []string{"です", "でしょうか"}},
		{"承知", []string{"しました", "いたしました"}},
		{"了解", []string{"しました", "です"}},
		{"失礼", []string{"いたします", "します"}},
		{"お待たせ", []string{"しました", "いたしました"}},
		{"お問い合わせ", []string{"ください", "ありがとうございます"}},
		{"いつも", []string{"お世話になっております", "ありがとうございます"}},
		{"東京", []string{"都", "駅", "大学"}},
		{"京都", []string{"府", "市", "駅"}},
		{"大阪", []string{"府", "市", "駅"}},
		{"新幹線", []string{"で", "に乗っ", "駅"}},
		{"人工", []string{"知能"}},
		{"機械", []string{"学習"}},
		{"データ", []string{"ベース", "分析"}},
		{"ファイル", []string{"を添付", "をご確認", "名"}},
		{"明日", []string{"は", "の"}},
	}

	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a1Top1, a1Top5, a1WithReading := 0, 0, 0
	var a1Misses []string
	for _, tc := range isolatedAssoc {
		s.Reset()
		s.SetContext(tc.context)
		got := s.PredictNext(5)
		if hit1, _ := containsAny(got, 1, tc.wants); hit1 {
			a1Top1++
		}
		if hit5, idx := containsAny(got, 5, tc.wants); hit5 {
			a1Top5++
			if got[idx].Reading != "" {
				a1WithReading++
			}
		} else {
			a1Misses = append(a1Misses, fmt.Sprintf("%q->%v (want %v)", tc.context, candidateSurfacesJ(got), tc.wants))
		}
	}

	// =========================================================================
	// Suite A2: Unspaced Surrounding-Text Sentence Association (20 cases)
	// =========================================================================
	sentenceAssoc := []assocCase{
		{"本日はお忙しい中お待たせ", []string{"しました", "いたしました"}},
		{"いつも大変お世話", []string{"になっております", "になります"}},
		{"添付ファイルをご確認", []string{"ください", "のほど", "お願いいたします"}},
		{"ご不明な点がございましたらお気軽にお問い合わせ", []string{"ください"}},
		{"引き続きどうぞよろしく", []string{"お願いします", "お願いいたします"}},
		{"本日は誠にありがとう", []string{"ございます", "ございました"}},
		{"明日の午前中に東京", []string{"駅", "都"}},
		{"最新の人工", []string{"知能"}},
		{"深層機械", []string{"学習"}},
		{"お忙しいところ恐れ", []string{"入りますが", "入ります"}},
		{"ご返信が遅くなり申し訳", []string{"ございません", "ありません"}},
		{"お忙しいところお手数", []string{"をおかけしますが", "ですが"}},
		{"ご不便とご迷惑", []string{"をおかけします", "をおかけして"}},
		{"来週の会議の件承知", []string{"しました", "いたしました"}},
		{"それではお先に失礼", []string{"いたします", "します"}},
		{"本日の作業お疲れ", []string{"様です", "様でした"}},
		{"こちらの内容で問題", []string{"ありません", "ございません"}},
		{"お時間のある際にご連絡", []string{"ください", "いただけますと幸いです"}},
		{"詳細は添付", []string{"ファイル", "資料"}},
		{"今後とも何卒よろしくお願い", []string{"いたします", "します", "申し上げます"}},
	}

	a2Top1, a2Top5 := 0, 0
	var a2Misses []string
	for _, tc := range sentenceAssoc {
		s.Reset()
		s.SetContext(tc.context)
		got := s.PredictNext(5)
		if hit1, _ := containsAny(got, 1, tc.wants); hit1 {
			a2Top1++
		}
		if hit5, _ := containsAny(got, 5, tc.wants); hit5 {
			a2Top5++
		} else {
			a2Misses = append(a2Misses, fmt.Sprintf("%q->%v (want %v)", tc.context, candidateSurfacesJ(got), tc.wants))
		}
	}

	// =========================================================================
	// Suite B1: Context-Free Live Prefix Prediction on Page 1 (25 cases)
	// =========================================================================
	type prefixCase struct {
		romaji string
		wants  []string
	}
	prefixFree := []prefixCase{
		{"ariga", []string{"ありがとう", "ありがとうございます"}},
		{"yoroshi", []string{"よろしく", "よろしくお願いします"}},
		{"onega", []string{"お願い", "お願いします"}},
		{"otsuka", []string{"お疲れ様です", "お疲れ様"}},
		{"osewa", []string{"お世話になります", "お世話になっております", "お世話"}},
		{"sumima", []string{"すみません"}},
		{"moushi", []string{"申し訳", "申し込み", "申し訳ございません"}},
		{"kakuni", []string{"確認"}},
		{"renra", []string{"連絡"}},
		{"touki", []string{"東京"}},
		{"shouchi", []string{"承知", "承知しました"}},
		{"daijo", []string{"大丈夫"}},
		{"shinkan", []string{"新幹線"}},
		{"purogu", []string{"プログラム", "プログラミング"}},
		{"konni", []string{"こんにちは"}},
		{"touro", []string{"登録"}},
		{"tetsudu", []string{"手続き"}},
		{"sukeju", []string{"スケジュール"}},
		{"inta", []string{"インターネット", "インターフェース"}},
		// High-fanout 2-kana prefixes where alphabetical 160-key truncation is stress-tested:
		{"tou", []string{"東京", "登録", "当日"}},
		{"kai", []string{"会社", "会議", "開発"}},
		{"shou", []string{"詳細", "承認", "紹介", "商品"}},
		{"kou", []string{"公開", "構成", "更新", "高校", "公園"}},
		{"tai", []string{"対応", "対象", "大切"}},
		{"hou", []string{"報告", "方法", "方向"}},
	}

	b1Page1, b1All := 0, 0
	var b1Misses []string
	for _, tc := range prefixFree {
		s.Reset()
		if err := s.SetInput(tc.romaji); err != nil {
			t.Fatalf("SetInput(%q): %v", tc.romaji, err)
		}
		cands := s.Snapshot().Candidates
		if hit9, _ := containsAny(cands, 9, tc.wants); hit9 {
			b1Page1++
		} else {
			b1Misses = append(b1Misses, fmt.Sprintf("%q->page1:%v (want %v)", tc.romaji, candidateSurfacesJ(cands[:min(9, len(cands))]), tc.wants))
		}
		if hitAll, _ := containsAny(cands, len(cands), tc.wants); hitAll {
			b1All++
		}
	}

	// =========================================================================
	// Suite B2: Context-Aware Live Prefix Prediction on Page 1 (15 cases)
	// =========================================================================
	type ctxPrefixCase struct {
		context string
		romaji  string
		wants   []string
	}
	prefixContextual := []ctxPrefixCase{
		{"ありがとう", "go", []string{"ございます", "ございました"}},
		{"ありがとう", "goza", []string{"ございます", "ございました"}},
		{"よろしく", "o", []string{"お願いします", "お願いいたします"}},
		{"よろしく", "one", []string{"お願いします", "お願いいたします"}},
		{"お世話", "ni", []string{"になります", "になっております"}},
		{"お世話に", "na", []string{"なっております", "なります"}},
		{"お疲れ", "sa", []string{"様です", "様でした"}},
		{"申し訳", "go", []string{"ございません"}},
		{"申し訳", "a", []string{"ありません"}},
		{"ご確認", "ku", []string{"ください"}},
		{"お手数", "wo", []string{"をおかけしますが"}},
		{"お待たせ", "shi", []string{"しました"}},
		{"東京", "e", []string{"駅"}},
		{"人工", "chi", []string{"知能"}},
		{"機械", "ga", []string{"学習"}},
	}

	b2Page1, b2Top3 := 0, 0
	var b2Misses []string
	for _, tc := range prefixContextual {
		s.Reset()
		s.SetContext(tc.context)
		if err := s.SetInput(tc.romaji); err != nil {
			t.Fatalf("SetInput(%q): %v", tc.romaji, err)
		}
		cands := s.Snapshot().Candidates
		if hit3, _ := containsAny(cands, 3, tc.wants); hit3 {
			b2Top3++
		}
		if hit9, _ := containsAny(cands, 9, tc.wants); hit9 {
			b2Page1++
		} else {
			b2Misses = append(b2Misses, fmt.Sprintf("ctx=%q+%q->page1:%v (want %v)", tc.context, tc.romaji, candidateSurfacesJ(cands[:min(9, len(cands))]), tc.wants))
		}
	}

	// =========================================================================
	// Suite C: Contextual Homophone & Cross-Clause Disambiguation (20 cases)
	// =========================================================================
	type homophoneCase struct {
		context string // optional preceding committed text
		reading string
		wants   []string
	}
	homophoneCases := []homophoneCase{
		// Intra-sentence collocations:
		{"", "たいおんをはかります", []string{"体温を測ります"}},
		{"", "まどをしめてください", []string{"窓を閉めてください"}},
		{"", "しゃしんをとります", []string{"写真を撮ります"}},
		{"", "かぜをひきました", []string{"風邪を引きました"}},
		{"", "せんたくをします", []string{"洗濯をします"}},
		{"", "おんがくをききます", []string{"音楽を聴きます", "音楽を聞きます"}},
		{"", "ふくをきます", []string{"服を着ます"}},
		{"", "くつをはきます", []string{"靴を履きます"}},
		{"", "でんしゃにのります", []string{"電車に乗ります"}},
		{"", "きゅうけいをとります", []string{"休憩を取ります"}},
		{"", "ぎたーをひきます", []string{"ギターを弾きます"}},
		{"", "こうえんをさんぽします", []string{"公園を散歩します"}},
		{"", "かいぎにしゅっせきします", []string{"会議に出席します"}},
		// Cross-commit clause-by-clause collocations (preceding committed phrase + verb):
		{"写真を", "とります", []string{"撮ります"}},
		{"体温を", "はかります", []string{"測ります"}},
		{"窓を", "しめます", []string{"閉めます"}},
		{"服を", "きます", []string{"着ます"}},
		{"靴を", "はきます", []string{"履きます"}},
		{"ギターを", "ひきます", []string{"弾きます"}},
		{"風邪を", "ひきました", []string{"引きました"}},
	}

	cTop1, cTop5 := 0, 0
	var cMisses []string
	for _, tc := range homophoneCases {
		s.Reset()
		if tc.context != "" {
			s.SetContext(tc.context)
		}
		cands := s.decodeReadingLocked(tc.reading, false)
		if hit1, _ := containsAny(cands, 1, tc.wants); hit1 {
			cTop1++
		} else {
			top1 := ""
			if len(cands) > 0 {
				top1 = cands[0].Surface
			}
			cMisses = append(cMisses, fmt.Sprintf("ctx=%q+%q->top1=%q (want %v)", tc.context, tc.reading, top1, tc.wants))
		}
		if hit5, _ := containsAny(cands, 5, tc.wants); hit5 {
			cTop5++
		}
	}

	t.Logf("[ASSOC A1 Isolated 30]   top1=%d/30 (%.1f%%) top5=%d/30 (%.1f%%) with_reading=%d/%d",
		a1Top1, float64(a1Top1)*100/30, a1Top5, float64(a1Top5)*100/30, a1WithReading, a1Top5)
	if len(a1Misses) > 0 {
		t.Logf("  A1 misses (%d): %s", len(a1Misses), strings.Join(a1Misses, " | "))
	}
	t.Logf("[ASSOC A2 Sentence 20]   top1=%d/20 (%.1f%%) top5=%d/20 (%.1f%%)",
		a2Top1, float64(a2Top1)*100/20, a2Top5, float64(a2Top5)*100/20)
	if len(a2Misses) > 0 {
		t.Logf("  A2 misses (%d): %s", len(a2Misses), strings.Join(a2Misses, " | "))
	}
	t.Logf("[PREDICT B1 Prefix 25]   page1=%d/25 (%.1f%%) top20=%d/25 (%.1f%%)",
		b1Page1, float64(b1Page1)*100/25, b1All, float64(b1All)*100/25)
	if len(b1Misses) > 0 {
		t.Logf("  B1 misses (%d): %s", len(b1Misses), strings.Join(b1Misses, " | "))
	}
	t.Logf("[PREDICT B2 CtxPfx 15]   top3=%d/15 (%.1f%%) page1=%d/15 (%.1f%%)",
		b2Top3, float64(b2Top3)*100/15, b2Page1, float64(b2Page1)*100/15)
	if len(b2Misses) > 0 {
		t.Logf("  B2 misses (%d): %s", len(b2Misses), strings.Join(b2Misses, " | "))
	}
	t.Logf("[COLLOC C Homophone 20]  top1=%d/20 (%.1f%%) top5=%d/20 (%.1f%%)",
		cTop1, float64(cTop1)*100/20, cTop5, float64(cTop5)*100/20)
	if len(cMisses) > 0 {
		t.Logf("  C misses (%d): %s", len(cMisses), strings.Join(cMisses, " | "))
	}
}
