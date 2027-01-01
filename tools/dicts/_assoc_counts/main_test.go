package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCountBoundariesAndViterbi(t *testing.T) {
	file := filepath.Join(t.TempDir(), "vocab.tsv")
	if err := os.WriteFile(file, []byte("今天\t100\n好\t50\n天气\t70\n今\t1\n天\t1\n气\t1\n错\t0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lex := loadLexicon(file)
	for _, tc := range []struct {
		text     string
		expected map[uint64]uint32
	}{
		{"今天天气好", map[uint64]uint32{1<<32 | 3: 1, 3<<32 | 2: 1}},
		{"今天错天气好", map[uint64]uint32{3<<32 | 2: 1}},
		{"今天天气天气", map[uint64]uint32{1<<32 | 3: 1}},
		{"今天！天气", map[uint64]uint32{}},
		{"今天 天气", map[uint64]uint32{}},
		{"今天好今天好", map[uint64]uint32{1<<32 | 2: 2, 2<<32 | 1: 1}},
	} {
		got := make(map[uint64]uint32)
		n := lex.count(tc.text, got)
		wanted := 0
		for _, v := range tc.expected {
			wanted += int(v)
		}
		if n != wanted || !reflect.DeepEqual(got, tc.expected) {
			t.Errorf("count(%s)=%v n=%d", tc.text, got, n)
		}
	}
}
