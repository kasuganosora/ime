package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	imecore "github.com/kasuganosora/ime/core"
)

func main() {
	dataDir := flag.String("data-dir", "dicts", "dictionary directory containing imecore_dict.bin")
	capacity := flag.Int("user-capacity", imecore.DefaultUserCapacity, "maximum learned word readings")
	userDictPath := flag.String("userdict", "", "optional user dictionary TSV path")
	pageSize := flag.Int("page-size", imecore.DefaultConfig().PageSize, "candidates per page")
	maxCands := flag.Int("max-cands", 20, "maximum candidates returned")
	noFuzzy := flag.Bool("no-fuzzy", false, "disable fuzzy pinyin matching")
	noTypo := flag.Bool("no-typo", false, "disable keyboard typo correction")
	preferCorrection := flag.Bool("prefer-correction", false, "let well-supported corrections outrank a valid literal top-1")
	noRerank := flag.Bool("no-rerank", false, "disable MLP reranking even if model is loaded")
	bench := flag.Bool("bench", false, "run latency benchmark on sample queries")
	interactive := flag.Bool("interactive", false, "run interactive Session REPL")
	flag.Parse()

	cfg := imecore.Config{
		PageSize:             *pageSize,
		MaxCandidates:        *maxCands,
		EnableAssoc:          true,
		EnableFuzzy:          !*noFuzzy,
		EnableTypoCorrection: !*noTypo,
		PreferCorrection:     *preferCorrection,
		EnableRerank:         !*noRerank,
	}
	eng := imecore.NewEngine(cfg)

	t0 := time.Now()
	if _, err := eng.LoadDataDir(*dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "load data-dir %s failed: %v\n", *dataDir, err)
		os.Exit(1)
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
	fmt.Printf("imecore v%s | dict=%d bigram=%d user=%d mlp=%s loaded in %v\n",
		imecore.Version, st.DictEntries, st.BigramEntries, st.UserWords, mlpState, time.Since(t0).Round(time.Millisecond))

	if *bench {
		runBench(eng)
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
	for _, q := range queries {
		qStart := time.Now()
		cands := eng.Convert(q)
		dur := time.Since(qStart)
		limit := 8
		if len(cands) < limit {
			limit = len(cands)
		}
		words := make([]string, limit)
		for i := 0; i < limit; i++ {
			words[i] = fmt.Sprintf("%d.%s", i+1, cands[i].Word)
		}
		fmt.Printf("%-22s (%6v) -> %s\n", q, dur.Round(time.Microsecond), strings.Join(words, " "))
	}
}

func runBench(eng *imecore.Engine) {
	queries := []string{
		"nihao", "zhongguo", "beijingdaxue", "tianqiyubao",
		"rengongzhineng", "jintiantianqihenhao", "shenmeshihou", "renmingongheguo",
	}
	const rounds = 200
	start := time.Now()
	total := 0
	for r := 0; r < rounds; r++ {
		for _, q := range queries {
			_ = eng.Convert(q)
			total++
		}
	}
	elapsed := time.Since(start)
	fmt.Printf("bench: %d queries in %v (avg %v/query)\n",
		total, elapsed.Round(time.Millisecond), (elapsed / time.Duration(total)).Round(time.Microsecond))
}

func runInteractive(eng *imecore.Engine) {
	actions := map[string]imecore.UserWordAction{":pin": imecore.PinWord, ":unpin": imecore.UnpinWord, ":delete": imecore.ForgetWord}
	sess := eng.NewSession()
	sc := bufio.NewScanner(os.Stdin)
	fmt.Println("Interactive Session REPL: type pinyin, 1-9 select, :n next page, :p prev page, :b backspace, :pin N, :unpin N, :delete N, :r reset, :q quit")
	for {
		st := sess.State()
		if st.Composing {
			label := st.Preedit
			if st.Associating {
				label = "联想"
			}
			fmt.Printf("\n[%s] page %d/%d\n", label, st.Page+1, st.TotalPages)
			for i, c := range st.Candidates {
				pin := ""
				if sess.CandidatePinned(i) {
					pin = " ★"
				}
				fmt.Printf("  %d. %s%s (%s)\n", i+1, c.Word, pin, c.Pinyin)
			}
		}
		fmt.Print("> ")
		if !sc.Scan() {
			break
		}
		line := strings.TrimSpace(sc.Text())
		command, arg, _ := strings.Cut(line, " ")
		if action, ok := actions[command]; ok {
			n, err := strconv.Atoi(strings.TrimSpace(arg))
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
