//go:build capi_jatest

package main

/*
#define IMECORE_BUILDING_CGO 1
#include "../include/imecore.h"
#include <stdlib.h>

static void ja_test_setenv(const char *k, const char *v) {
#ifdef _WIN32
	_putenv_s(k, v ? v : "");
#else
	if (v) {
		setenv(k, v, 1);
	} else {
		unsetenv(k);
	}
#endif
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

func writeCapiPack(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	pos := []string{"名詞", "動詞"}
	tokens := []jadict.Token{
		{Reading: "にほんご", Surface: "日本語", Cost: 10, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "ほん", Surface: "本", Cost: 1, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "がっこう", Surface: "学校", Cost: 2, Lid: 1, Rid: 1, Kind: 0},
	}
	if err := jadict.WriteFile(filepath.Join(dir, "system.jadict"), tokens, pos); err != nil {
		t.Fatalf("jadict.WriteFile: %v", err)
	}
	if err := conn.WriteFile(filepath.Join(dir, "conn.bin"), 2, 2, []uint16{1, 1, 1, 1}, conn.WriteOptions{}); err != nil {
		t.Fatalf("conn.WriteFile: %v", err)
	}
	var files []ja.PackFile
	for _, name := range []string{"system.jadict", "conn.bin"} {
		sha, size, err := ja.SHA256File(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, ja.PackFile{Name: name, Bytes: size, SHA256: sha})
	}
	h := sha256.Sum256([]byte("synthetic.pos.mapping"))
	m := &ja.PackManifest{
		SchemaVersion:  ja.PackSchemaVersion,
		PackID:         "capi-synthetic-pack",
		LanguageTag:    "ja",
		ProfileVersion: "synthetic-profile",
		BuilderVersion: "capi-test",
		Encoding:       ja.PackEncoding{JadictVersion: 1, ConnVersion: 1},
		Connection: ja.PackConnection{
			Namespace: "synthetic", MappingSHA256: hex.EncodeToString(h[:]),
			Rows: 2, Cols: 2, RowIndex: "prev_rid", ColIndex: "cur_lid",
			BOSRid: 0, EOSPolicy: "none", EOSLid: 0, InvalidCode: 30000,
		},
		Costs: ja.PackCosts{
			Scale: 500, Rounding: "round_to_even", WordOffset: 0, ConnOffset: 0,
			ConnScale: 1, SourceDirection: "higher_is_better",
		},
		Decoder: ja.PackDecoder{
			UnlistedFixed: 100000, UnlistedPerRune: 1000, ConnUnlistedCost: 10000,
			MaxSegmentRunes: 24, MaxFallbackRunes: 32, MaxCandidates: 32,
			BOSRid: 0, UseEOS: false, EOSLid: 0,
		},
		Sources:      []ja.PackSource{{ID: "synthetic", Version: "test", License: "test-only"}},
		Files:        files,
		Capabilities: map[string]bool{"pos_connection": true, "fallback": true},
	}
	if err := ja.WriteManifest(filepath.Join(dir, "manifest.json"), m); err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}
	return dir
}

func cString(s string) *C.char { return C.CString(s) }

func runJapaneseCAPISelfTest(t *testing.T) {
	pack := writeCapiPack(t)
	cfg := ime_config_default()
	cfg.page_size = 2
	eng := ime_engine_new(&cfg)
	if eng == 0 {
		t.Fatal("ime_engine_new failed")
	}
	defer ime_engine_free(eng)

	// Not loaded yet: explicit Japanese session creation must fail without I/O.
	if sess := ime_session_new_language(eng, C.IME_LANGUAGE_JA); sess != 0 {
		ime_session_free(sess)
		t.Fatal("Japanese session created before pack load")
	}
	if st := ime_engine_load_japanese(eng, nil); st != C.IME_ERR_INVALID_ARG {
		t.Fatalf("load_japanese(NULL) = %d", st)
	}
	cPack := cString(pack)
	defer ime_free_string(cPack)
	if st := ime_engine_load_japanese(eng, cPack); st != C.IME_OK {
		t.Fatalf("load_japanese = %d", st)
	}
	sess := ime_session_new_language(eng, C.IME_LANGUAGE_JA)
	if sess == 0 {
		t.Fatal("Japanese session was not created")
	}
	if later := ime_session_new_language(eng, C.IME_LANGUAGE_JA); later == 0 {
		t.Fatal("second Japanese session was not created")
	} else {
		ime_session_free(later)
	}

	var res C.ime_select_result_t
	for _, ch := range "nihongo" {
		if st := ime_session_process_key(sess, C.uint32_t(ch), 0, 0, &res); st != C.IME_OK {
			t.Fatalf("process_key(%q) status = %d", ch, st)
		}
		if res.handled == 0 || res.done != 0 {
			t.Fatalf("process_key(%q) result handled=%d done=%d", ch, res.handled, res.done)
		}
		ime_free_select_result(&res)
	}

	var page C.ime_ja_page_v1_t
	if st := ime_session_get_ja_page_v1(sess, 1, &page); st != C.IME_OK {
		t.Fatalf("get_ja_page_v1 = %d", st)
	}
	if got := C.GoString(page.state.raw_keys); got != "nihongo" {
		t.Fatalf("raw_keys = %q", got)
	}
	if got := C.GoString(page.state.preedit); got != "にほんご" {
		t.Fatalf("preedit = %q", got)
	}
	if got := C.GoString(page.state.committed_prefix); got != "" {
		t.Fatalf("committed_prefix = %q", got)
	}
	if page.state.composing != 1 || page.state.page != 0 || page.state.page_size != 2 ||
		page.state.total_candidates == 0 || page.state.total_pages == 0 {
		t.Fatalf("state fields: composing=%d page=%d page_size=%d total=%d pages=%d",
			page.state.composing, page.state.page, page.state.page_size,
			page.state.total_candidates, page.state.total_pages)
	}
	if page.state.candidate_count == 0 || int(page.state.candidate_count) > int(page.state.total_candidates) {
		t.Fatalf("candidate_count = %d, total = %d", page.state.candidate_count, page.state.total_candidates)
	}
	cands := unsafe.Slice(page.state.candidates, int(page.state.candidate_count))
	first := cands[0]
	if got := C.GoString(first.word); got != "日本語" {
		t.Fatalf("first candidate = %q", got)
	}
	if first.pinyin == nil || C.GoString(first.pinyin) != "" {
		t.Fatal("Japanese candidate pinyin must be an allocated empty string")
	}
	if first.src != C.IME_SRC_SYS || first.consumed_chars != 7 || first.is_full != 1 || first.is_aligned != 1 {
		t.Fatalf("first candidate projection = src=%d consumed=%d full=%d aligned=%d",
			first.src, first.consumed_chars, first.is_full, first.is_aligned)
	}
	if first.score != 0 {
		t.Fatalf("first score = %v, want -0 global rank", first.score)
	}
	for i := range cands {
		if cands[i].pinyin == nil {
			t.Fatalf("page candidate %d has NULL pinyin", i)
		}
		if float64(cands[i].score) != -float64(i) {
			t.Fatalf("page candidate %d score = %v", i, cands[i].score)
		}
	}
	if page.detail_count != page.state.candidate_count {
		t.Fatalf("details = %d, candidates = %d", page.detail_count, page.state.candidate_count)
	}
	details := unsafe.Slice(page.details, int(page.detail_count))
	if got := C.GoString(details[0].reading); got != "にほんご" {
		t.Fatalf("detail reading = %q", got)
	}
	if details[0].has_cost != 1 || details[0].segment_count != 1 ||
		details[0].unlisted != 0 || details[0].spelling_corrected != 0 {
		t.Fatalf("detail fields = %+v", details[0])
	}
	if page.cursor_bytes != C.int32_t(len("にほんご")) || page.highlighted != 0 || page.generation == 0 {
		t.Fatalf("page cursor=%d highlighted=%d generation=%d", page.cursor_bytes, page.highlighted, page.generation)
	}
	ime_free_ja_page_v1(&page)
	if page.state.preedit != nil || page.details != nil || page.detail_count != 0 || page.generation != 0 {
		t.Fatal("ime_free_ja_page_v1 did not zero the page")
	}
	ime_free_ja_page_v1(nil)
	var zeroPage C.ime_ja_page_v1_t
	ime_free_ja_page_v1(&zeroPage)

	// Conversion selection and commit through the legacy exported functions.
	if st := ime_session_process_key(sess, ' ', 0, 0, &res); st != C.IME_OK || res.handled == 0 || res.done != 0 {
		t.Fatalf("Space result: st=%d handled=%d done=%d", st, res.handled, res.done)
	}
	ime_free_select_result(&res)
	if st := ime_session_get_ja_page_v1(sess, 0, &page); st != C.IME_OK {
		t.Fatalf("page after Space = %d", st)
	}
	if got := C.GoString(page.state.preedit); got != "日本語" {
		t.Fatalf("converted preedit = %q", got)
	}
	if page.cursor_bytes != C.int32_t(len("日本語")) {
		t.Fatalf("converted cursor = %d", page.cursor_bytes)
	}
	if page.detail_count != 0 || page.details != nil {
		t.Fatal("force_details=0 must omit details")
	}
	ime_free_ja_page_v1(&page)
	if st := ime_session_process_key(sess, 0xFF0D, 0, 0, &res); st != C.IME_OK || res.done == 0 {
		t.Fatalf("Enter result: st=%d handled=%d done=%d", st, res.handled, res.done)
	}
	if got := C.GoString(res.committed); got != "日本語" {
		t.Fatalf("committed = %q", got)
	}
	ime_free_select_result(&res)

	// Modes and page size.
	if st := ime_session_get_ja_page_v1(sess, 0, &page); st != C.IME_OK {
		t.Fatalf("get_ja_page_v1 before set_modes = %d", st)
	}
	genBeforeModes := page.generation
	ime_free_ja_page_v1(&page)
	if st := ime_session_set_modes(sess, 1, 1, 1); st != C.IME_OK {
		t.Fatalf("set_modes = %d", st)
	}
	if st := ime_session_get_ja_page_v1(sess, 0, &page); st != C.IME_OK {
		t.Fatalf("get_ja_page_v1 after set_modes = %d", st)
	}
	if page.generation != genBeforeModes+1 {
		t.Fatalf("set_modes generation = %d, want %d (single atomic update)", page.generation, genBeforeModes+1)
	}
	ime_free_ja_page_v1(&page)
	var full, ascii, traditional C.int32_t
	if st := ime_session_get_modes(sess, &full, &ascii, &traditional); st != C.IME_OK {
		t.Fatalf("get_modes = %d", st)
	}
	if full != 1 || ascii != 1 || traditional != 0 {
		t.Fatalf("modes = %d/%d/%d", full, ascii, traditional)
	}
	if st := ime_session_set_page_size(sess, 10); st != C.IME_ERR_INVALID_ARG {
		t.Fatalf("set_page_size(10) = %d", st)
	}
	if st := ime_session_set_page_size(sess, 3); st != C.IME_OK {
		t.Fatalf("set_page_size(3) = %d", st)
	}
	if st := ime_session_set_page_size(sess, 1); st != C.IME_OK {
		t.Fatalf("set_page_size(1) = %d", st)
	}
	cApp := cString("app")
	cPrev := cString("前文")
	stCtx := ime_session_set_context(sess, cApp, cPrev)
	ime_free_string(cApp)
	ime_free_string(cPrev)
	if stCtx != C.IME_OK {
		t.Fatalf("set_context = %d", stCtx)
	}
	var reading *C.char
	if st := ime_session_candidate_reading(sess, 0, &reading); st != C.IME_OK || reading != nil {
		t.Fatalf("Japanese candidate_reading = %d, %v", st, reading)
	}
	if ime_session_candidate_pinned(sess, 0) != 0 || ime_session_candidate_corrected(sess, 0) != 0 {
		t.Fatal("Japanese legacy pinned/corrected flags must be zero")
	}

	// Legacy state and state-with-cursor.
	var legacy C.ime_session_state_t
	var cursor, highlighted C.int32_t
	if st := ime_session_get_state_with_cursor(sess, &legacy, &cursor, &highlighted); st != C.IME_OK {
		t.Fatalf("get_state_with_cursor = %d", st)
	}
	if C.GoString(legacy.committed_prefix) != "" || int(legacy.candidate_count) > int(legacy.total_candidates) {
		t.Fatalf("legacy state = %+v", legacy)
	}
	if legacy.candidate_count > 0 {
		lc := unsafe.Slice(legacy.candidates, int(legacy.candidate_count))
		if lc[0].pinyin == nil {
			t.Fatal("legacy Japanese candidate has NULL pinyin")
		}
	}
	ime_free_session_state(&legacy)
	if legacy.candidates != nil || legacy.candidate_count != 0 {
		t.Fatal("ime_free_session_state did not zero state")
	}

	// A page remains readable after its session is freed.
	if st := ime_session_process_key(sess, 'n', 0, 0, &res); st != C.IME_OK {
		t.Fatalf("post-commit key = %d", st)
	}
	ime_free_select_result(&res)
	if st := ime_session_get_ja_page_v1(sess, 1, &page); st != C.IME_OK {
		t.Fatalf("page before free = %d", st)
	}
	if st := ime_session_free(sess); st != C.IME_OK {
		t.Fatalf("session_free = %d", st)
	}
	// Snapshot is still readable after session_free.
	if got := C.GoString(page.state.raw_keys); got != "n" {
		t.Fatalf("page raw after session free = %q", got)
	}
	ime_free_ja_page_v1(&page)
	if st := ime_session_get_ja_page_v1(sess, 0, &page); st != C.IME_ERR_INVALID_HANDLE {
		t.Fatalf("freed session page = %d", st)
	}

	// A page snapshot survives engine_free, and engine teardown prevents new
	// sessions while existing sessions keep their Runtime reference.
	eng2 := ime_engine_new(&cfg)
	if st := ime_engine_load_japanese(eng2, cPack); st != C.IME_OK {
		t.Fatalf("load on second engine = %d", st)
	}
	sess2 := ime_session_new_language(eng2, C.IME_LANGUAGE_JA)
	if sess2 == 0 {
		t.Fatal("second engine Japanese session not created")
	}
	if st := ime_session_process_key(sess2, 'h', 0, 0, &res); st != C.IME_OK {
		t.Fatalf("sess2 key = %d", st)
	}
	ime_free_select_result(&res)
	if st := ime_engine_free(eng2); st != C.IME_OK {
		t.Fatalf("engine_free(eng2) = %d", st)
	}
	if late := ime_session_new_language(eng2, C.IME_LANGUAGE_JA); late != 0 {
		ime_session_free(late)
		t.Fatal("new Japanese session created after engine free")
	}
	if st := ime_session_process_key(sess2, 'o', 0, 0, &res); st != C.IME_OK || res.handled == 0 {
		t.Fatalf("existing session after engine free: st=%d handled=%d", st, res.handled)
	}
	ime_free_select_result(&res)
	if st := ime_session_get_ja_page_v1(sess2, 0, &page); st != C.IME_OK {
		t.Fatalf("page on existing session after engine free = %d", st)
	}
	if got := C.GoString(page.state.preedit); got != "ほ" {
		t.Fatalf("session after engine free preedit = %q", got)
	}
	ime_free_ja_page_v1(&page)
	ime_session_free(sess2)

	// Chinese session is not a Japanese page producer.
	eng3 := ime_engine_new(&cfg)
	chinese := ime_session_new(eng3)
	if chinese == 0 {
		t.Fatal("Chinese session not created")
	}
	if st := ime_session_get_ja_page_v1(chinese, 0, &page); st != C.IME_ERR_INVALID_ARG {
		t.Fatalf("Chinese session get_ja_page = %d", st)
	}
	ime_free_ja_page_v1(&page)
	if st := ime_session_new_language(eng3, 99); st != 0 {
		ime_session_free(st)
		t.Fatal("unknown language created a session")
	}
	if st := ime_engine_load_japanese(0, cPack); st != C.IME_ERR_INVALID_HANDLE {
		t.Fatalf("load_japanese(invalid) = %d", st)
	}
	ime_session_free(chinese)
	ime_engine_free(eng3)

	// Raw and selection low-level functions.
	eng4 := ime_engine_new(&cfg)
	if st := ime_engine_load_japanese(eng4, cPack); st != C.IME_OK {
		t.Fatalf("load eng4 = %d", st)
	}
	sess4 := ime_session_new_language(eng4, C.IME_LANGUAGE_JA)
	var cstr = cString("hon")
	if st := ime_session_set_input(sess4, cstr); st != C.IME_OK {
		t.Fatalf("set_input = %d", st)
	}
	ime_free_string(cstr)
	var raw *C.char
	if st := ime_session_commit_raw(sess4, &raw); st != C.IME_OK || raw == nil || C.GoString(raw) != "hon" {
		t.Fatalf("commit_raw = %d, %q", st, C.GoString(raw))
	}
	ime_free_string(raw)
	cstr = cString("hon")
	ime_session_set_input(sess4, cstr)
	ime_free_string(cstr)
	if st := ime_session_process_key(sess4, ' ', 0, 0, &res); st != C.IME_OK || res.done != 0 {
		t.Fatalf("sess4 Space = %d/%d", st, res.done)
	}
	ime_free_select_result(&res)
	if st := ime_session_select_on_page(sess4, 0, &res); st != C.IME_OK || res.done == 0 {
		t.Fatalf("select_on_page = %d/%d", st, res.done)
	}
	if got := C.GoString(res.committed); got != "本" {
		t.Fatalf("select_on_page committed = %q", got)
	}
	ime_free_select_result(&res)
	if ime_session_push_key(sess4, 'a') == 0 {
		t.Fatal("push_key after commit rejected")
	}
	if ime_session_backspace(sess4) == 0 {
		t.Fatal("backspace rejected")
	}
	ime_session_reset(sess4)
	ime_session_free(sess4)
	ime_engine_free(eng4)

	// Isolated Japanese UserDict (via open_user_dict) + private gating +
	// custom_ja.dict.yaml hot-reload via ime_engine_reload_custom_dict.
	cfgDir := t.TempDir()
	prevXDG, hadXDG := os.LookupEnv("XDG_CONFIG_HOME")
	cKeyXDG := cString("XDG_CONFIG_HOME")
	cValXDG := cString(cfgDir)
	C.ja_test_setenv(cKeyXDG, cValXDG)
	ime_free_string(cValXDG)
	defer func() {
		if hadXDG {
			cv := cString(prevXDG)
			C.ja_test_setenv(cKeyXDG, cv)
			ime_free_string(cv)
		} else {
			C.ja_test_setenv(cKeyXDG, nil)
		}
		ime_free_string(cKeyXDG)
	}()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	jaCustomPath := filepath.Join(cfgDir, "imecore", "custom_ja.dict.yaml")
	if err := os.MkdirAll(filepath.Dir(jaCustomPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jaCustomPath, []byte("そら\t宙\t名詞\t1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng5 := ime_engine_new(&cfg)
	userDir := t.TempDir()
	cUser := cString(filepath.Join(userDir, "user.dict"))
	if st := ime_engine_open_user_dict(eng5, cUser, 30); st != C.IME_OK {
		ime_free_string(cUser)
		t.Fatalf("open_user_dict = %d", st)
	}
	ime_free_string(cUser)
	if st := ime_engine_load_japanese(eng5, cPack); st != C.IME_OK {
		t.Fatalf("load eng5 = %d", st)
	}
	sess5 := ime_session_new_language(eng5, C.IME_LANGUAGE_JA)
	cSora := cString("sora")
	if st := ime_session_set_input(sess5, cSora); st != C.IME_OK {
		ime_free_string(cSora)
		t.Fatalf("set_input(sora) = %d", st)
	}
	if st := ime_session_get_ja_page_v1(sess5, 0, &page); st != C.IME_OK {
		ime_free_string(cSora)
		t.Fatalf("get_ja_page_v1(sora) = %d", st)
	}
	if page.state.candidate_count == 0 || C.GoString(unsafe.Slice(page.state.candidates, int(page.state.candidate_count))[0].word) != "宙" {
		ime_free_string(cSora)
		t.Fatalf("custom_ja.dict.yaml did not inject 宙")
	}
	ime_free_ja_page_v1(&page)

	// Hot-reload custom_ja.dict.yaml via ime_engine_reload_custom_dict.
	if err := os.WriteFile(jaCustomPath, []byte("そら\t空良\t名詞\t1\n"), 0o644); err != nil {
		ime_free_string(cSora)
		t.Fatal(err)
	}
	if st := ime_engine_reload_custom_dict(eng5, nil); st != C.IME_OK {
		ime_free_string(cSora)
		t.Fatalf("reload_custom_dict = %d", st)
	}
	if st := ime_session_set_input(sess5, cSora); st != C.IME_OK {
		ime_free_string(cSora)
		t.Fatalf("set_input(sora) after reload = %d", st)
	}
	ime_free_string(cSora)
	if st := ime_session_get_ja_page_v1(sess5, 0, &page); st != C.IME_OK {
		t.Fatalf("get_ja_page_v1 after reload = %d", st)
	}
	if page.state.candidate_count == 0 || C.GoString(unsafe.Slice(page.state.candidates, int(page.state.candidate_count))[0].word) != "空良" {
		t.Fatalf("reload_custom_dict did not reload custom_ja.dict.yaml")
	}
	ime_free_ja_page_v1(&page)

	// Commit in non-private mode and verify ja_user.dict persists on close.
	if st := ime_session_select_on_page(sess5, 0, &res); st != C.IME_OK || res.done == 0 {
		t.Fatalf("select_on_page(sora) = %d", st)
	}
	ime_free_select_result(&res)
	ime_session_free(sess5)
	ime_engine_free(eng5)
	if _, err := os.Stat(filepath.Join(userDir, "ja_user.dict")); err != nil {
		t.Fatalf("ja_user.dict was not persisted on engine/session close: %v", err)
	}
}
