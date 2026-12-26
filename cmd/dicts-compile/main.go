package main

// dicts-compile — 将 IMCD v1 词典二进制（如 dicts/imecore_dict.bin）离线编译为
// 64 字节对齐、零拷贝 mmap、单文件 < 95 MB 的 IMCD v2 预索引词典映像。

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	imecore "github.com/kasuganosora/ime/core"
)

func main() {
	inPath := flag.String("in", "dicts/imecore_dict.bin", "Input IMCD v1 dictionary binary path")
	outPath := flag.String("out", "/tmp/perf-dicts/imecore_dict.bin", "Output IMCD v2 dictionary binary path")
	maxBytes := flag.Int("max-bytes", 95_000_000, "Maximum allowed output file size in bytes (0 to disable check)")
	verify := flag.Bool("verify", true, "Verify output IMCD v2 loads cleanly via LoadNativeDict mmap")
	flag.Parse()

	t0 := time.Now()
	src, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dicts-compile: read %s: %v\n", *inPath, err)
		os.Exit(1)
	}

	v2Bytes, st, err := imecore.CompileIMCDv2(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dicts-compile: compile %s: %v\n", *inPath, err)
		os.Exit(1)
	}
	if *maxBytes > 0 && len(v2Bytes) >= *maxBytes {
		fmt.Fprintf(os.Stderr, "dicts-compile: output size %d B >= limit %d B\n", len(v2Bytes), *maxBytes)
		os.Exit(1)
	}

	outDir := filepath.Dir(*outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "dicts-compile: mkdir %s: %v\n", outDir, err)
		os.Exit(1)
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", *outPath, os.Getpid())
	if err := os.WriteFile(tmpPath, v2Bytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "dicts-compile: write %s: %v\n", tmpPath, err)
		os.Exit(1)
	}
	if err := os.Rename(tmpPath, *outPath); err != nil {
		_ = os.Remove(tmpPath)
		fmt.Fprintf(os.Stderr, "dicts-compile: rename -> %s: %v\n", *outPath, err)
		os.Exit(1)
	}

	fmt.Printf("[dicts-compile] %s (%d B) -> %s (%d B / %.2f MiB / %.2f MB) entries=%d uniqueWords=%d (%.2fs)\n",
		*inPath, len(src), *outPath, len(v2Bytes),
		float64(len(v2Bytes))/(1024*1024), float64(len(v2Bytes))/1e6,
		st.EntryCount, st.UniqueWords, time.Since(t0).Seconds(),
	)
	for i := 0; i < len(st.SectionNames); i++ {
		fmt.Printf("  [%2d] %-16s %10d B (%6.2f MiB) count=%8d\n",
			i, st.SectionNames[i], st.SectionBytes[i], float64(st.SectionBytes[i])/(1024*1024), st.SectionCount[i])
	}

	if *verify {
		tLoad := time.Now()
		d := imecore.NewDict()
		n, err := imecore.LoadNativeDict(*outPath, d, nil)
		loadDur := time.Since(tLoad)
		if err != nil {
			fmt.Fprintf(os.Stderr, "dicts-compile: verify LoadNativeDict(%s) failed: %v\n", *outPath, err)
			os.Exit(1)
		}
		if n != st.EntryCount {
			fmt.Fprintf(os.Stderr, "dicts-compile: verify entry count %d != %d\n", n, st.EntryCount)
			os.Exit(1)
		}
		if err := d.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "dicts-compile: verify Close() failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("[dicts-compile] verified mmap LoadNativeDict+Finalize in %d µs (%.3f ms) & clean Close()\n",
			loadDur.Microseconds(), float64(loadDur.Nanoseconds())/1e6)
	}
}
