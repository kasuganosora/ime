package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"time"

	imecore "github.com/kasuganosora/ime/core"
)

func charOverlap(a, b string) float32 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	n := len(ra)
	if len(rb) < n {
		n = len(rb)
	}
	match := 0
	for i := 0; i < n; i++ {
		if ra[i] == rb[i] {
			match++
		}
	}
	maxLen := len(ra)
	if len(rb) > maxLen {
		maxLen = len(rb)
	}
	return float32(match) / float32(maxLen)
}

func main() {
	dataDir := flag.String("data-dir", "dicts", "dicts directory")
	queriesPath := flag.String("queries", "/tmp/dicts_queries.tsv", "input TSV of pinyin<TAB>target<TAB>freq")
	outPath := flag.String("out", "/tmp/dicts_train.bin", "output binary training samples")
	limit := flag.Int("limit", 12000, "max queries to process")
	maxCands := flag.Int("max-cands", 24, "max aligned candidates per query")
	flag.Parse()

	t0 := time.Now()
	cfg := imecore.DefaultConfig()
	cfg.EnableRerank = false
	eng := imecore.NewEngine(cfg)
	if _, err := eng.LoadDataDir(*dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "load data-dir: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("loaded %s in %v\n", *dataDir, time.Since(t0).Round(time.Millisecond))

	qf, err := os.Open(*queriesPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open queries: %v\n", err)
		os.Exit(1)
	}
	defer qf.Close()

	of, err := os.Create(*outPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create out: %v\n", err)
		os.Exit(1)
	}
	defer of.Close()
	bw := bufio.NewWriterSize(of, 1<<20)

	// Header: magic "TRND" + version(1) + featDim(101)
	bw.WriteString("TRND")
	_ = binary.Write(bw, binary.LittleEndian, uint32(1))
	_ = binary.Write(bw, binary.LittleEndian, uint32(imecore.MLPInputDim))

	rng := rand.New(rand.NewSource(20261218))
	sc := bufio.NewScanner(qf)
	qCount, keptQueries, totalRows := 0, 0, 0
	top1Hit := 0
	t1 := time.Now()

	for sc.Scan() && qCount < *limit {
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) < 2 {
			continue
		}
		py, target := parts[0], parts[1]
		if py == "" || target == "" {
			continue
		}
		forceUser := len(parts) >= 4 && parts[3] == "1"
		qCount++

		samples := eng.ExtractAlignedSamples(py, *maxCands)
		if len(samples) < 2 {
			continue
		}
		targetIdx := -1
		for i := range samples {
			if samples[i].Word == target {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			continue
		}
		if targetIdx == 0 {
			top1Hit++
		}
		keptQueries++

		// Write query block: qid(u32), nCand(u32), targetIdx(i32)
		_ = binary.Write(bw, binary.LittleEndian, uint32(keptQueries))
		_ = binary.Write(bw, binary.LittleEndian, uint32(len(samples)))
		_ = binary.Write(bw, binary.LittleEndian, int32(targetIdx))

		// Augment explicit user-history slice (forceUser) + 8% random canonical queries
		// with consistent f[15..22] + f[42..43] + f[6] UserDict signals matching buildNativeFeaturesInto.
		simUser := forceUser || rng.Float64() < 0.08
		var simVal, simLog float32
		if simUser {
			cnt := 2 + rng.Intn(16)
			simVal = float32((float64(cnt-1)/131263.0*386.0 + 1.0) / 388.0)
			simLog = float32(math.Log1p(float64(cnt)) / 8.0)
			if simLog > 1.0 {
				simLog = 1.0
			}
		}

		for i := range samples {
			ov := charOverlap(samples[i].Word, target)
			f := samples[i].Features
			if simUser && i == targetIdx {
				for k := 15; k <= 22; k++ {
					f[k] = simVal
				}
				f[42] = simLog
				f[43] = 1.0
			}
			_ = binary.Write(bw, binary.LittleEndian, math.Float32bits(float32(samples[i].Score)))
			_ = binary.Write(bw, binary.LittleEndian, math.Float32bits(ov))
			for j := 0; j < imecore.MLPInputDim; j++ {
				_ = binary.Write(bw, binary.LittleEndian, math.Float32bits(f[j]))
			}
			totalRows++
		}
	}
	_ = bw.Flush()
	fmt.Printf("dumped %d queries (%d rows) from %d processed in %v | baseline top1=%.2f%%\n",
		keptQueries, totalRows, qCount, time.Since(t1).Round(time.Millisecond),
		100.0*float64(top1Hit)/float64(max(keptQueries, 1)))
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
