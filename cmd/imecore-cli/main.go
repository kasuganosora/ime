package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	imecore "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ime/core/assocprofile"
)

func main() {
	dataDir := flag.String("data-dir", "dicts", "dictionary directory containing imecore_dict.bin")
	customDictPath := flag.String("custom-dict", "", "optional Rime-compatible custom.dict.yaml overlay path")
	capacity := flag.Int("user-capacity", imecore.DefaultUserCapacity, "maximum learned word readings")
	userDictPath := flag.String("userdict", "", "optional user dictionary TSV path")
	pageSize := flag.Int("page-size", imecore.DefaultConfig().PageSize, "candidates per page")
	maxCands := flag.Int("max-cands", 20, "maximum candidates returned")
	noFuzzy := flag.Bool("no-fuzzy", false, "disable fuzzy pinyin matching (z/zh, c/ch, s/sh, n/l, in/ing, etc.)")
	noTypo := flag.Bool("no-typo", false, "disable keyboard typo correction and fixed phonetic spelling rules (gn/mg->ng, uen->un, iou->iu, uei->ui)")
	noVMode := flag.Bool("no-vmode", false, "disable v-prefix radical decomposition and h/s/p/n/z stroke lookup")
	preferCorrection := flag.Bool("prefer-correction", false, "let well-supported corrections outrank a valid literal top-1")
	noRerank := flag.Bool("no-rerank", false, "disable MLP reranking even if model is loaded")
	bench := flag.Bool("bench", false, "run latency and memory benchmark on normal & typo queries")
	interactive := flag.Bool("interactive", false, "run interactive Session REPL")
	associate := flag.Bool("associate", false, "show the association profile and ranked continuations for each previous word")
	flag.Parse()

	cfg := imecore.Config{
		PageSize:             *pageSize,
		MaxCandidates:        *maxCands,
		DisableVMode:         *noVMode,
		EnableAssoc:          true,
		EnableFuzzy:          !*noFuzzy,
		EnableTypoCorrection: !*noTypo,
		PreferCorrection:     *preferCorrection,
		EnableRerank:         !*noRerank,
	}

	var m0, m1 runtime.MemStats
	if *bench {
		runtime.GC()
		runtime.ReadMemStats(&m0)
	}

	eng := imecore.NewEngine(cfg)
	defer func() {
		_ = eng.Close()
	}()

	t0 := time.Now()
	if _, err := assocprofile.LoadDataDir(eng, *dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "load data-dir %s failed: %v\n", *dataDir, err)
		os.Exit(1)
	}
	if *customDictPath != "" {
		if _, err := eng.LoadCustomDictYAML(*customDictPath); err != nil {
			fmt.Fprintf(os.Stderr, "load custom-dict %s failed: %v\n", *customDictPath, err)
			os.Exit(1)
		}
	}
	loadDur := time.Since(t0)

	var heapDeltaMB float64
	var loadRSS procRSS
	if *bench {
		runtime.GC()
		runtime.ReadMemStats(&m1)
		delta := int64(m1.HeapAlloc) - int64(m0.HeapAlloc)
		if delta < 0 {
			delta = int64(m1.HeapAlloc)
		}
		heapDeltaMB = float64(delta) / (1024 * 1024)
		loadRSS = readLinuxProcRSS()
	}

	if *noRerank {
		eng.SetRerankEnabled(false)
	}

	if !eng.UserDict().SetCapacity(*capacity) {
		fmt.Fprintln(os.Stderr, "user-capacity must be positive")
		os.Exit(1)
	}
	if *userDictPath != "" {
		var err error
		if *interactive && !*bench {
			err = eng.UserDict().OpenUserDict(*userDictPath, 30*time.Second)
			defer func() {
				if err := eng.UserDict().Close(); err != nil {
					fmt.Fprintf(os.Stderr, "save userdict failed: %v\n", err)
				}
			}()
		} else {
			_, err = eng.LoadUserDict(*userDictPath)
			if os.IsNotExist(err) {
				err = nil
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "load userdict failed: %v\n", err)
			os.Exit(1)
		}
	}

	st := eng.Stats()
	mlpState := "off"
	if st.HasMLP && !*noRerank {
		mlpState = "on"
	}
	fmt.Printf("imecore v%s | dict=%d bigram=%d user=%d mlp=%s loaded in %s\n",
		imecore.Version, st.DictEntries, st.BigramEntries, st.UserWords, mlpState, formatBenchDur(loadDur))

	if *bench {
		runBench(eng, loadDur, heapDeltaMB, &m1, loadRSS)
		return
	}

	if *associate {
		status := eng.AssocRankStatus()
		fmt.Printf("association enabled=%t rank=%t aux=%t\n", status.Mode == imecore.AssocRankEnabled, status.Loaded, status.AuxLoaded)
		for _, prev := range flag.Args() {
			choices := eng.Associate(prev)
			words := make([]string, len(choices))
			for i, c := range choices {
				words[i] = c.Word
			}
			fmt.Printf("%s\t%s\n", prev, strings.Join(words, "\t"))
		}
		return
	}
	if *interactive {
		runInteractive(eng)
		return
	}

	queries := flag.Args()
	if len(queries) == 0 {
		queries = []string{
			"nihao", "zhongguo", "beijingdaxue", "tianqiyubao",
			"rengongzhineng", "jintiantianqihenhao", "zhongguorenmin",
		}
	}
	ud := eng.UserDict()
	for _, q := range queries {
		qStart := time.Now()
		cands := eng.Convert(q)
		dur := time.Since(qStart)
		limit := min(eng.Config().PageSize, len(cands))
		words := make([]string, limit)
		for i := 0; i < limit; i++ {
			c := cands[i]
			tags := ""
			if ud != nil && ud.IsPinned(c.Word, strings.Fields(c.Pinyin)) {
				tags += "★"
			}
			if c.IsCorrected() {
				tags += "[纠错]"
			}
			words[i] = fmt.Sprintf("%d.%s%s", i+1, c.DisplayWord(), tags)
		}
		fmt.Printf("%-24s (%6v) -> %s\n", q, dur.Round(time.Microsecond), strings.Join(words, " "))
	}
}

type procRSS struct {
	ok      bool
	vmPeak  uint64 // kB
	vmRSS   uint64 // kB
	rssAnon uint64 // kB
	rssFile uint64 // kB
}

func readLinuxProcRSS() procRSS {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return procRSS{}
	}
	var out procRSS
	parseKB := func(val string) uint64 {
		fields := strings.Fields(val)
		if len(fields) == 0 {
			return 0
		}
		n, _ := strconv.ParseUint(fields[0], 10, 64)
		return n
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch k {
		case "VmPeak":
			out.vmPeak = parseKB(v)
		case "VmRSS":
			out.vmRSS = parseKB(v)
			out.ok = true
		case "RssAnon":
			out.rssAnon = parseKB(v)
		case "RssFile":
			out.rssFile = parseKB(v)
		}
	}
	return out
}

func (p procRSS) String() string {
	if !p.ok {
		return "RSS=n/a"
	}
	return fmt.Sprintf("VmPeak=%.1f MB VmRSS=%.1f MB RssAnon=%.1f MB RssFile=%.1f MB",
		float64(p.vmPeak)/1024.0,
		float64(p.vmRSS)/1024.0,
		float64(p.rssAnon)/1024.0,
		float64(p.rssFile)/1024.0)
}

func formatBenchDur(d time.Duration) string {
	if d < 10*time.Millisecond {
		return fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000.0)
	}
	if d < time.Second {
		return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000.0)
	}
	return d.Round(time.Millisecond).String()
}

func runBench(eng *imecore.Engine, loadDur time.Duration, heapDeltaMB float64, m1 *runtime.MemStats, loadRSS procRSS) {
	fmt.Printf("bench load: LoadDataDir=%s | HeapAlloc=%.2f MB (+%.2f MB) HeapInuse=%.2f MB HeapObjects=%d | %s\n",
		formatBenchDur(loadDur),
		float64(m1.HeapAlloc)/(1024*1024),
		heapDeltaMB,
		float64(m1.HeapInuse)/(1024*1024),
		m1.HeapObjects,
		loadRSS.String())

	normalQueries := []string{
		"nihao", "zhongguo", "beijingdaxue", "tianqiyubao",
		"rengongzhineng", "jintiantianqihenhao", "shenmeshihou", "renmingongheguo",
	}
	const normalRounds = 200
	startN := time.Now()
	totalN := 0
	for r := 0; r < normalRounds; r++ {
		for _, q := range normalQueries {
			_ = eng.Convert(q)
			totalN++
		}
	}
	elapsedN := time.Since(startN)
	fmt.Printf("bench normal:     %4d queries in %6v (avg %v/query)\n",
		totalN, elapsedN.Round(time.Millisecond), (elapsedN / time.Duration(totalN)).Round(time.Microsecond))

	typoQueries := []string{
		"shenzhendhi", "wozaishenzhendhi", "dianao", "zhognguohechuentian",
		"xvexi", "nihsoxiexiw", "woqushenzhem", "pegnyoumennihaoo",
	}
	const typoRounds = 50
	startT := time.Now()
	totalT := 0
	for r := 0; r < typoRounds; r++ {
		for _, q := range typoQueries {
			_ = eng.Convert(q)
			totalT++
		}
	}
	elapsedT := time.Since(startT)
	fmt.Printf("bench correction: %4d queries in %6v (avg %v/query)\n",
		totalT, elapsedT.Round(time.Millisecond), (elapsedT / time.Duration(totalT)).Round(time.Microsecond))

	var m2 runtime.MemStats
	runtime.ReadMemStats(&m2)
	endRSS := readLinuxProcRSS()
	fmt.Printf("bench mem:  post-query HeapAlloc=%.2f MB HeapInuse=%.2f MB HeapObjects=%d | %s\n",
		float64(m2.HeapAlloc)/(1024*1024),
		float64(m2.HeapInuse)/(1024*1024),
		m2.HeapObjects,
		endRSS.String())
}

func refreshActiveSession(sess *imecore.Session) {
	st := sess.State()
	if st.Composing && !st.Associating && st.RawKeys != "" {
		sess.SetInput(st.RawKeys)
	}
}

func runInteractive(eng *imecore.Engine) {
	actions := map[string]imecore.UserWordAction{":pin": imecore.PinWord, ":unpin": imecore.UnpinWord, ":delete": imecore.ForgetWord}
	sess := eng.NewSession()
	sc := bufio.NewScanner(os.Stdin)
	fmt.Println("Interactive Session REPL: type pinyin, 1-9 select, :n/:p page, :b backspace, :ctx <text> set/clear context, :fuzzy/:typo/:prefer toggle switches, :pin/:unpin/:delete N, :r reset, :q quit")
	for {
		st := sess.State()
		if st.Composing {
			label := st.Preedit
			if st.Associating {
				label = "联想"
			}
			if st.CorrectionHint != "" {
				fmt.Printf("\n[%s] %s | page %d/%d\n", label, st.CorrectionHint, st.Page+1, st.TotalPages)
			} else {
				fmt.Printf("\n[%s] page %d/%d\n", label, st.Page+1, st.TotalPages)
			}
			for i, c := range st.Candidates {
				var tags strings.Builder
				if sess.CandidatePinned(i) {
					tags.WriteString(" ★")
				}
				if sess.CandidateCorrected(i) || c.IsCorrected() {
					tags.WriteString(" [纠错]")
				}
				if c.IsVMode() {
					fmt.Printf("  %d. %s%s\n", i+1, c.DisplayWord(), tags.String())
				} else {
					fmt.Printf("  %d. %s%s (%s)\n", i+1, c.Word, tags.String(), c.Pinyin)
				}
			}
		}
		fmt.Print("> ")
		if !sc.Scan() {
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		command, arg, hasArg := strings.Cut(line, " ")
		arg = strings.TrimSpace(arg)
		if action, ok := actions[command]; ok {
			n, err := strconv.Atoi(arg)
			if err != nil || n < 1 || !sess.EditUserWord(n-1, action) {
				fmt.Println("No change. Specify an eligible candidate number on the current page.")
			}
			continue
		}
		switch {
		case line == ":q" || line == ":quit":
			return
		case line == ":n":
			sess.PageNext()
		case line == ":p":
			sess.PagePrev()
		case line == ":b":
			sess.Backspace()
		case line == ":r":
			sess.Reset()
		case command == ":ctx":
			sess.Reset()
			if !hasArg || arg == "" {
				sess.SetContext("imecore-cli", "")
				fmt.Println("Context cleared.")
			} else {
				sess.SetContext("imecore-cli", arg)
				fmt.Printf("Context set to %q\n", arg)
			}
		case line == ":fuzzy":
			cfg := eng.Config()
			cfg.EnableFuzzy = !cfg.EnableFuzzy
			eng.SetConfig(cfg)
			refreshActiveSession(sess)
			fmt.Printf("EnableFuzzy = %v\n", cfg.EnableFuzzy)
		case line == ":typo":
			cfg := eng.Config()
			cfg.EnableTypoCorrection = !cfg.EnableTypoCorrection
			eng.SetConfig(cfg)
			refreshActiveSession(sess)
			fmt.Printf("EnableTypoCorrection = %v\n", cfg.EnableTypoCorrection)
		case line == ":prefer":
			cfg := eng.Config()
			cfg.PreferCorrection = !cfg.PreferCorrection
			eng.SetConfig(cfg)
			refreshActiveSession(sess)
			fmt.Printf("PreferCorrection = %v\n", cfg.PreferCorrection)
		case line == ":status" || line == ":help":
			cfg := eng.Config()
			fmt.Printf("Config: fuzzy=%v typo=%v prefer=%v rerank=%v assoc=%v page=%d\n",
				cfg.EnableFuzzy, cfg.EnableTypoCorrection, cfg.PreferCorrection, cfg.EnableRerank, cfg.EnableAssoc, cfg.PageSize)
		case len(line) == 1 && line[0] >= '1' && line[0] <= '9':
			res := sess.SelectOnPage(int(line[0] - '1'))
			if res.Done {
				fmt.Printf("COMMITTED: %s\n", res.Committed)
			}
		default:
			for i := 0; i < len(line); i++ {
				sess.PushKey(line[i])
			}
		}
	}
}
