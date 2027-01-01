package main

/*
#define IMECORE_BUILDING_CGO 1
#include "../include/imecore.h"
#include <stdlib.h>
#include <string.h>

static void imecore_free_cand_array(ime_candidate_t *items, size_t count) {
	if (!items) {
		return;
	}
	for (size_t i = 0; i < count; i++) {
		free(items[i].word);
		free(items[i].pinyin);
	}
	free(items);
}

static ime_candidate_t *imecore_alloc_cand_array(size_t count) {
	if (count == 0) {
		return NULL;
	}
	return (ime_candidate_t *)calloc(count, sizeof(ime_candidate_t));
}

static void imecore_set_cand(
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
*/
import "C"

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	imecore "github.com/kasuganosora/ime/core"
	"github.com/kasuganosora/ime/core/assocprofile"
	"github.com/kasuganosora/ime/core/japanese"
)

type sessionEntry struct {
	zh *imecore.Session
	ja *japanese.Session
}

var (
	handleMu   sync.RWMutex
	nextHandle uint64 = 1
	engines           = make(map[uint64]*imecore.Engine)
	sessions          = make(map[uint64]sessionEntry)

	errMu   sync.RWMutex
	lastErr string

	envMu          sync.Mutex
	cXDGConfigHome = [16]byte{'X', 'D', 'G', '_', 'C', 'O', 'N', 'F', 'I', 'G', '_', 'H', 'O', 'M', 'E', 0}
	cHome          = [5]byte{'H', 'O', 'M', 'E', 0}

	cVersionOnce sync.Once
	cVersionPtr  *C.char
)

// syncConfigEnvFromC propagates live C setenv/unsetenv updates on XDG_CONFIG_HOME/HOME
// into Go's runtime environment snapshot (which c-shared initializes once at library load).
func syncConfigEnvFromC() {
	envMu.Lock()
	defer envMu.Unlock()
	syncOne := func(key string, cName *C.char) {
		cv := C.getenv(cName)
		gv, gok := os.LookupEnv(key)
		if cv == nil {
			if gok {
				_ = os.Unsetenv(key)
			}
			return
		}
		sv := C.GoString(cv)
		if !gok || gv != sv {
			_ = os.Setenv(key, sv)
		}
	}
	syncOne("XDG_CONFIG_HOME", (*C.char)(unsafe.Pointer(&cXDGConfigHome[0])))
	syncOne("HOME", (*C.char)(unsafe.Pointer(&cHome[0])))
}

func setLastError(err error) {
	errMu.Lock()
	if err == nil {
		lastErr = ""
	} else {
		lastErr = err.Error()
	}
	errMu.Unlock()
}

func setLastErrorMsg(msg string) {
	errMu.Lock()
	lastErr = msg
	errMu.Unlock()
}

func getEngine(h C.ime_engine_t) *imecore.Engine {
	handleMu.RLock()
	e := engines[uint64(h)]
	handleMu.RUnlock()
	return e
}

func lookupSession(h C.ime_session_t) sessionEntry {
	handleMu.RLock()
	ent := sessions[uint64(h)]
	handleMu.RUnlock()
	return ent
}

func getSession(h C.ime_session_t) *imecore.Session {
	return lookupSession(h).zh
}

func allocCandArray(n int) *C.ime_candidate_t {
	return C.imecore_alloc_cand_array(C.size_t(n))
}

func setCandItem(arr *C.ime_candidate_t, idx int, word, pinyin string, score float64, src, consumedChars int32, full, aligned bool) {
	C.imecore_set_cand(
		arr,
		C.size_t(idx),
		C.CString(word),
		C.CString(pinyin),
		C.double(score),
		C.int32_t(src),
		C.int32_t(consumedChars),
		boolToInt32(full),
		boolToInt32(aligned),
	)
}

func freeCandArray(items *C.ime_candidate_t, count C.size_t) {
	C.imecore_free_cand_array(items, count)
}

func boolToInt32(b bool) C.int32_t {
	if b {
		return 1
	}
	return 0
}

func goConfigFromC(cfg *C.ime_config_t) imecore.Config {
	out := imecore.DefaultConfig()
	if cfg == nil {
		return out
	}
	out.PageSize = int(cfg.page_size)
	out.MaxCandidates = int(cfg.max_candidates)
	out.EnableFuzzy = cfg.enable_fuzzy != 0
	return out
}

func fillCandArray(cands []imecore.Candidate) (*C.ime_candidate_t, C.size_t) {
	n := len(cands)
	if n == 0 {
		return nil, 0
	}
	arr := C.imecore_alloc_cand_array(C.size_t(n))
	if arr == nil {
		return nil, 0
	}
	for i, c := range cands {
		C.imecore_set_cand(
			arr,
			C.size_t(i),
			C.CString(c.Word),
			C.CString(c.Pinyin),
			C.double(c.Score),
			C.int32_t(c.Src),
			C.int32_t(c.ConsumedChars),
			boolToInt32(c.Full),
			boolToInt32(c.Aligned),
		)
	}
	return arr, C.size_t(n)
}

// ---------- Library metadata & error reporting ----------

//export ime_abi_version
func ime_abi_version() C.uint32_t {
	return C.IMECORE_ABI_VERSION
}

//export ime_version
func ime_version() *C.char {
	cVersionOnce.Do(func() {
		v := imecore.Version
		if v == "" {
			v = "1.0.0"
		}
		cVersionPtr = C.CString(v)
	})
	return cVersionPtr
}

//export ime_last_error
func ime_last_error(buf *C.char, cap C.size_t) C.size_t {
	errMu.RLock()
	msg := lastErr
	errMu.RUnlock()

	if buf != nil && cap > 0 {
		n := len(msg)
		if uint64(cap)-1 < uint64(n) {
			n = int(uint64(cap) - 1)
		}
		dst := unsafe.Slice((*byte)(unsafe.Pointer(buf)), n+1)
		copy(dst[:n], msg[:n])
		dst[n] = 0
	}
	return C.size_t(len(msg))
}

// ---------- Engine lifecycle & dictionary loading ----------

//export ime_config_default
func ime_config_default() C.ime_config_t {
	cfg := imecore.DefaultConfig()
	return C.ime_config_t{
		page_size:      C.int32_t(cfg.PageSize),
		max_candidates: C.int32_t(cfg.MaxCandidates),
		enable_fuzzy:   boolToInt32(cfg.EnableFuzzy),
	}
}

//export ime_engine_new
func ime_engine_new(cfg *C.ime_config_t) C.ime_engine_t {
	eng := imecore.NewEngine(goConfigFromC(cfg))
	handleMu.Lock()
	h := nextHandle
	nextHandle++
	engines[h] = eng
	handleMu.Unlock()
	setLastError(nil)
	return C.ime_engine_t(h)
}

//export ime_engine_free
func ime_engine_free(eng C.ime_engine_t) C.ime_status_t {
	handleMu.Lock()
	e, ok := engines[uint64(eng)]
	var jaSt *jaEngineLoadState
	if ok {
		delete(engines, uint64(eng))
		jaSt = jaEngines[uint64(eng)]
		if jaSt != nil {
			delete(jaEngines, uint64(eng))
		}
	}
	handleMu.Unlock()
	if !ok {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if jaSt != nil {
		jaSt.mu.Lock()
		jaSt.closed = true
		oldRT := jaSt.runtime
		jaSt.runtime = nil
		jaSt.loading = false
		jaSt.mu.Unlock()
		if oldRT != nil {
			_ = oldRT.Release()
		}
	}
	if err := e.Close(); err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	return C.IME_OK
}

//export ime_engine_set_config
func ime_engine_set_config(eng C.ime_engine_t, cfg *C.ime_config_t) C.ime_status_t {
	if cfg == nil {
		setLastErrorMsg("cfg must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	next := e.Config()
	next.PageSize = int(cfg.page_size)
	next.MaxCandidates = int(cfg.max_candidates)
	next.EnableFuzzy = cfg.enable_fuzzy != 0
	e.SetConfig(next)
	return C.IME_OK
}

//export ime_engine_set_correction
func ime_engine_set_correction(eng C.ime_engine_t, enableTypoCorrection C.int32_t, preferCorrection C.int32_t) C.ime_status_t {
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	next := e.Config()
	next.EnableTypoCorrection = enableTypoCorrection != 0
	next.PreferCorrection = preferCorrection != 0
	e.SetConfig(next)
	return C.IME_OK
}

//export ime_engine_get_stats
func ime_engine_get_stats(eng C.ime_engine_t, outStats *C.ime_engine_stats_t) C.ime_status_t {
	if outStats == nil {
		setLastErrorMsg("out_stats must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outStats = C.ime_engine_stats_t{}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	st := e.Stats()
	outStats.dict_entries = C.int32_t(st.DictEntries)
	outStats.user_words = C.int32_t(st.UserWords)
	outStats.bigram_entries = C.int32_t(st.BigramEntries)
	outStats.has_sys_dict = boolToInt32(st.HasSysDict)
	outStats.has_mlp = boolToInt32(st.HasMLP)
	return C.IME_OK
}

//export ime_engine_load_bigram
func ime_engine_load_bigram(eng C.ime_engine_t, path *C.char) C.ime_status_t {
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if err := e.LoadBigram(C.GoString(path)); err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_data_dir
func ime_engine_load_data_dir(eng C.ime_engine_t, dir *C.char, outCount *C.int32_t) C.ime_status_t {
	if dir == nil {
		setLastErrorMsg("dir must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	syncConfigEnvFromC()
	n, err := assocprofile.LoadDataDir(e, C.GoString(dir))
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	if outCount != nil {
		*outCount = C.int32_t(n)
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_native_dict
func ime_engine_load_native_dict(eng C.ime_engine_t, path *C.char, outCount *C.int32_t) C.ime_status_t {
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	n, err := e.LoadNativeDict(C.GoString(path))
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	if outCount != nil {
		*outCount = C.int32_t(n)
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_set_user_capacity
func ime_engine_set_user_capacity(eng C.ime_engine_t, capacity C.int32_t) C.ime_status_t {
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if !e.UserDict().SetCapacity(int(capacity)) {
		setLastErrorMsg("capacity must be positive and cover all pinned words")
		return C.IME_ERR_INVALID_ARG
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_open_user_dict
func ime_engine_open_user_dict(eng C.ime_engine_t, path *C.char, seconds C.int32_t) C.ime_status_t {
	if path == nil || seconds <= 0 {
		setLastErrorMsg("expected a path and positive save interval")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	userPath := C.GoString(path)
	if err := e.UserDict().OpenUserDict(userPath, time.Duration(seconds)*time.Second); err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	// Remember sibling ja_user.dict path so Japanese mode learns independently
	// without ever contending with Chinese user.dict.
	jaUserPath := filepath.Join(filepath.Dir(userPath), "ja_user.dict")
	handleMu.Lock()
	if _, ok := engines[uint64(eng)]; ok {
		st := jaEngines[uint64(eng)]
		if st == nil {
			st = &jaEngineLoadState{}
			jaEngines[uint64(eng)] = st
		}
		st.mu.Lock()
		st.userDictPath = jaUserPath
		st.mu.Unlock()
	}
	handleMu.Unlock()
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_user_dict
func ime_engine_load_user_dict(eng C.ime_engine_t, path *C.char, outCount *C.int32_t) C.ime_status_t {
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	n, err := e.LoadUserDict(C.GoString(path))
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	if outCount != nil {
		*outCount = C.int32_t(n)
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_save_user_dict
func ime_engine_save_user_dict(eng C.ime_engine_t, path *C.char) C.ime_status_t {
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if err := e.SaveUserDict(C.GoString(path)); err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_mlp
func ime_engine_load_mlp(eng C.ime_engine_t, path *C.char) C.ime_status_t {
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if err := e.LoadMLP(C.GoString(path)); err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_set_rerank_enabled
func ime_engine_set_rerank_enabled(eng C.ime_engine_t, enabled C.int32_t) C.ime_status_t {
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	e.SetRerankEnabled(enabled != 0)
	return C.IME_OK
}

//export ime_engine_set_vmode
func ime_engine_set_vmode(eng C.ime_engine_t, enabled C.int32_t) C.ime_status_t {
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	e.SetVModeEnabled(enabled != 0)
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_load_radical_dict
func ime_engine_load_radical_dict(eng C.ime_engine_t, path *C.char, outCount *C.int32_t) C.ime_status_t {
	if outCount != nil {
		*outCount = 0
	}
	if path == nil {
		setLastErrorMsg("path must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	n, err := e.LoadRadicalDict(C.GoString(path))
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	if outCount != nil {
		*outCount = C.int32_t(n)
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_reload_custom_dict
func ime_engine_reload_custom_dict(eng C.ime_engine_t, outCount *C.int32_t) C.ime_status_t {
	if outCount != nil {
		*outCount = 0
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	syncConfigEnvFromC()
	n, err := e.ReloadCustomDict()
	if err != nil {
		setLastError(err)
		return C.IME_ERR_IO
	}
	// Also reload custom_ja.dict.yaml if a Japanese runtime is loaded on this engine.
	handleMu.RLock()
	jaSt := jaEngines[uint64(eng)]
	handleMu.RUnlock()
	if jaSt != nil {
		jaSt.mu.Lock()
		rt := jaSt.runtime
		if rt != nil && !rt.Retain() {
			rt = nil
		}
		jaSt.mu.Unlock()
		if rt != nil {
			_ = rt.ReloadCustomDict()
			_ = rt.Release()
		}
	}
	if outCount != nil {
		*outCount = C.int32_t(n)
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_engine_add_word
func ime_engine_add_word(eng C.ime_engine_t, word *C.char, pinyin *C.char, score C.double, src C.int32_t) C.ime_status_t {
	if word == nil || pinyin == nil {
		setLastErrorMsg("word and pinyin must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	e.AddWord(C.GoString(word), strings.Fields(C.GoString(pinyin)), float64(score), int(src))
	return C.IME_OK
}

//export ime_engine_learn
func ime_engine_learn(eng C.ime_engine_t, word *C.char, pinyin *C.char) C.ime_status_t {
	if word == nil || pinyin == nil {
		setLastErrorMsg("word and pinyin must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	e.LearnPinyin(C.GoString(word), C.GoString(pinyin))
	return C.IME_OK
}

// ---------- Stateless conversion ----------

//export ime_engine_convert
func ime_engine_convert(eng C.ime_engine_t, keys *C.char, prevWord *C.char, outList *C.ime_candidate_list_t) C.ime_status_t {
	if outList != nil {
		*outList = C.ime_candidate_list_t{}
	}
	if keys == nil || outList == nil {
		setLastErrorMsg("keys and out_list must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	prev := ""
	if prevWord != nil {
		prev = C.GoString(prevWord)
	}
	cands := e.ConvertWithContext(C.GoString(keys), prev)
	items, cnt := fillCandArray(cands)
	outList.items = items
	outList.count = cnt
	return C.IME_OK
}

// ---------- Stateful input session ----------

//export ime_session_new
func ime_session_new(eng C.ime_engine_t) C.ime_session_t {
	e := getEngine(eng)
	if e == nil {
		setLastErrorMsg("invalid engine handle")
		return C.IME_INVALID_HANDLE
	}
	sess := e.NewSession()
	handleMu.Lock()
	h := nextHandle
	nextHandle++
	sessions[h] = sessionEntry{zh: sess}
	handleMu.Unlock()
	return C.ime_session_t(h)
}

//export ime_session_free
func ime_session_free(sess C.ime_session_t) C.ime_status_t {
	handleMu.Lock()
	ent, ok := sessions[uint64(sess)]
	if ok {
		delete(sessions, uint64(sess))
	}
	handleMu.Unlock()
	if !ok {
		setLastErrorMsg("invalid session handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	if ent.ja != nil {
		if rt := ent.ja.Runtime(); rt != nil {
			_ = rt.Release()
		}
	}
	return C.IME_OK
}

//export ime_session_push_key
func ime_session_push_key(sess C.ime_session_t, ch C.char) C.int32_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		return boolToInt32(ent.zh.PushKey(byte(ch)))
	}
	if ent.ja != nil {
		return boolToInt32(ent.ja.PushKey(byte(ch)))
	}
	setLastErrorMsg("invalid session handle")
	return 0
}

//export ime_session_set_input
func ime_session_set_input(sess C.ime_session_t, keys *C.char) C.ime_status_t {
	if keys == nil {
		setLastErrorMsg("keys must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	ent := lookupSession(sess)
	if ent.zh != nil {
		ent.zh.SetInput(C.GoString(keys))
		return C.IME_OK
	}
	if ent.ja != nil {
		if err := ent.ja.SetInput(C.GoString(keys)); err != nil {
			setLastError(err)
			return C.IME_ERR_INVALID_ARG
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_backspace
func ime_session_backspace(sess C.ime_session_t) C.int32_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		return boolToInt32(ent.zh.Backspace())
	}
	if ent.ja != nil {
		return boolToInt32(ent.ja.Backspace())
	}
	setLastErrorMsg("invalid session handle")
	return 0
}

//export ime_session_reset
func ime_session_reset(sess C.ime_session_t) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		ent.zh.Reset()
		return C.IME_OK
	}
	if ent.ja != nil {
		ent.ja.Reset()
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_commit_raw
func ime_session_commit_raw(sess C.ime_session_t, outText **C.char) C.ime_status_t {
	if outText != nil {
		*outText = nil
	}
	ent := lookupSession(sess)
	if ent.zh != nil {
		raw := ent.zh.CommitRaw()
		if outText != nil {
			*outText = C.CString(raw)
		}
		return C.IME_OK
	}
	if ent.ja != nil {
		raw := ent.ja.CommitRaw()
		if outText != nil {
			*outText = C.CString(raw)
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

func writeResult(outRes *C.ime_select_result_t, res imecore.SelectResult) C.ime_status_t {
	outRes.handled = boolToInt32(res.Handled)
	outRes.done = boolToInt32(res.Done)
	if res.Done {
		outRes.committed = C.CString(res.Committed)
	} else {
		outRes.committed = nil
	}
	return C.IME_OK
}

//export ime_session_candidate_pinned
func ime_session_candidate_pinned(sess C.ime_session_t, index C.int32_t) C.int32_t {
	s := getSession(sess)
	return boolToInt32(s != nil && s.CandidatePinned(int(index)))
}

//export ime_session_candidate_corrected
func ime_session_candidate_corrected(sess C.ime_session_t, index C.int32_t) C.int32_t {
	s := getSession(sess)
	return boolToInt32(s != nil && s.CandidateCorrected(int(index)))
}

//export ime_session_get_aux_hint
func ime_session_get_aux_hint(sess C.ime_session_t, outHint **C.char) C.ime_status_t {
	if outHint == nil {
		setLastErrorMsg("out_hint must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outHint = nil
	ent := lookupSession(sess)
	if ent.zh != nil {
		hint := ent.zh.State().CorrectionHint
		if hint != "" {
			*outHint = C.CString(hint)
		}
		return C.IME_OK
	}
	if ent.ja != nil {
		if hint := ent.ja.Hint(); hint != "" {
			*outHint = C.CString(hint)
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_candidate_reading
func ime_session_candidate_reading(sess C.ime_session_t, pageIndex C.int32_t, outReading **C.char) C.ime_status_t {
	if outReading == nil {
		setLastErrorMsg("out_reading must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outReading = nil
	ent := lookupSession(sess)
	if ent.zh != nil {
		reading := ent.zh.CandidateReading(int(pageIndex))
		if reading != "" {
			*outReading = C.CString(reading)
		}
		return C.IME_OK
	}
	if ent.ja != nil {
		// Japanese readings and costs are exposed by the versioned
		// ja_page API; keep the legacy per-candidate query as a no-op.
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_get_modes
func ime_session_get_modes(sess C.ime_session_t, outFullWidth, outASCIIPunct, outTraditional *C.int32_t) C.ime_status_t {
	if outFullWidth != nil {
		*outFullWidth = 0
	}
	if outASCIIPunct != nil {
		*outASCIIPunct = 0
	}
	if outTraditional != nil {
		*outTraditional = 0
	}
	ent := lookupSession(sess)
	if ent.zh != nil {
		fw, ap, trad := ent.zh.Modes()
		if outFullWidth != nil {
			*outFullWidth = boolToInt32(fw)
		}
		if outASCIIPunct != nil {
			*outASCIIPunct = boolToInt32(ap)
		}
		if outTraditional != nil {
			*outTraditional = boolToInt32(trad)
		}
		return C.IME_OK
	}
	if ent.ja != nil {
		fw, ap := ent.ja.Modes()
		if outFullWidth != nil {
			*outFullWidth = boolToInt32(fw)
		}
		if outASCIIPunct != nil {
			*outASCIIPunct = boolToInt32(ap)
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_set_modes
func ime_session_set_modes(sess C.ime_session_t, fullWidth, asciiPunct, traditional C.int32_t) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		ent.zh.SetModes(fullWidth != 0, asciiPunct != 0, traditional != 0)
		return C.IME_OK
	}
	if ent.ja != nil {
		// Japanese has no simplified/traditional mode; ignore that bit.
		ent.ja.SetModes(fullWidth != 0, asciiPunct != 0)
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_set_private
func ime_session_set_private(sess C.ime_session_t, isPrivate C.int32_t) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		ent.zh.SetPrivate(isPrivate != 0)
		return C.IME_OK
	}
	if ent.ja != nil {
		ent.ja.SetPrivate(isPrivate != 0)
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_process_key
func ime_session_process_key(sess C.ime_session_t, keysym C.uint32_t, shift, ctrl C.int32_t, outRes *C.ime_select_result_t) C.ime_status_t {
	if outRes == nil {
		setLastErrorMsg("out_res must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outRes = C.ime_select_result_t{}
	ent := lookupSession(sess)
	if ent.zh != nil {
		return writeResult(outRes, ent.zh.ProcessKey(uint32(keysym), shift != 0, ctrl != 0))
	}
	if ent.ja != nil {
		return writeJaResult(outRes, ent.ja.ProcessKey(uint32(keysym), shift != 0, ctrl != 0))
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_select
func ime_session_select(sess C.ime_session_t, index C.int32_t, outRes *C.ime_select_result_t) C.ime_status_t {
	if outRes == nil {
		setLastErrorMsg("out_res must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outRes = C.ime_select_result_t{}
	ent := lookupSession(sess)
	if ent.zh != nil {
		return writeResult(outRes, ent.zh.Select(int(index)))
	}
	if ent.ja != nil {
		return writeJaResult(outRes, ent.ja.Select(int(index)))
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_select_on_page
func ime_session_select_on_page(sess C.ime_session_t, pageIndex C.int32_t, outRes *C.ime_select_result_t) C.ime_status_t {
	if outRes == nil {
		setLastErrorMsg("out_res must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outRes = C.ime_select_result_t{}
	ent := lookupSession(sess)
	if ent.zh != nil {
		return writeResult(outRes, ent.zh.SelectOnPage(int(pageIndex)))
	}
	if ent.ja != nil {
		return writeJaResult(outRes, ent.ja.SelectOnPage(int(pageIndex)))
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_page_next
func ime_session_page_next(sess C.ime_session_t) C.int32_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		return boolToInt32(ent.zh.PageNext())
	}
	if ent.ja != nil {
		return boolToInt32(ent.ja.PageNext())
	}
	setLastErrorMsg("invalid session handle")
	return 0
}

//export ime_session_page_prev
func ime_session_page_prev(sess C.ime_session_t) C.int32_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		return boolToInt32(ent.zh.PagePrev())
	}
	if ent.ja != nil {
		return boolToInt32(ent.ja.PagePrev())
	}
	setLastErrorMsg("invalid session handle")
	return 0
}

//export ime_session_load_preferences
func ime_session_load_preferences(sess C.ime_session_t, out *C.ime_desktop_options_t) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.ja != nil {
		return jaLoadPreferences(ent.ja, out)
	}
	if ent.zh == nil {
		setLastErrorMsg("invalid session handle")
		return C.IME_ERR_INVALID_HANDLE
	}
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
	ent.zh.ApplyPreferences(p)
	*out = C.ime_desktop_options_t{
		english:           boolToInt32(p.English),
		vertical:          boolToInt32(p.Vertical),
		show_pinyin:       boolToInt32(p.ShowPinyin),
		shift_switch:      boolToInt32(p.ShiftSwitch),
		ctrl_space_switch: boolToInt32(p.CtrlSpaceSwitch),
	}
	setLastError(nil)
	return C.IME_OK
}

//export ime_session_set_page_size
func ime_session_set_page_size(sess C.ime_session_t, pageSize C.int32_t) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		ent.zh.SetPageSize(int(pageSize))
		return C.IME_OK
	}
	if ent.ja != nil {
		if err := ent.ja.SetPageSize(int(pageSize)); err != nil {
			setLastError(err)
			return C.IME_ERR_INVALID_ARG
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_set_context
func ime_session_set_context(sess C.ime_session_t, appID *C.char, precedingText *C.char) C.ime_status_t {
	ent := lookupSession(sess)
	if ent.zh != nil {
		app := ""
		if appID != nil {
			app = C.GoString(appID)
		}
		if precedingText == nil {
			ent.zh.SetAppID(app)
			return C.IME_OK
		}
		ent.zh.SetContext(app, C.GoString(precedingText))
		return C.IME_OK
	}
	if ent.ja != nil {
		if precedingText != nil {
			ent.ja.SetContext(C.GoString(precedingText))
		}
		return C.IME_OK
	}
	setLastErrorMsg("invalid session handle")
	return C.IME_ERR_INVALID_HANDLE
}

//export ime_session_get_state
func ime_session_get_state(sess C.ime_session_t, outState *C.ime_session_state_t) C.ime_status_t {
	return ime_session_get_state_with_cursor(sess, outState, nil, nil)
}

//export ime_session_get_state_with_cursor
func ime_session_get_state_with_cursor(sess C.ime_session_t, outState *C.ime_session_state_t, cursorBytes, highlighted *C.int32_t) C.ime_status_t {
	if cursorBytes != nil {
		*cursorBytes = 0
	}
	if highlighted != nil {
		*highlighted = 0
	}
	if outState == nil {
		setLastErrorMsg("out_state must not be NULL")
		return C.IME_ERR_INVALID_ARG
	}
	*outState = C.ime_session_state_t{}
	ent := lookupSession(sess)
	if ent.ja != nil {
		return jaFillStateWithCursor(ent.ja, outState, cursorBytes, highlighted)
	}
	if ent.zh == nil {
		setLastErrorMsg("invalid session handle")
		return C.IME_ERR_INVALID_HANDLE
	}
	st := ent.zh.State()
	if cursorBytes != nil {
		*cursorBytes = C.int32_t(st.PreeditCursor)
	}
	if highlighted != nil {
		*highlighted = C.int32_t(st.Highlighted)
	}
	outState.raw_keys = C.CString(st.RawKeys)
	outState.preedit = C.CString(st.Preedit)
	outState.committed_prefix = C.CString(st.CommittedPrefix)
	outState.composing = boolToInt32(st.Composing)
	outState.page = C.int32_t(st.Page)
	outState.page_size = C.int32_t(st.PageSize)
	outState.total_pages = C.int32_t(st.TotalPages)
	outState.total_candidates = C.int32_t(st.TotalCandidates)
	items, cnt := fillCandArray(st.Candidates)
	outState.candidates = items
	outState.candidate_count = cnt
	outState.associating = boolToInt32(st.Associating)
	return C.IME_OK
}

// ---------- Memory cleanup ----------

//export ime_free_string
func ime_free_string(s *C.char) {
	if s != nil {
		C.free(unsafe.Pointer(s))
	}
}

//export ime_free_candidates
func ime_free_candidates(list *C.ime_candidate_list_t) {
	if list == nil {
		return
	}
	C.imecore_free_cand_array(list.items, list.count)
	list.items = nil
	list.count = 0
}

//export ime_free_session_state
func ime_free_session_state(state *C.ime_session_state_t) {
	if state == nil {
		return
	}
	C.free(unsafe.Pointer(state.raw_keys))
	C.free(unsafe.Pointer(state.preedit))
	C.free(unsafe.Pointer(state.committed_prefix))
	C.imecore_free_cand_array(state.candidates, state.candidate_count)
	*state = C.ime_session_state_t{}
}

//export ime_free_select_result
func ime_free_select_result(res *C.ime_select_result_t) {
	if res == nil {
		return
	}
	C.free(unsafe.Pointer(res.committed))
	*res = C.ime_select_result_t{}
}

func main() {}
