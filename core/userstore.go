package imecore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A snapshot keeps the first three TSV columns readable. Periodic writes
// append one complete line of absolute replacements (zero count without a pin = deletion).
// Replaying a batch twice is safe, and a torn final batch is ignored.
const (
	userHeader   = "# imecore userdict v2"
	deltaPrefix  = "#delta\t"
	compactAfter = 64
)

type diskWord struct {
	Word     string             `json:"word,omitempty"`
	Pinyin   string             `json:"py,omitempty"`
	Count    int                `json:"count,omitempty"`
	Used     int64              `json:"used,omitempty"`
	Weight   float64            `json:"weight,omitempty"`
	Pinned   bool               `json:"pin,omitempty"`
	Seq      uint64             `json:"seq,omitempty"`
	Contexts map[string]float64 `json:"prev,omitempty"`
}

type userStore struct {
	lifecycle  sync.Mutex
	io         sync.Mutex
	path       string
	stop, done chan struct{}
	batches    int
	unlock     func()
}

func (u *UserDict) snapshotLocked(all bool) []diskWord {
	var rows []diskWord
	add := func(w *UserWord) {
		rows = append(rows, diskWord{Word: w.Word, Pinyin: strings.Join(w.Syls, " "), Count: w.Count,
			Used: w.LastUsed, Weight: w.Weight, Pinned: w.Pinned, Seq: w.seq, Contexts: maps.Clone(w.Contexts)})
	}
	if all {
		rows = make([]diskWord, 0, len(u.words))
		for _, w := range u.words {
			add(w)
		}
	} else {
		for key := range u.pending {
			if w := u.words[key]; w != nil {
				add(w)
			} else {
				word, py, _ := strings.Cut(key, "\x00")
				rows = append(rows, diskWord{Word: word, Pinyin: py})
			}
		}
	}
	return rows
}

func writeSnapshot(path string, rows []diskWord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".imecore-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	buf := bufio.NewWriter(f)
	fmt.Fprintln(buf, userHeader)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Seq < rows[j].Seq })
	for _, r := range rows {
		fmt.Fprintf(buf, "%s\t%s\t%d\t", r.Word, r.Pinyin, r.Count)
		r.Word, r.Pinyin, r.Count = "", "", 0
		meta, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(meta)
		buf.WriteByte('\n')
	}
	if err := buf.Flush(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func appendChanges(path string, rows []diskWord) error {
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(append([]byte(deltaPrefix), data...), '\n'))
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (u *UserDict) SaveFile(path string) error {
	if u == nil {
		return errors.New("nil user dictionary")
	}
	u.store.io.Lock()
	defer u.store.io.Unlock()
	u.mu.RLock()
	rows := u.snapshotLocked(true)
	u.mu.RUnlock()
	return writeSnapshot(path, rows)
}

type userSnapshot struct {
	rows    []diskWord
	batches int // -1 means a new snapshot is needed before appending
}

func readUserWords(path string, now int64) (*userSnapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	words := make(map[string]diskWord)
	reader := bufio.NewReader(f)
	v2 := false
	batches := -1
	var seq uint64
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if err == io.EOF {
			if len(line) == 0 {
				break
			}
			// Never append data to a file without a terminating newline.
			batches = -1
			if v2 && (strings.HasPrefix(line, deltaPrefix) || strings.HasPrefix(deltaPrefix, line)) {
				break
			}
		}
		line = strings.TrimRight(line, "\r\n")
		if line == userHeader {
			v2 = true
			if err != io.EOF {
				batches = 0
			}
			continue
		}
		if v2 && strings.HasPrefix(line, deltaPrefix+"[") {
			batches++
			var batch []diskWord
			if err := json.Unmarshal([]byte(line[len(deltaPrefix):]), &batch); err != nil {
				return nil, err
			}
			for _, r := range batch {
				key := r.Word + "\x00" + r.Pinyin
				if r.Count == 0 && !r.Pinned {
					delete(words, key)
				} else {
					words[key] = r
				}
			}
			continue
		}
		if line == "" || (!v2 && strings.HasPrefix(line, "#")) {
			continue
		}
		cols := strings.SplitN(line, "\t", 4)
		if len(cols) < 3 {
			if v2 {
				return nil, errors.New("incomplete user dictionary row")
			}
			continue
		}
		count, err := strconv.Atoi(cols[2])
		if err != nil || count < 0 || count == 0 && !v2 {
			if v2 {
				return nil, errors.New("invalid user word count")
			}
			continue
		}
		seq++
		var r diskWord
		if v2 {
			if len(cols) != 4 {
				return nil, errors.New("missing user word metadata")
			}
			if err := json.Unmarshal([]byte(cols[3]), &r); err != nil {
				return nil, err
			}
		} else {
			r.Used, r.Weight, r.Seq = now, float64(count), seq
		}
		r.Word, r.Pinyin, r.Count = cols[0], cols[1], count
		words[r.Word+"\x00"+r.Pinyin] = r
	}
	rows := make([]diskWord, 0, len(words))
	for _, r := range words {
		if r.Count < 0 || r.Count == 0 && !r.Pinned || r.Weight < 0 || len(r.Contexts) > maxContexts || normalizeReading(r.Word, strings.Fields(r.Pinyin)) == nil {
			return nil, errors.New("invalid user dictionary entry")
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Seq < rows[j].Seq })
	return &userSnapshot{rows: rows, batches: batches}, nil
}

// LoadFile accepts legacy TSV files and new snapshots with incremental batches.
func (u *UserDict) LoadFile(path string) (int, error) {
	if u == nil {
		return 0, errors.New("nil user dictionary")
	}
	u.store.io.Lock()
	defer u.store.io.Unlock()
	snapshot, err := readUserWords(path, u.now().Unix())
	if err != nil {
		return 0, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.restoreLocked(snapshot.rows)
}

func (u *UserDict) restoreLocked(rows []diskWord) (int, error) {
	pins := 0
	for _, r := range rows {
		if r.Pinned {
			pins++
		}
	}
	if pins > u.capacity {
		return 0, errors.New("user capacity below pinned word count")
	}
	for _, r := range rows {
		syls := normalizeReading(r.Word, strings.Fields(r.Pinyin))
		if old := u.words[userWordKey(r.Word, syls)]; old != nil {
			u.removeLocked(old)
		}
		// Preserve sequence gaps so a future delta sorts after older records.
		u.nextSeq = max(u.nextSeq+1, r.Seq)
		w := &UserWord{Word: r.Word, Syls: syls, Count: r.Count, Weight: r.Weight, Pinned: r.Pinned,
			Contexts: r.Contexts, LastUsed: r.Used, seq: u.nextSeq, heapIndex: -1}
		if u.insertLocked(w) {
			u.updateLocked(w)
		}
	}
	return len(rows), nil
}

// OpenUserDict starts the managed writer on a new engine. Explicit LoadFile
// and SaveFile remain available for one-off imports/exports without a timer.
func (u *UserDict) OpenUserDict(path string, interval time.Duration) error {
	st := &u.store
	st.lifecycle.Lock()
	defer st.lifecycle.Unlock()
	if path == "" || interval <= 0 || st.stop != nil || u.Len() != 0 {
		return errors.New("invalid path, interval or nonempty user dictionary")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	unlock, err := lockUserFile(path)
	if err != nil {
		return err
	}
	st.io.Lock()
	defer st.io.Unlock()
	snapshot, err := readUserWords(path, u.now().Unix())
	if errors.Is(err, os.ErrNotExist) {
		snapshot = &userSnapshot{batches: -1}
	} else if err != nil {
		unlock()
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.words) != 0 {
		unlock()
		return errors.New("user dictionary changed while opening")
	}
	if _, err := u.restoreLocked(snapshot.rows); err != nil {
		unlock()
		return err
	}
	st.path, st.unlock = path, unlock
	st.batches = snapshot.batches
	if len(u.words) != len(snapshot.rows) {
		// Entries dropped while applying a lower capacity must not reappear.
		st.batches = -1
	}
	st.stop, st.done = make(chan struct{}), make(chan struct{})
	u.pending = make(map[string]bool)
	go func() {
		defer close(st.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := u.Flush(); err != nil {
					fmt.Fprintln(os.Stderr, "imecore: saving user dictionary:", err)
				}
			case <-st.stop:
				return
			}
		}
	}()
	return nil
}

func (u *UserDict) Flush() error {
	st := &u.store
	st.io.Lock()
	defer st.io.Unlock()
	u.mu.Lock()
	if len(u.pending) == 0 {
		u.mu.Unlock()
		return nil
	}
	full := st.batches < 0 || st.batches >= compactAfter
	rows := u.snapshotLocked(full)
	dirty := u.pending
	u.pending = make(map[string]bool)
	u.mu.Unlock()

	var err error
	if full {
		err = writeSnapshot(st.path, rows)
	} else {
		err = appendChanges(st.path, rows)
	}
	if err != nil {
		// Leave concurrent selections intact. Retry as a snapshot in case
		// the append wrote only a prefix of the batch.
		u.mu.Lock()
		maps.Copy(u.pending, dirty)
		u.mu.Unlock()
		st.batches = compactAfter
		return err
	}
	if full {
		st.batches = 0
	} else {
		st.batches++
	}
	return nil
}

// Close stops the timer and compacts outstanding changes before returning.
func (u *UserDict) Close() error {
	st := &u.store
	st.lifecycle.Lock()
	defer st.lifecycle.Unlock()
	if st.stop == nil {
		return nil
	}
	close(st.stop)
	<-st.done
	st.stop = nil
	defer st.unlock()
	st.io.Lock()
	defer st.io.Unlock()
	u.mu.Lock()
	dirty := len(u.pending) > 0 || st.batches > 0
	u.pending = nil
	var rows []diskWord
	if dirty {
		rows = u.snapshotLocked(true)
	}
	u.mu.Unlock()
	if dirty {
		return writeSnapshot(st.path, rows)
	}
	return nil
}
