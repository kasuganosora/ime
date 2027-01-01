// Command assoc_counts mines next-token evidence from clean, sentence-separated
// Han runs. Unknown tokens or punctuation break a pair. No test data is needed.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type token struct {
	id     uint32
	weight float64
}

type lexicon struct {
	vocab  map[string]token
	total  float64
	maxLen int
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func loadLexicon(path string) lexicon {
	f, err := os.Open(path)
	must(err)
	defer f.Close()
	l := lexicon{vocab: make(map[string]token)}
	s := bufio.NewScanner(f)
	id := 0
	for s.Scan() {
		parts := strings.Split(s.Text(), "\t")
		if len(parts) != 2 {
			panic("invalid vocabulary")
		}
		id++
		freq, err := strconv.ParseFloat(parts[1], 64)
		must(err)
		if freq <= 0 {
			continue
		}
		l.vocab[parts[0]] = token{uint32(id), freq}
		l.maxLen = max(l.maxLen, utf8.RuneCountInString(parts[0]))
		l.total += freq
	}
	must(s.Err())
	if l.total <= 1 || l.maxLen > 12 {
		panic("invalid vocabulary")
	}
	for w, t := range l.vocab {
		t.weight = math.Log(l.total / t.weight)
		l.vocab[w] = t
	}
	return l
}

// Solve for the maximum-probability segmentation under unigram weights.
// A longer token wins an exact tie. A gap gets no id and cannot bridge words.
func (l *lexicon) count(s string, counts map[uint64]uint32) int {
	var pos, end [98]int
	var weight [98]float64
	var ids [98]uint32
	n := 0
	for ix := range s {
		if n >= 96 {
			panic("long clause")
		}
		pos[n] = ix
		n++
	}
	pos[n] = len(s)
	for i := n - 1; i >= 0; i-- {
		weight[i] = math.Log(l.total) + weight[i+1]
		end[i] = i + 1
		for j := i + 1; j <= min(n, i+l.maxLen); j++ {
			if t, ok := l.vocab[s[pos[i]:pos[j]]]; ok {
				w := t.weight + weight[j]
				if w <= weight[i] {
					weight[i], end[i], ids[i] = w, j, t.id
				}
			}
		}
	}
	var prev uint32
	events := 0
	for i := 0; i < n; i = end[i] {
		if prev != 0 && ids[i] != 0 && prev != ids[i] {
			key := uint64(prev)<<32 | uint64(ids[i])
			counts[key]++
			events++
		}
		prev = ids[i]
	}
	return events
}

func exclusive(path string) (*os.File, *bufio.Writer) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(err)
	return f, bufio.NewWriterSize(f, 4<<20)
}

func main() {
	v := flag.String("vocab", "", "word and unigram frequency TSV")
	out := flag.String("out", "", "output prefix")
	skip := flag.String("exclude", "", "comma-separated sentence fingerprint files")
	flag.Parse()
	if *v == "" || *out == "" || flag.NArg() == 0 {
		panic("expected vocab, out and inputs")
	}
	lex := loadLexicon(*v)
	seen := make(map[[16]byte]struct{})
	for _, path := range strings.Split(*skip, ",") {
		if path == "" {
			continue
		}
		b, err := os.ReadFile(path)
		must(err)
		if len(b)%16 != 0 {
			panic("broken sentence id file")
		}
		for i := 0; i < len(b); i += 16 {
			seen[[16]byte(b[i:i+16])] = struct{}{}
		}
	}
	h, wh := exclusive(*out + ".ids")
	counts := make(map[uint64]uint32)
	for _, path := range flag.Args() {
		lines, unique, events := 0, 0, 0
		f, err := os.Open(path)
		must(err)
		s := bufio.NewScanner(f)
		for s.Scan() {
			lines++
			text := s.Text()
			compact := strings.ReplaceAll(text, " ", "")
			sum := sha256.Sum256([]byte(compact))
			hash := [16]byte(sum[:16])
			if _, exists := seen[hash]; exists {
				continue
			}
			seen[hash] = struct{}{}
			_, err = wh.Write(hash[:])
			must(err)
			unique++
			for _, piece := range strings.Split(text, " ") {
				events += lex.count(piece, counts)
			}
		}
		must(s.Err())
		must(f.Close())
		fmt.Printf("%s lines=%d unique=%d events=%d pairs=%d\n", path, lines, unique, events, len(counts))
	}
	must(wh.Flush())
	must(h.Close())
	keys := make([]uint64, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	f, w := exclusive(*out + ".bin")
	var row [12]byte
	for _, k := range keys {
		binary.LittleEndian.PutUint64(row[:8], k)
		binary.LittleEndian.PutUint32(row[8:], counts[k])
		_, err := w.Write(row[:])
		must(err)
	}
	must(w.Flush())
	must(f.Close())
}
