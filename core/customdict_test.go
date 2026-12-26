package imecore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCustomDictCRUDAutoPinyinAndFilter(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	d := NewDict()
	d.AddSysWord("春日", []string{"chun", "ri"}, 600, 0)
	d.AddSysWord("野", []string{"ye"}, 580, 0)
	d.AddSysWord("穹", []string{"qiong"}, 640, 0)
	d.AddSysWord("重庆", []string{"chong", "qing"}, 510, 0)
	d.AddSysWord("重", []string{"zhong"}, 490, 0)
	d.AddSysWord("火锅", []string{"huo", "guo"}, 540, 0)
	d.AddSysWord("西", []string{"xi"}, 500, 0)
	d.AddSysWord("安", []string{"an"}, 510, 0)
	d.AddSysWord("仙", []string{"xian"}, 550, 0)
	d.AddSysWord("恤", []string{"xu"}, 620, 0)
	d.AddSysWord("哆", []string{"duo"}, 610, 0)
	d.AddSysWord("啦", []string{"la"}, 540, 0)
	d.AddSysWord("梦", []string{"meng"}, 530, 0)
	d.AddSysWord("网络", []string{"wang", "luo"}, 520, 0)
	d.Finalize()

	for _, tc := range []struct {
		word, raw, want string
	}{
		{"春日野穹", "", "chun ri ye qiong"},
		{"重庆火锅", "", "chong qing huo guo"},
		{"T恤", "", "ti xu"},
		{"哆啦A梦", "", "duo la a meng"},
		{"5G网络", "", "wu ji wang luo"},
		{"bilibili", "", "bi li bi li"},
		{"OpenAI", "", "o pen ai"},
		{"春日野穹", "chunriyeqiong", "chun ri ye qiong"},
		{"西安", "xian", "xi an"},
		{"仙", "xian", "xian"},
		{"重庆", "chong2qing4", "chong qing"},
		{"略过", "lüè guò", "lve guo"},
		{"学习", "xve'xi", "xue xi"},
	} {
		got, err := ResolveCustomPinyin(tc.word, tc.raw, d)
		if err != nil || got != tc.want {
			t.Fatalf("ResolveCustomPinyin(%q, %q) = (%q, %v), want %q", tc.word, tc.raw, got, err, tc.want)
		}
	}

	if _, err := ResolveCustomPinyin("GitHub", "", d); err == nil {
		t.Fatal("expected non-pinyin pure English word with blank pinyin to return validation error")
	}
	if _, err := ValidateCustomDictEntry(CustomDictEntry{Word: "坏\t词", Pinyin: "huai ci"}, d); err == nil {
		t.Fatal("expected tab in word to fail validation")
	}

	path, err := CustomDictPath()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := LoadCustomDictEntries(path); err != nil || len(got) != 0 {
		t.Fatalf("missing custom.dict.yaml should return empty, got (%v, %v)", got, err)
	}

	entries := []CustomDictEntry{
		{Word: "春日野穹", Pinyin: "chun ri ye qiong", Weight: CustomWeightTop},
		{Word: "重庆火锅", Pinyin: "chong qing huo guo", Weight: CustomWeightHigh},
		{Word: "雾凇拼音", Pinyin: "wu song pin yin", Weight: 0},
	}
	if err := SaveCustomDictEntries(path, entries); err != nil {
		t.Fatalf("SaveCustomDictEntries: %v", err)
	}
	loaded, err := LoadCustomDictEntries(path)
	if err != nil || !slices.Equal(loaded, entries) {
		t.Fatalf("LoadCustomDictEntries = (%+v, %v), want %+v", loaded, err, entries)
	}

	if got := FilterCustomDictEntries(entries, "cryq"); !slices.Equal(got, []int{0}) {
		t.Fatalf("FilterCustomDictEntries(cryq) = %v, want [0]", got)
	}
	if got := FilterCustomDictEntries(entries, "chongqing"); !slices.Equal(got, []int{1}) {
		t.Fatalf("FilterCustomDictEntries(chongqing) = %v, want [1]", got)
	}

	// Verify lock-free read-only user.dict inspection even while locked by a live UserDict writer.
	userPath := filepath.Join(t.TempDir(), "user.dict")
	u := NewUserDict()
	if err := u.OpenUserDict(userPath, 30*1e9); err != nil {
		t.Fatal(err)
	}
	u.Learn("你好", []string{"ni", "hao"})
	u.SetPinned("春日", []string{"chun", "ri"}, true)
	if err := u.Flush(); err != nil {
		t.Fatal(err)
	}
	defer u.Close()

	// Append a simulated mid-write torn delta line without trailing newline.
	f, err := os.OpenFile(userPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("#delta\t[{\"word\":\"半行")
	_ = f.Close()

	total, pinned, exists := InspectUserDictSummary(userPath)
	if !exists || total != 2 || pinned != 1 {
		t.Fatalf("InspectUserDictSummary = (total=%d, pinned=%d, exists=%v), want (2, 1, true)", total, pinned, exists)
	}
}

func TestCustomDictHashWordsAndCommentsRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	d := NewDict()
	d.AddSysWord("热搜", []string{"re", "sou"}, 520, 0)
	d.AddSysWord("编程", []string{"bian", "cheng"}, 530, 0)
	d.Finalize()

	// Blank auto-pinyin derivation skips '#' punctuation cleanly while keeping Word intact.
	if got, err := ResolveCustomPinyin("#热搜", "", d); err != nil || got != "re sou" {
		t.Fatalf("ResolveCustomPinyin(#热搜, blank) = (%q, %v), want 're sou'", got, err)
	}
	if got, err := ResolveCustomPinyin("C#编程", "", d); err != nil || got != "xi bian cheng" {
		t.Fatalf("ResolveCustomPinyin(C#编程, blank) = (%q, %v), want 'xi bian cheng'", got, err)
	}

	path, err := CustomDictPath()
	if err != nil {
		t.Fatal(err)
	}
	entries := []CustomDictEntry{
		{Word: "#热搜", Pinyin: "re sou", Weight: CustomWeightTop},
		{Word: "Issue #1", Pinyin: "yi xiu yi", Weight: CustomWeightHigh},
		{Word: "C#编程", Pinyin: "xi bian cheng", Weight: 0},
	}
	if err := SaveCustomDictEntries(path, entries); err != nil {
		t.Fatalf("SaveCustomDictEntries with '#' words failed: %v", err)
	}
	loaded, err := LoadCustomDictEntries(path)
	if err != nil || !slices.Equal(loaded, entries) {
		t.Fatalf("LoadCustomDictEntries '#' round-trip = (%+v, %v), want %+v", loaded, err, entries)
	}

	// Also verify hand-edited YAML mixing pure '#' comments, inline trailing '#' comments, and '#' words.
	handEdited := "# Top comment\n" +
		"---\n" +
		"# Header comment\twith\ttab\n" +
		"name: custom\n" +
		"...\n" +
		"# Pure body comment without tab\n" +
		"#热搜\tre sou\t500000 # trailing weight comment\n" +
		"Issue #1\tyi xiu yi # trailing two-column comment\twith\ttab\n" +
		"C#编程\txi bian cheng\t500000\n"
	parsed, err := ParseCustomDictEntries([]byte(handEdited))
	wantParsed := []CustomDictEntry{
		{Word: "#热搜", Pinyin: "re sou", Weight: 500000},
		{Word: "Issue #1", Pinyin: "yi xiu yi", Weight: 0},
		{Word: "C#编程", Pinyin: "xi bian cheng", Weight: 500000},
	}
	if err != nil || !slices.Equal(parsed, wantParsed) {
		t.Fatalf("ParseCustomDictEntries hand-edited '#' = (%+v, %v), want %+v", parsed, err, wantParsed)
	}
}

