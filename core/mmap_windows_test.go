//go:build windows

package imecore

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcess       = kernel32DLL.NewProc("GetCurrentProcess")
	procGetProcessHandleCount   = kernel32DLL.NewProc("GetProcessHandleCount")
	procK32GetProcessMemoryInfo = kernel32DLL.NewProc("K32GetProcessMemoryInfo")
	procQueryPerformanceCounter = kernel32DLL.NewProc("QueryPerformanceCounter")
	procQueryPerformanceFreq    = kernel32DLL.NewProc("QueryPerformanceFrequency")
)

type winProcessMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

func monoNow() int64 {
	var v int64
	_, _, _ = procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&v)))
	return v
}

func monoSince(start int64) time.Duration {
	now := monoNow()
	var freq int64
	_, _, _ = procQueryPerformanceFreq.Call(uintptr(unsafe.Pointer(&freq)))
	if freq <= 0 || now <= start {
		return 0
	}
	diff := now - start
	sec := diff / freq
	rem := diff % freq
	return time.Duration(sec)*time.Second + time.Duration((rem*1e9)/freq)
}

func processPrivateMemoryBytes(t *testing.T) (uint64, bool) {
	t.Helper()
	h, _, _ := procGetCurrentProcess.Call()
	var pmc winProcessMemoryCountersEx
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, err := procK32GetProcessMemoryInfo.Call(h, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
	if r1 == 0 {
		t.Logf("K32GetProcessMemoryInfo failed: %v", err)
		return 0, false
	}
	return uint64(pmc.PrivateUsage), true
}

func processHandleCount(t *testing.T) (uint32, bool) {
	t.Helper()
	h, _, _ := procGetCurrentProcess.Call()
	var count uint32
	r1, _, err := procGetProcessHandleCount.Call(h, uintptr(unsafe.Pointer(&count)))
	if r1 == 0 {
		t.Logf("GetProcessHandleCount failed: %v", err)
		return 0, false
	}
	return count, true
}

func assertNoMappedPathVMAs(t *testing.T, _ string) {
	t.Helper()
}

func prepareDictDirForBenchmark(t *testing.T, dir string, _ []string) string {
	t.Helper()
	return dir
}

func TestWindowsMmapZeroHandleLeakAndUnmapUnlocksFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "win_mmap_probe.bin")
	payload := make([]byte, 128*1024)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	h0, ok := processHandleCount(t)
	if !ok {
		t.Fatal("GetProcessHandleCount unavailable")
	}

	const rounds = 32
	for i := 0; i < rounds; i++ {
		data, mapped, err := mmapReadOnly(path)
		if err != nil {
			t.Fatalf("round %d mmapReadOnly: %v", i, err)
		}
		if !mapped {
			t.Fatalf("round %d expected mapped=true on Windows", i)
		}
		if len(data) != len(payload) || data[0] != payload[0] || data[len(data)-1] != payload[len(payload)-1] {
			_ = munmapReadOnly(data, mapped)
			t.Fatalf("round %d mapped content mismatch", i)
		}

		// On the first round, verify the Windows kernel holds a live file-backed section view:
		// truncating/overwriting the file while mapped must fail (ERROR_USER_MAPPED_FILE / 1224),
		// proving this is a genuine zero-copy Win32 mapping rather than an os.ReadFile heap copy.
		if i == 0 {
			if err := os.WriteFile(path, []byte("blocked-while-mapped"), 0o600); err == nil {
				_ = munmapReadOnly(data, mapped)
				t.Fatal("os.WriteFile(O_TRUNC) unexpectedly succeeded while view was mapped; mapping may not be file-backed")
			}
		}

		if err := munmapReadOnly(data, mapped); err != nil {
			t.Fatalf("round %d munmapReadOnly: %v", i, err)
		}
	}

	h1, _ := processHandleCount(t)
	// Across 32 map/unmap cycles, leaking even 1 handle per cycle raises handle count by >= 32.
	if int64(h1)-int64(h0) >= rounds {
		t.Fatalf("Win32 handle leak across %d map/unmap rounds: before=%d after=%d", rounds, h0, h1)
	}

	// File must be immediately replaceable and deletable right after munmapReadOnly.
	if err := os.WriteFile(path, []byte("updated"), 0o600); err != nil {
		t.Fatalf("os.WriteFile after munmapReadOnly failed: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("os.Remove after munmapReadOnly failed: %v", err)
	}
}

func TestWindowsMmapUnicodeAndExtendedLongPath(t *testing.T) {
	base := t.TempDir()
	payload := []byte("WIN32-UNICODE-AND-LONG-PATH-MMAP-VERIFY")

	// 1. Non-ASCII UTF-8 (Chinese + emoji/BMP + supplementary plane) on stack UTF-16 fast path.
	uniDir := filepath.Join(base, "中文词库_Sora_𠀀")
	if err := os.MkdirAll(uniDir, 0o700); err != nil {
		t.Fatal(err)
	}
	uniFile := filepath.Join(uniDir, "词典.bin")
	if err := os.WriteFile(uniFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	data, mapped, err := mmapReadOnly(uniFile)
	if err != nil || !mapped || string(data) != string(payload) {
		_ = munmapReadOnly(data, mapped)
		t.Fatalf("Unicode path mmapReadOnly failed: mapped=%v err=%v", mapped, err)
	}
	if err := munmapReadOnly(data, mapped); err != nil {
		t.Fatalf("Unicode path munmapReadOnly: %v", err)
	}

	// 2. Extended-length path exceeding Windows MAX_PATH (260 chars).
	longDir := base
	seg := "sora_long_path_segment_0123456789_"
	for len(longDir) < 280 {
		longDir = filepath.Join(longDir, seg)
	}
	if err := os.MkdirAll(longDir, 0o700); err != nil {
		t.Skipf("filesystem/policy does not support >MAX_PATH temp dirs: %v", err)
	}
	longFile := filepath.Join(longDir, "imecore_long.bin")
	if err := os.WriteFile(longFile, payload, 0o600); err != nil {
		t.Fatalf("WriteFile(>MAX_PATH): %v", err)
	}
	data2, mapped2, err := mmapReadOnly(longFile)
	if err != nil || !mapped2 || string(data2) != string(payload) {
		_ = munmapReadOnly(data2, mapped2)
		t.Fatalf(">MAX_PATH mmapReadOnly(len=%d) failed: mapped=%v err=%v", len(longFile), mapped2, err)
	}
	if err := munmapReadOnly(data2, mapped2); err != nil {
		t.Fatalf(">MAX_PATH munmapReadOnly: %v", err)
	}

	// 3. Empty path and embedded NUL byte must fail cleanly without panicking.
	if _, _, err := mmapReadOnly(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, _, err := mmapReadOnly("bad\x00path.bin"); err == nil {
		t.Fatal("expected error for path containing NUL")
	}
}
