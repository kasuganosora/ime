//go:build linux

package imecore

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func monoNow() time.Time { return time.Now() }

func monoSince(start time.Time) time.Duration { return time.Since(start) }

func processPrivateMemoryBytes(t *testing.T) (uint64, bool) {
	t.Helper()
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "RssAnon:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, err := strconv.ParseUint(fields[1], 10, 64)
				if err == nil {
					return kb * 1024, true
				}
			}
		}
	}
	return 0, false
}

func processHandleCount(t *testing.T) (uint32, bool) {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, false
	}
	return uint32(len(entries)), true
}

func assertNoMappedPathVMAs(t *testing.T, substr string) {
	t.Helper()
	b, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		t.Fatalf("read /proc/self/maps: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, substr) {
			t.Fatalf("leaked VMA still mapped after Engine.Close(): %s", line)
		}
	}
}

// prepareDictDirForBenchmark detects virtual/network mounts on Linux (such as WSL2 9p/drvfs
// mounts under /mnt/*, NFS, CIFS, or VM shared folders where per-file stat/open RPCs add
// cross-VM latency) and stages dicts/*.bin into a native local temp directory so LoadDataDir
// measures native Linux mmap latency rather than host-guest RPC latency.
func prepareDictDirForBenchmark(t *testing.T, dir string, bins []string) string {
	t.Helper()
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	mounts, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return dir
	}
	bestLen := -1
	bestDev, bestFSType := "", ""
	for _, line := range strings.Split(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mp := strings.ReplaceAll(fields[1], `\040`, " ")
		if absDir == mp || mp == "/" || strings.HasPrefix(absDir, mp+"/") {
			if len(mp) > bestLen {
				bestLen = len(mp)
				bestDev = fields[0]
				bestFSType = fields[2]
			}
		}
	}
	isVirtualOrNet := bestDev == "drvfs"
	switch bestFSType {
	case "9p", "drvfs", "cifs", "smb3", "nfs", "nfs4", "vboxsf", "vmhgfs", "fuse.sshfs", "fuse.rclone":
		isVirtualOrNet = true
	}
	if !isVirtualOrNet {
		return dir
	}

	staged := t.TempDir()
	t.Logf("staging dicts/*.bin from virtual/network mount (%s, fstype=%s) to native %s", bestDev, bestFSType, staged)
	for _, name := range bins {
		copyFileForTest(t, filepath.Join(dir, name), filepath.Join(staged, name))
	}
	return staged
}

// TestLinuxUserDictLockHelperProcess simulates a running desktop Sora (Fcitx5/IBus)
// daemon holding the single-writer flock on its desktop user.dict.
func TestLinuxUserDictLockHelperProcess(t *testing.T) {
	path := os.Getenv("IMECORE_LOCK_HELPER_PATH")
	if path == "" {
		return
	}
	eng := NewEngine(DefaultConfig())
	if err := eng.UserDict().OpenUserDict(path, 30*time.Second); err != nil {
		fmt.Fprintf(os.Stderr, "helper OpenUserDict failed: %v\n", err)
		os.Exit(2)
	}
	eng.LearnPinyin("桌面初始词", "zhuo mian chu shi ci")
	if err := eng.UserDict().Flush(); err != nil {
		fmt.Fprintf(os.Stderr, "helper Flush failed: %v\n", err)
		os.Exit(3)
	}
	fmt.Println("READY")
	_ = os.Stdout.Sync()

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		if scanner.Text() == "LEARN_AND_EXIT" {
			eng.LearnPinyin("桌面新学词", "zhuo mian xin xue ci")
			break
		}
	}
	if err := eng.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "helper Close failed: %v\n", err)
		os.Exit(4)
	}
}

func TestLinuxConcurrentDesktopAndEmbeddedUserDictZeroLockConflict(t *testing.T) {
	tmp := t.TempDir()
	desktopPath := filepath.Join(tmp, "desktop", "imecore", "user.dict")
	embeddedCopyPath := filepath.Join(tmp, "embedded", "ime", "user.dict")
	embeddedImportPath := filepath.Join(tmp, "embedded_import", "ime", "user.dict")

	// Start a separate OS process simulating desktop Sora holding flock on desktopPath.
	cmd := exec.Command(os.Args[0], "-test.run=^TestLinuxUserDictLockHelperProcess$")
	cmd.Env = append(os.Environ(), "IMECORE_LOCK_HELPER_PATH="+desktopPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start desktop helper process: %v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	readyLine, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(readyLine) != "READY" {
		t.Fatalf("desktop helper did not become ready: line=%q err=%v", readyLine, err)
	}

	// 1. Confirm sharing the same desktop user.dict triggers the expected Linux flock conflict.
	conflictEng := NewEngine(DefaultConfig())
	if err := conflictEng.UserDict().OpenUserDict(desktopPath, 30*time.Second); err == nil {
		_ = conflictEng.Close()
		t.Fatal("expected flock conflict when opening desktop user.dict concurrently from another process")
	}
	_ = conflictEng.Close()

	// Measure baseline resources before embedded engine startup.
	fdBefore, _ := processHandleCount(t)
	gBefore := runtime.NumGoroutine()

	// 2. Embedded path A: first-launch one-way copy of desktop user.dict (never copying .lock), then OpenUserDict.
	if err := os.MkdirAll(filepath.Dir(embeddedCopyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	srcData, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("read desktop user.dict while locked by desktop process: %v", err)
	}
	if err := os.WriteFile(embeddedCopyPath, srcData, 0o600); err != nil {
		t.Fatal(err)
	}

	embEng := NewEngine(DefaultConfig())
	dictSample := filepath.Join(tmp, "embedded_dicts")
	if err := os.MkdirAll(dictSample, 0o700); err != nil {
		t.Fatal(err)
	}
	v2Dict, _, err := CompileIMCDv2(buildRichIMCDv1Fixture())
	if err != nil {
		t.Fatalf("CompileIMCDv2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dictSample, "imecore_dict.bin"), v2Dict, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := embEng.LoadDataDir(dictSample); err != nil {
		_ = embEng.Close()
		t.Fatalf("embedded LoadDataDir: %v", err)
	}
	if err := embEng.UserDict().OpenUserDict(embeddedCopyPath, 30*time.Second); err != nil {
		_ = embEng.Close()
		t.Fatalf("embedded OpenUserDict(%s) failed: %v", embeddedCopyPath, err)
	}
	if embEng.UserDict().WordCount("桌面初始词") != 1 {
		_ = embEng.Close()
		t.Fatalf("expected one-way copied desktop word, got count=%d", embEng.UserDict().WordCount("桌面初始词"))
	}
	embSess := embEng.NewSession()
	embSess.SetInput("nihao")
	if sel := embSess.SelectOnPage(0); !sel.Handled || !sel.Done || sel.Committed != "你好" {
		_ = embEng.Close()
		t.Fatalf("embedded session select(nihao) = %+v, want 你好", sel)
	}
	embEng.LearnPinyin("游戏内词条", "you xi nei ci tiao")
	if err := embEng.Close(); err != nil {
		t.Fatalf("embEng.Close(): %v", err)
	}
	assertNoMappedPathVMAs(t, dictSample)

	// 3. Embedded path B: OpenUserDict on fresh isolated path, then one-way LoadUserDict(desktopPath), then Close().
	embEng2 := NewEngine(DefaultConfig())
	if err := embEng2.UserDict().OpenUserDict(embeddedImportPath, 30*time.Second); err != nil {
		t.Fatalf("embedded2 OpenUserDict(%s) failed: %v", embeddedImportPath, err)
	}
	if imported, err := embEng2.LoadUserDict(desktopPath); err != nil || imported < 1 {
		_ = embEng2.Close()
		t.Fatalf("LoadUserDict(desktopPath) = (%d, %v), want (>=1, nil)", imported, err)
	}
	embEng2.LearnPinyin("游戏二词条", "you xi er ci tiao")
	if err := embEng2.Close(); err != nil {
		t.Fatalf("embEng2.Close(): %v", err)
	}

	// Verify clean teardown: 30s autosave timer goroutines and lock fds must not leak.
	fdAfter, _ := processHandleCount(t)
	if int64(fdAfter)-int64(fdBefore) > 2 {
		t.Fatalf("fd leak after embedded Engine.Close(): before=%d after=%d", fdBefore, fdAfter)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > gBefore+1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if gAfter := runtime.NumGoroutine(); gAfter > gBefore+1 {
		t.Fatalf("goroutine leak after embedded Engine.Close(): before=%d after=%d", gBefore, gAfter)
	}

	// 4. Signal desktop helper to learn its own new word and exit cleanly.
	if _, err := io.WriteString(stdin, "LEARN_AND_EXIT\n"); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("desktop helper process failed: %v", err)
	}

	// 5. Verify desktop and embedded user.dict files persisted independently without clobbering each other.
	checkDesktop := NewUserDict()
	if _, err := checkDesktop.LoadFile(desktopPath); err != nil {
		t.Fatalf("reload desktop user.dict: %v", err)
	}
	if checkDesktop.WordCount("桌面初始词") != 1 || checkDesktop.WordCount("桌面新学词") != 1 || checkDesktop.WordCount("游戏内词条") != 0 {
		t.Fatalf("desktop user.dict state unexpected: init=%d new=%d game=%d",
			checkDesktop.WordCount("桌面初始词"), checkDesktop.WordCount("桌面新学词"), checkDesktop.WordCount("游戏内词条"))
	}

	checkEmb := NewUserDict()
	if _, err := checkEmb.LoadFile(embeddedCopyPath); err != nil {
		t.Fatalf("reload embedded user.dict: %v", err)
	}
	if checkEmb.WordCount("桌面初始词") != 1 || checkEmb.WordCount("游戏内词条") != 1 || checkEmb.WordCount("桌面新学词") != 0 {
		t.Fatalf("embedded user.dict state unexpected: init=%d game=%d desktopNew=%d",
			checkEmb.WordCount("桌面初始词"), checkEmb.WordCount("游戏内词条"), checkEmb.WordCount("桌面新学词"))
	}

	checkEmb2 := NewUserDict()
	if _, err := checkEmb2.LoadFile(embeddedImportPath); err != nil {
		t.Fatalf("reload embedded2 user.dict: %v", err)
	}
	if checkEmb2.WordCount("桌面初始词") != 1 || checkEmb2.WordCount("游戏二词条") != 1 {
		t.Fatalf("embedded2 user.dict state unexpected: init=%d game2=%d",
			checkEmb2.WordCount("桌面初始词"), checkEmb2.WordCount("游戏二词条"))
	}
}
