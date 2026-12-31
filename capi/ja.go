package main

/*
#define IMECORE_BUILDING_CGO 1
#include "../include/imecore.h"
#include <stdlib.h>
#include <string.h>

static ime_candidate_t *ja_alloc_cand_array(size_t count) {
	if (count == 0) {
		return NULL;
	}
	return (ime_candidate_t *)calloc(count, sizeof(ime_candidate_t));
}

static void ja_set_cand(
	ime_candidate_t *items,
	size_t idx,
	char *word,
	char *pinyin,
	double score,
	int32_t src,
	int32_t consumed_chars,
	int32_t is_full,
	int32_t is_aligned
) {
	items[idx].word = word;
	items[idx].pinyin = pinyin;
	items[idx].score = score;
	items[idx].src = src;
	items[idx].consumed_chars = consumed_chars;
	items[idx].is_full = is_full;
	items[idx].is_aligned = is_aligned;
}

static void ja_free_cand_array(ime_candidate_t *items, size_t count) {
	if (!items) {
		return;
	}
	for (size_t i = 0; i < count; i++) {
		free(items[i].word);
		free(items[i].pinyin);
	}
	free(items);
}

static ime_ja_detail_v1_t *ja_alloc_details(size_t count) {
	if (count == 0) {
		return NULL;
	}
	return (ime_ja_detail_v1_t *)calloc(count, sizeof(ime_ja_detail_v1_t));
}

static void ja_set_detail(
	ime_ja_detail_v1_t *items,
	size_t idx,
	char *reading,
	int64_t cost,
	int32_t has_cost,
	int32_t segment_count,
	int32_t unlisted,
	int32_t spelling_corrected
) {
	items[idx].reading = reading;
	items[idx].cost = cost;
	items[idx].has_cost = has_cost;
	items[idx].segment_count = segment_count;
	items[idx].unlisted = unlisted;
	items[idx].spelling_corrected = spelling_corrected;
}

static void ja_free_ja_page_v1(ime_ja_page_v1_t *page) {
	if (!page) {
		return;
	}
	free(page->state.raw_keys);
	free(page->state.preedit);
	free(page->state.committed_prefix);
	ja_free_cand_array(page->state.candidates, page->state.candidate_count);
	free(page->aux_hint);
	if (page->details) {
		for (size_t i = 0; i < page->detail_count; i++) {
			free(page->details[i].reading);
		}
		free(page->details);
	}
	memset(page, 0, sizeof(*page));
}
*/
import "C"

import (
	"sync"

	imecore "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ime/core/japanese"
)

const (
	languageZH = 0
	languageJA = 1
	jaPageSize = 9
)

// jaEngineLoadState is separate from the Chinese engine record. It is guarded
// by handleMu for map membership and st.mu for the fields. loadMu serializes
// blocking loads for one engine without ever being held while a session is
// queried.
type jaEngineLoadState struct {
	mu      sync.Mutex
	loadMu  sync.Mutex
	runtime *japanese.Runtime
	loading bool
	closed  bool
}

var (
	jaSessions = make(map[uint64]*japanese.Session)
	jaEngines  = make(map[uint64]*jaEngineLoadState)
)

func getJaSession(h C.ime_session_t) *japanese.Session {
	handleMu.RLock()
	s := jaSessions[uint64(h)]
	handleMu.RUnlock()
	return s
}

func jaIsChineseSession(sess C.ime_session_t) bool {
	return getSession(sess) != nil
}

// jaFillStateFromSnapshot projects one Japanese snapshot to the legacy
// ime_session_state_t contract. The candidate pinyin field is an allocated
// empty string (never NULL); score only mirrors display order and is not a
// dictionary cost.
func jaFillStateFromSnapshot(snap japanese.Snapshot) C.ime_session_state_t {
	var st C.ime_session_state_t
	st.raw_keys = C.CString(snap.Raw)
	st.preedit = C.CString(snap.Preedit)
	st.committed_prefix = C.CString("")
	st.composing = boolToInt32(snap.Phase != japanese.PhaseIdle)
	st.page = C.int32_t(snap.Page)
	st.page_size = C.int32_t(snap.PageSize)
	st.total_pages = C.int32_t(snap.TotalPages)
	st.total_candidates = C.int32_t(snap.TotalCandidates)
	st.associating = 0
	pageCandidates := snap.PageCandidates()
	if len(pageCandidates) > 0 {
		arr := C.ja_alloc_cand_array(C.size_t(len(pageCandidates)))
		if arr != nil {
			for i, c := range pageCandidates {
				src := C.int32_t(0) // IME_SRC_SYS
				if c.Unlisted {
					src = C.int32_t(-1) // IME_SRC_RAW
				}
				globalIndex := snap.Page*snap.PageSize + i
				C.ja_set_cand(
					arr,
					C.size_t(i),
					C.CString(c.Surface),
					C.CString(""),
					C.double(-float64(globalIndex)),
					src,
					C.int32_t(len(snap.Raw)),
					1,
					boolToInt32(snap.CanConvert),
				)
			}
			st.candidates = arr
			st.candidate_count = C.size_t(len(pageCandidates))
		}
	}
	return st
}

func jaFillStateWithCursor(js *japanese.Session, outState *C.ime_session_state_t, cursorBytes, highlighted *C.int32_t) C.ime_status_t {
	snap := js.Snapshot()
	if cursorBytes != nil {
		*cursorBytes = C.int32_t(snap.PreeditCursorBytes)
	}
	if highlighted != nil {
		*highlighted = C.int32_t(snap.Highlighted)
	}
	*outState = jaFillStateFromSnapshot(snap)
	return C.IME_OK
}

func writeJaResult(outRes *C.ime_select_result_t, res japanese.KeyResult) C.ime_status_t {
	outRes.handled = boolToInt32(res.Handled)
	outRes.done = boolToInt32(res.Done)
	if res.Done {
		outRes.committed = C.CString(res.Committed)
	} else {
		outRes.committed = nil
	}
	return C.IME_OK
}

func jaLoadPreferences(js *japanese.Session, out *C.ime_desktop_options_t) C.ime_status_t {
	if out == nil {
		setLastErrorMsg("missing options output")
		return C.IME_ERR_INVALID_ARG
	}
	syncConfigEnvFromC()
	p, err := imecore.LoadPreferences()
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	if js != nil {
		if err := js.ApplyPreferences(p.JAPageSize, p.JAFullWidth, p.JAASCIIPunctuation, p.JAShowReading); err != nil {
			setLastError(err)
			return C.IME_ERR_INTERNAL
		}
	}
	*out = C.ime_desktop_options_t{
		english:           boolToInt32(p.JAEnglish),
		vertical:          boolToInt32(p.Vertical),
		show_pinyin:       0,
		shift_switch:      boolToInt32(p.ShiftSwitch),
		ctrl_space_switch: boolToInt32(p.CtrlSpaceSwitch),
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_japanese
func ime_engine_load_japanese(eng C.ime_engine_t, dataDir *C.char) C.ime_status_t {
	if dataDir == nil {
		setLastErrorMsg("data_dir must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	dir := C.GoString(dataDir)
	if dir == "" {
		setLastErrorMsg("data_dir must not be empty")
		return C.IME_ERR_INVALID_ARG
	}
	handleMu.Lock()
	if _, ok := engines[uint64(eng)]; !ok {
		handleMu.Unlock()
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	st := jaEngines[uint64(eng)]
	if st == nil {
		st = &jaEngineLoadState{}
		jaEngines[uint64(eng)] = st
	}
	handleMu.Unlock()

	st.loadMu.Lock()
	defer st.loadMu.Unlock()
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		setLastErrorMsg("engine handle closed")
		return C.IME_ERR_INVALID_HANDLE
	}
	st.loading = true
	st.mu.Unlock()

	rt, err := japanese.LoadRuntime(dir)

	st.mu.Lock()
	st.loading = false
	if st.closed {
		st.mu.Unlock()
		setLastErrorMsg("engine handle closed while loading Japanese pack")
		return C.IME_ERR_INVALID_HANDLE
	}
	if err == nil {
		st.runtime = rt
	}
	st.mu.Unlock()
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_session_new_language
func ime_session_new_language(eng C.ime_engine_t, language C.ime_language_t) C.ime_session_t {
	switch int32(language) {
	case languageZH:
		return ime_session_new(eng)
	case languageJA:
	default:
		setLastErrorMsg("unsupported input language")
		return C.IME_INVALID_HANDLE
	}
	handleMu.Lock()
	e := engines[uint64(eng)]
	if e == nil {
		handleMu.Unlock()
		setLastErrorMsg("invalid engine handle")
		return C.IME_INVALID_HANDLE
	}
	st := jaEngines[uint64(eng)]
	if st == nil {
		handleMu.Unlock()
		setLastErrorMsg("Japanese input is not loaded")
		return C.IME_INVALID_HANDLE
	}
	st.mu.Lock()
	if st.closed || st.runtime == nil {
		st.mu.Unlock()
		handleMu.Unlock()
		setLastErrorMsg("Japanese input runtime is not ready")
		return C.IME_INVALID_HANDLE
	}
	rt := st.runtime
	st.mu.Unlock()
	cfg := e.Config()
	pageSize := cfg.PageSize
	if pageSize < 1 || pageSize > jaPageSize {
		pageSize = jaPageSize
	}
	sess, err := japanese.NewSession(rt, japanese.SessionOptions{
		MaxCandidates: cfg.MaxCandidates,
		PageSize:      pageSize,
	})
	if err != nil {
		handleMu.Unlock()
		setLastError(err)
		return C.IME_INVALID_HANDLE
	}
	h := nextHandle
	nextHandle++
	jaSessions[h] = sess
	handleMu.Unlock()
	setLastError(nil)
	return C.ime_session_t(h)
}

//export ime_session_get_ja_page_v1
func ime_session_get_ja_page_v1(sess C.ime_session_t, forceDetails C.int32_t, out *C.ime_ja_page_v1_t) C.ime_status_t {
	if out == nil {
		setLastErrorMsg("out must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*out = C.ime_ja_page_v1_t{}
	js := getJaSession(sess)
	if js == nil {
		if jaIsChineseSession(sess) {
			setLastErrorMsg("session is not Japanese")
			return C.IME_ERR_INVALID_ARG
		}
		setLastErrorMsg("invalid session handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	snap := js.Snapshot()
	var page C.ime_ja_page_v1_t
	page.state = jaFillStateFromSnapshot(snap)
	page.cursor_bytes = C.int32_t(snap.PreeditCursorBytes)
	page.highlighted = C.int32_t(snap.Highlighted)
	page.generation = C.uint64_t(snap.Generation)
	if snap.Hint != "" {
		page.aux_hint = C.CString(snap.Hint)
	}
	if forceDetails != 0 || snap.ShowReading {
		cands := snap.PageCandidates()
		if len(cands) > 0 {
			details := C.ja_alloc_details(C.size_t(len(cands)))
			if details != nil {
				for i, c := range cands {
					C.ja_set_detail(
						details,
						C.size_t(i),
						C.CString(c.Reading),
						C.int64_t(c.Cost),
						boolToInt32(c.HasCost),
						C.int32_t(len(c.Segments)),
						boolToInt32(c.Unlisted),
						boolToInt32(c.SpellingCorrection),
					)
				}
				page.details = details
				page.detail_count = C.size_t(len(cands))
			}
		}
	}
	*out = page
	setLastError(nil)
	return C.IME_OK
}

//export ime_free_ja_page_v1
func ime_free_ja_page_v1(page *C.ime_ja_page_v1_t) {
	if page == nil {
		return
	}
	C.ja_free_ja_page_v1(page)
}
