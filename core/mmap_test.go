package imecore

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestMmapReadOnlyLifecycleAndEdgeCases(t *testing.T) {
	dir := t.TempDir()

	// 1. Regular file mapping + content verification + post-unmap update/rename/delete.
	payload := bytes.Repeat([]byte("IMECORE-MMAP-TEST-PAYLOAD-0123456789\n"), 256)
	path := filepath.Join(dir, "sample.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		t.Fatalf("mmapReadOnly(%s): %v", path, err)
	}
	wantMapped := runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	if mapped != wantMapped {
		_ = munmapReadOnly(data, mapped)
		t.Fatalf("mmapReadOnly mapped = %v, want %v on %s", mapped, wantMapped, runtime.GOOS)
	}
	if !bytes.Equal(data, payload) {
		_ = munmapReadOnly(data, mapped)
		t.Fatalf("mapped bytes mismatch (got len=%d, want len=%d)", len(data), len(payload))
	}
	if err := munmapReadOnly(data, mapped); err != nil {
		t.Fatalf("munmapReadOnly: %v", err)
	}

	// After unmapping, the file must be immediately writable, renamable, and removable (critical on Windows).
	updated := []byte("UPDATED-PAYLOAD")
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatalf("overwrite after munmapReadOnly failed: %v", err)
	}
	renamed := filepath.Join(dir, "sample_renamed.bin")
	if err := os.Rename(path, renamed); err != nil {
		t.Fatalf("rename after munmapReadOnly failed: %v", err)
	}
	if err := os.Remove(renamed); err != nil {
		t.Fatalf("remove after munmapReadOnly failed: %v", err)
	}

	// 2. Empty file returns (nil, false, nil).
	emptyPath := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, m, err := mmapReadOnly(emptyPath); err != nil || m || len(b) != 0 {
		t.Fatalf("mmapReadOnly(empty) = (len=%d, mapped=%v, err=%v), want (0, false, nil)", len(b), m, err)
	}

	// 3. Nonexistent path preserves os.ErrNotExist.
	if _, _, err := mmapReadOnly(filepath.Join(dir, "missing.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mmapReadOnly(missing) err = %v, want os.ErrNotExist", err)
	}

	// 4. Both non-empty and empty directory paths must return an error (even on filesystems like Btrfs where st_size == 0).
	if b, m, err := mmapReadOnly(dir); err == nil {
		_ = munmapReadOnly(b, m)
		t.Fatalf("mmapReadOnly(dir) unexpectedly succeeded")
	}
	emptySubdir := filepath.Join(dir, "empty_subdir")
	if err := os.Mkdir(emptySubdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if b, m, err := mmapReadOnly(emptySubdir); err == nil {
		_ = munmapReadOnly(b, m)
		t.Fatalf("mmapReadOnly(emptySubdir) unexpectedly succeeded")
	}

	// 5. No-op munmap cases must never error.
	if err := munmapReadOnly(nil, false); err != nil {
		t.Fatalf("munmapReadOnly(nil, false) = %v", err)
	}
	if err := munmapReadOnly(nil, true); err != nil {
		t.Fatalf("munmapReadOnly(nil, true) = %v", err)
	}
	if err := munmapReadOnly([]byte("heap-slice"), false); err != nil {
		t.Fatalf("munmapReadOnly(heap, false) = %v", err)
	}
}

func settleRuntimeThreads() {
	n := runtime.GOMAXPROCS(0)
	if n < 2 {
		n = 2
	}
	release := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(n)
	done.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer done.Done()
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready.Done()
			<-release
		}()
	}
	ready.Wait()
	close(release)
	done.Wait()
	runtime.GC()
}

func TestFullDictsSuiteLoadLatencyAndPrivateMemory(t *testing.T) {
	srcDir := filepath.Join("..", "dicts")
	bins := []string{
		"imecore_dict.bin",
		"imecore_bigram.bin",
		"imecore_assoc.bin",
		"imecore_radical.bin",
		"imecore_rerank.bin",
	}
	var totalBytes int64
	for _, name := range bins {
		fi, err := os.Stat(filepath.Join(srcDir, name))
		if err != nil {
			t.Skipf("full prebuilt dicts not available (%s): %v", name, err)
		}
		totalBytes += fi.Size()
	}

	dir := prepareDictDirForBenchmark(t, srcDir, bins)

	// Isolate XDG_CONFIG_HOME so user-level custom.dict.yaml does not skew the benchmark.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Pre-settle Go's OS thread pool and warm OS page/dentry metadata once before measuring.
	settleRuntimeThreads()
	warm := NewEngine(DefaultConfig())
	if _, err := warm.LoadDataDir(dir); err != nil {
		t.Fatalf("warmup LoadDataDir(%s): %v", dir, err)
	}
	if err := warm.Close(); err != nil {
		t.Fatalf("warmup Close: %v", err)
	}

	runtime.GC()
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	priv0, hasPriv := processPrivateMemoryBytes(t)
	hnd0, hasHnd := processHandleCount(t)

	eng := NewEngine(DefaultConfig())
	t0 := monoNow()
	n, err := eng.LoadDataDir(dir)
	bestLoadDur := monoSince(t0)
	if err != nil {
		_ = eng.Close()
		t.Fatalf("LoadDataDir(%s): %v", dir, err)
	}

	runtime.GC()
	runtime.ReadMemStats(&ms1)
	priv1, _ := processPrivateMemoryBytes(t)
	hnd1, _ := processHandleCount(t)

	var heapDelta int64
	if ms1.HeapAlloc > ms0.HeapAlloc {
		heapDelta = int64(ms1.HeapAlloc - ms0.HeapAlloc)
	}
	var privDelta int64
	if hasPriv && priv1 > priv0 {
		privDelta = int64(priv1 - priv0)
	}

	st := eng.Stats()
	if n < 2000000 || !st.HasSysDict || st.BigramEntries == 0 || !st.HasMLP || !st.HasRadical {
		_ = eng.Close()
		t.Fatalf("unexpected loaded stats: n=%d stats=%+v", n, st)
	}

	// Verify mapped views work end-to-end across dict, bigram, assoc, rerank, and radical.
	for _, tc := range []struct{ keys, want string }{
		{"nihao", "你好"},
		{"beijingdaxue", "北京大学"},
		{"rengongzhineng", "人工智能"},
	} {
		cands := eng.Convert(tc.keys)
		if len(cands) == 0 || cands[0].Word != tc.want {
			_ = eng.Close()
			t.Fatalf("Convert(%q) = %+v, want top %q", tc.keys, abbrevWords(cands, 4), tc.want)
		}
	}
	if assoc := eng.Associate("北京"); len(assoc) == 0 {
		_ = eng.Close()
		t.Fatal("Associate(北京) returned empty results")
	}
	sess := eng.NewSession()
	sess.SetInput("vhuohuohuo")
	if vst := sess.State(); len(vst.Candidates) == 0 || vst.Candidates[0].Word != "焱" {
		_ = eng.Close()
		t.Fatalf("v-mode vhuohuohuo = %+v, want 焱", vst.Candidates)
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close(): %v", err)
	}

	// Measure handle/fd stability across 32 LoadDataDir+Close cycles (32 * 5 = 160 file mappings)
	// and also track best load duration to eliminate single-quantum OS scheduler jitter.
	const cycles = 32
	hCycle0, _ := processHandleCount(t)
	for i := 0; i < cycles; i++ {
		e := NewEngine(DefaultConfig())
		ts := monoNow()
		if _, err := e.LoadDataDir(dir); err != nil {
			_ = e.Close()
			t.Fatalf("cycle %d LoadDataDir: %v", i, err)
		}
		if d := monoSince(ts); d < bestLoadDur {
			bestLoadDur = d
		}
		if err := e.Close(); err != nil {
			t.Fatalf("cycle %d Close: %v", i, err)
		}
	}
	hCycle1, _ := processHandleCount(t)

	t.Logf("full dicts/*.bin (%s): total=%.2f MiB, entries=%d, bestLoad=%.3f ms (%d µs), LiveHeapΔ=%.2f KiB, PrivateMemΔ=%.2f MiB (hasOSMetric=%v), InitialHandleΔ=%d, %dxCycleHandleΔ=%d",
		runtime.GOOS,
		float64(totalBytes)/(1024*1024),
		st.DictEntries,
		float64(bestLoadDur.Nanoseconds())/1e6,
		bestLoadDur.Microseconds(),
		float64(heapDelta)/1024.0,
		float64(privDelta)/(1024*1024),
		hasPriv,
		int64(hnd1)-int64(hnd0),
		cycles,
		int64(hCycle1)-int64(hCycle0),
	)

	if hasHnd {
		maxHandleDelta := int64(cycles / 2)
		if runtime.GOOS == "linux" {
			maxHandleDelta = 2
		}
		if delta := int64(hCycle1) - int64(hCycle0); delta > maxHandleDelta {
			t.Fatalf("handle/fd leak across %d full LoadDataDir+Close cycles: before=%d after=%d (delta=%d > %d)",
				cycles, hCycle0, hCycle1, delta, maxHandleDelta)
		}
	}

	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		const maxHeapDelta = 256 << 10 // 256 KiB (zero-copy mmap across all 5 binary dicts/models)
		const maxPrivDelta = 15 << 20  // 15 MiB acceptance criterion
		if heapDelta > maxHeapDelta {
			t.Fatalf("LiveHeapΔ = %.2f KiB, want < 256 KiB (zero-copy mmap)", float64(heapDelta)/1024.0)
		}
		if hasPriv && privDelta > maxPrivDelta {
			t.Fatalf("PrivateMemΔ = %.2f MiB, want < 15 MiB", float64(privDelta)/(1024*1024))
		}
		if bestLoadDur > maxFullDictLoadLatency {
			t.Fatalf("LoadDataDir latency = %v, want < %v", bestLoadDur, maxFullDictLoadLatency)
		}
	}
}

func copyFileForTest(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestEngineCloseReleasesMappedFilesForUpdateAndDelete(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Build a compact self-contained data dir with real IMCD v2 + IMCB + IMCA + IMCR + IMCM if dicts/ is absent,
	// or copy small files + compiled IMCD v2 fixture so the test runs fast everywhere.
	v2Dict, _, err := CompileIMCDv2(buildRichIMCDv1Fixture())
	if err != nil {
		t.Fatalf("CompileIMCDv2: %v", err)
	}
	dictPath := filepath.Join(tmp, "imecore_dict.bin")
	if err := os.WriteFile(dictPath, v2Dict, 0o600); err != nil {
		t.Fatal(err)
	}

	copied := []string{dictPath}
	for _, opt := range []string{"imecore_rerank.bin", "imecore_assoc.bin", "imecore_radical.bin"} {
		src := filepath.Join("..", "dicts", opt)
		if _, err := os.Stat(src); err == nil {
			dst := filepath.Join(tmp, opt)
			copyFileForTest(t, src, dst)
			copied = append(copied, dst)
		}
	}

	eng := NewEngine(DefaultConfig())
	if _, err := eng.LoadDataDir(tmp); err != nil {
		t.Fatalf("LoadDataDir(%s): %v", tmp, err)
	}
	if cands := eng.Convert("nihao"); len(cands) == 0 || cands[0].Word != "你好" {
		_ = eng.Close()
		t.Fatalf("Convert(nihao) = %+v, want 你好", cands)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close(): %v", err)
	}

	assertNoMappedPathVMAs(t, tmp)

	// Every mapped file must be immediately replaceable and removable after Engine.Close() (Windows update/uninstall check).
	for _, p := range copied {
		if err := os.WriteFile(p, []byte("replaced"), 0o600); err != nil {
			t.Fatalf("overwrite %s after Engine.Close() failed: %v", p, err)
		}
		if err := os.Remove(p); err != nil {
			t.Fatalf("remove %s after Engine.Close() failed: %v", p, err)
		}
	}
}

func TestLazyMLPMmapConcurrentScoreUnalignedAndClose(t *testing.T) {
	mlpSrc := filepath.Join("..", "dicts", "imecore_rerank.bin")
	raw, err := os.ReadFile(mlpSrc)
	if err != nil {
		t.Skipf("imecore_rerank.bin unavailable: %v", err)
	}

	// 1. Verify fast 8x8 tiled ParseMLP matches unaligned fallback bit-for-bit.
	mAligned, err := ParseMLP(raw)
	if err != nil {
		t.Fatalf("ParseMLP(aligned): %v", err)
	}
	unaligned := make([]byte, len(raw)+1)
	copy(unaligned[1:], raw)
	mUnaligned, err := ParseMLP(unaligned[1:])
	if err != nil {
		t.Fatalf("ParseMLP(unaligned): %v", err)
	}

	feat := make([]float32, MLPInputDim)
	for i := range feat {
		if i%3 == 0 {
			feat[i] = float32(i+1) * 0.05
		}
	}
	wantScore, err := mAligned.Score(feat)
	if err != nil {
		t.Fatal(err)
	}
	gotUnaligned, err := mUnaligned.Score(feat)
	if err != nil || gotUnaligned != wantScore {
		t.Fatalf("unaligned MLP score = (%v, %v), want (%v, nil)", gotUnaligned, err, wantScore)
	}

	// 2. Concurrent first-touch lazy transpose via LoadMLP + post-transpose file unlock check.
	tmpFile := filepath.Join(t.TempDir(), "lazy_rerank.bin")
	if err := os.WriteFile(tmpFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mLazy, err := LoadMLP(tmpFile)
	if err != nil {
		t.Fatalf("LoadMLP: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				sc, sErr := mLazy.Score(feat)
				if sErr != nil || sc != wantScore {
					t.Errorf("concurrent lazy MLP Score = (%v, %v), want %v", sc, sErr, wantScore)
					return
				}
			}
		}()
	}
	wg.Wait()

	// Lazy transpose unmaps tmpFile as soon as weights are materialized, even before Close().
	if err := os.WriteFile(tmpFile, []byte("unlocked-after-first-score"), 0o600); err != nil {
		_ = mLazy.Close()
		t.Fatalf("expected tmpFile unlocked immediately after lazy transpose: %v", err)
	}
	if err := mLazy.Close(); err != nil {
		t.Fatalf("mLazy.Close(): %v", err)
	}
}
