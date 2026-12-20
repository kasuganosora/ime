package imecore

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func readUserFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMigrateAndRecoverUserDeltas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.dict")
	if err := os.WriteFile(path, []byte("# imecore userdict v1\n你\tni\t3\n好\thao\t4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	u := NewUserDict()
	now := time.Unix(1700000000, 0)
	u.now = func() time.Time { return now }
	if err := u.OpenUserDict(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if u.WordCount("你") != 3 || u.WordCount("好") != 4 {
		t.Fatal("legacy import failed")
	}
	ni := []string{"ni"}
	hao := []string{"hao"}
	u.LearnWithContext("今天", "你", ni)
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	base := readUserFile(t, path)
	if !bytes.HasPrefix(base, []byte(userHeader)) {
		t.Fatal("missing snapshot")
	}
	now = now.Add(frequencyHalfLife)
	u.LearnWithContext("今天", "你", ni)
	u.LearnWithContext("今天", "你", ni)
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	data := readUserFile(t, path)
	if !bytes.HasPrefix(data, base) || bytes.Count(data[len(base):], []byte("你")) != 1 || bytes.Contains(data[len(base):], []byte("好")) {
		t.Fatalf("expected a coalesced single-word change: %s", data)
	}
	if !u.Delete("好", hao) || !u.SetPinned("号", hao, true) {
		t.Fatal("delete/pin")
	}
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	data = readUserFile(t, path)
	if err := u.Flush(); err != nil || !bytes.Equal(data, readUserFile(t, path)) {
		t.Fatal("idle flush wrote data")
	}
	// Simulate a replayed batch followed by a crash before the last newline.
	recovered := filepath.Join(t.TempDir(), "crash.dict")
	data = append(data, data[len(base):]...)
	data = append(data, []byte(deltaPrefix+"[{\"word\":")...)
	if err := os.WriteFile(recovered, data, 0600); err != nil {
		t.Fatal(err)
	}
	v := NewUserDict()
	v.now = u.now
	if err := v.OpenUserDict(recovered, time.Hour); err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if v.WordCount("你") != 6 || v.effectiveCount("你") != 4 || v.WordCount("好") != 0 || !v.IsPinned("号", hao) || v.WordCount("号") != 0 {
		t.Fatalf("replayed incorrect state: %s", data)
	}
	if got := v.continuations("今天"); len(got) != 1 || got[0].Word != "你" || got[0].Score != 7500 {
		t.Fatalf("context not restored: %+v", got)
	}
	v.Learn("你", ni)
	if err := v.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	w := NewUserDict()
	if _, err := w.LoadFile(recovered); err != nil || w.WordCount("你") != 7 {
		t.Fatalf("torn tail not repaired: %v", err)
	}
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(readUserFile(t, path), []byte(deltaPrefix)) {
		t.Fatal("close should compact")
	}
}

func TestAutosaveRetryAndSingleWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "user.dict")
	u := NewUserDict()
	if err := u.OpenUserDict(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	v := NewUserDict()
	if runtime.GOOS == "linux" {
		if err := v.OpenUserDict(path, time.Hour); err == nil {
			v.Close()
			t.Fatal("two writers")
		}
	}
	u.Learn("你", []string{"ni"})
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	// Simulate a failed append, then make another selection before retrying.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	u.Learn("好", []string{"hao"})
	if err := u.Flush(); err == nil {
		t.Fatal("append to missing snapshot succeeded")
	}
	u.Learn("好", []string{"hao"})
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	u.Learn("你", []string{"ni"})
	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if err := v.OpenUserDict(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if v.WordCount("你") != 2 || v.WordCount("好") != 2 {
		t.Fatal("lost writes during retry or close")
	}
}

func TestPeriodicUserSaveUnderConcurrentSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.dict")
	u := NewUserDict()
	if err := u.OpenUserDict(path, 5*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	var wg sync.WaitGroup
	for j := 0; j < 4; j++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				u.LearnWithContext("你", "好", []string{"hao"})
				u.Lookup([]string{"hao"}, false)
				u.continuations("你")
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		v := NewUserDict()
		if _, err := v.LoadFile(path); err == nil && v.WordCount("好") == 400 {
			info, err := os.Stat(path)
			if err != nil || runtime.GOOS == "linux" && info.Mode().Perm()&0077 != 0 {
				t.Fatal("expected private snapshot")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timer did not persist all selections without Close")
}

func TestInvalidBatchNeverOverwritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.dict")
	bad := []byte(userHeader + "\n" + deltaPrefix + "broken\n")
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	u := NewUserDict()
	if err := u.OpenUserDict(path, time.Hour); err == nil {
		u.Close()
		t.Fatal("expected bad batch to fail")
	}
	if !bytes.Equal(bad, readUserFile(t, path)) {
		t.Fatal("broken file overwritten")
	}
}

func TestReopenAppendsWithoutRewritingAndKeepsSequence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.dict")
	py := []string{"ni"}
	u := NewUserDict()
	for i := 0; i < 12; i++ {
		u.Learn("拟", py)
	}
	u.Delete("拟", py)
	u.Learn("你", py)
	if err := u.SaveFile(path); err != nil {
		t.Fatal(err)
	}
	base := readUserFile(t, path)
	v := NewUserDict()
	if err := v.OpenUserDict(path, time.Hour); err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.Learn("妮", py)
	if err := v.Flush(); err != nil {
		t.Fatal(err)
	}
	data := readUserFile(t, path)
	if !bytes.HasPrefix(data, append(base, []byte(deltaPrefix)...)) {
		t.Fatalf("expected append after reopening, got %s", data)
	}
	w := NewUserDict()
	if _, err := w.LoadFile(path); err != nil {
		t.Fatal(err)
	}
	if got := w.Lookup(py, false); len(got) != 2 || got[0].Word != "妮" {
		t.Fatalf("lost sequence order: %+v", got)
	}
}
