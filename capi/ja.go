package main

/*
#define IMECORE_BUILDING_CGO 1
#include "../include/imecore.h"
#include <stdlib.h>
#include <string.h>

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

static void ja_free_details(ime_ja_detail_v1_t *details, size_t count) {
	if (!details) {
		return;
	}
	for (size_t i = 0; i < count; i++) {
		free(details[i].reading);
	}
	free(details);
}
*/
import "C"

import (
	"path/filepath"
	"sync"
	"unsafe"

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
	mu           sync.Mutex
	loadMu       sync.Mutex
	runtime      *japanese.Runtime
	userDictPath string
	loading      bool
	closed       bool
}

var jaEngines = make(map[uint64]*jaEngineLoadState)

// jaFillStateFromSnapshot projects one Japanese page snapshot and its already-
// computed page candidates to the legacy ime_session_state_t contract.
// The candidate pinyin field is an allocated empty string (never NULL); score
// only mirrors display order and is not a dictionary cost.
func jaFillStateFromSnapshot(snap japanese.Snapshot, pageCandidates []japanese.JapaneseCandidate) C.ime_session_state_t {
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
	if len(pageCandidates) > 0 {
		arr := allocCandArray(len(pageCandidates))
		if arr != nil {
			for i, c := range pageCandidates {
				src := int32(0) // IME_SRC_SYS
				if c.Unlisted {
					src = -1 // IME_SRC_RAW
				}
				globalIndex := snap.Page*snap.PageSize + i
				setCandItem(
					arr,
					i,
					c.Surface,
					"",
					-float64(globalIndex),
					src,
					int32(len(snap.Raw)),
					true,
					snap.CanConvert,
				)
			}
			st.candidates = arr
			st.candidate_count = C.size_t(len(pageCandidates))
		}
	}
	return st
}

func jaFillStateWithCursor(js *japanese.Session, outState *C.ime_session_state_t, cursorBytes, highlighted *C.int32_t) C.ime_status_t {
	snap := js.PageSnapshot()
	if cursorBytes != nil {
		*cursorBytes = C.int32_t(snap.PreeditCursorBytes)
	}
	if highlighted != nil {
		*highlighted = C.int32_t(snap.Highlighted)
	}
	*outState = jaFillStateFromSnapshot(snap, snap.PageCandidates())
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
	return C.IME_OK
}

func jaCustomDictPath() string {
	p, err := imecore.CustomDictPath()
	if err != nil || p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "custom_ja.dict.yaml")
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
	userDictPath := st.userDictPath
	st.loading = true
	st.mu.Unlock()

	syncConfigEnvFromC()
	rt, err := japanese.LoadRuntimeWithOptions(dir, japanese.RuntimeOptions{
		UserDictPath:       userDictPath,
		CustomDictPath:     jaCustomDictPath(),
		EnableSymbols:      true,
		EnableCollocations: true,
		EnableDateTime:     true,
		EnablePredict:      true,
	})

	var oldRT *japanese.Runtime
	st.mu.Lock()
	st.loading = false
	if st.closed {
		st.mu.Unlock()
		if rt != nil {
			_ = rt.Close()
		}
		setLastErrorMsg("engine handle closed while loading Japanese pack")
		return C.IME_ERR_INVALID_HANDLE
	}
	if err == nil {
		oldRT = st.runtime
		st.runtime = rt
	}
	st.mu.Unlock()
	if oldRT != nil {
		_ = oldRT.Release()
	}
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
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
	rt := st.runtime
	if st.closed || rt == nil || !rt.Retain() {
		st.mu.Unlock()
		handleMu.Unlock()
		setLastErrorMsg("Japanese input runtime is not ready")
		return C.IME_INVALID_HANDLE
	}
	st.mu.Unlock()

	// Do not bleed Chinese MaxCandidates into Japanese sessions; honor the
	// pack manifest limit (or Japanese default) and valid explicit page sizes.
	cfg := e.Config()
	pageSize := cfg.PageSize
	if pageSize < 1 || pageSize > jaPageSize {
		pageSize = jaPageSize
	}
	maxCandidates := japanese.DefaultMaxCandidates
	if m := rt.Manifest(); m != nil && m.Decoder.MaxCandidates > 0 && m.Decoder.MaxCandidates <= japanese.MaxCandidateLimit {
		maxCandidates = m.Decoder.MaxCandidates
	}
	sess, err := japanese.NewSession(rt, japanese.SessionOptions{
		MaxCandidates: maxCandidates,
		PageSize:      pageSize,
	})
	if err != nil {
		handleMu.Unlock()
		_ = rt.Release()
		setLastError(err)
		return C.IME_INVALID_HANDLE
	}
	h := nextHandle
	nextHandle++
	sessions[h] = sessionEntry{ja: sess}
	handleMu.Unlock()
	return C.ime_session_t(h)
}

//export ime_session_get_ja_page_v1
func ime_session_get_ja_page_v1(sess C.ime_session_t, forceDetails C.int32_t, out *C.ime_ja_page_v1_t) C.ime_status_t {
	if out == nil {
		setLastErrorMsg("out must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*out = C.ime_ja_page_v1_t{}
	ent := lookupSession(sess)
	if ent.ja == nil {
		if ent.zh != nil {
			setLastErrorMsg("session is not Japanese")
			return C.IME_ERR_INVALID_ARG
		}
		setLastErrorMsg("invalid session handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	snap := ent.ja.PageSnapshot()
	pageCandidates := snap.PageCandidates()
	var page C.ime_ja_page_v1_t
	page.state = jaFillStateFromSnapshot(snap, pageCandidates)
	page.cursor_bytes = C.int32_t(snap.PreeditCursorBytes)
	page.highlighted = C.int32_t(snap.Highlighted)
	page.generation = C.uint64_t(snap.Generation)
	if snap.Hint != "" {
		page.aux_hint = C.CString(snap.Hint)
	}
	if (forceDetails != 0 || snap.ShowReading) && len(pageCandidates) > 0 {
		details := C.ja_alloc_details(C.size_t(len(pageCandidates)))
		if details != nil {
			for i, c := range pageCandidates {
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
			page.detail_count = C.size_t(len(pageCandidates))
		}
	}
	*out = page
	return C.IME_OK
}

//export ime_free_ja_page_v1
func ime_free_ja_page_v1(page *C.ime_ja_page_v1_t) {
	if page == nil {
		return
	}
	C.free(unsafe.Pointer(page.state.raw_keys))
	C.free(unsafe.Pointer(page.state.preedit))
	C.free(unsafe.Pointer(page.state.committed_prefix))
	freeCandArray(page.state.candidates, page.state.candidate_count)
	C.free(unsafe.Pointer(page.aux_hint))
	C.ja_free_details(page.details, page.detail_count)
	*page = C.ime_ja_page_v1_t{}
}
