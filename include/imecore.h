/*
 * imecore.h — Stable C11 ABI for the imecore Pinyin input method engine.
 *
 * Architecture:
 *   Layer 1 (core/)     : Pure Go engine (Viterbi lattice, dict, bigram, userdict, session)
 *   Layer 2 (capi/)     : C shared/static library implementing this header (libimecore)
 *   Layer 3 (wrappers/) : OS-native IME adapters (macOS IMK, Linux Fcitx5/IBus, Windows TSF, C++17)
 *
 * Threading & Ownership:
 *   - ime_engine_t and ime_session_t are opaque uint64_t handles (0 == invalid).
 *   - Multiple threads may share a single ime_engine_t concurrently.
 *   - Each ime_session_t is internally synchronized and safe for concurrent calls.
 *   - Heap allocations returned in output structs MUST be released with the matching
 *     ime_free_* function. All ime_free_* functions are null-safe and zero their structs.
 */
#ifndef IMECORE_H
#define IMECORE_H

#include <stddef.h>
#include <stdint.h>

#if defined(_WIN32) || defined(__CYGWIN__)
#  if defined(IMECORE_STATIC)
#    define IMECORE_API
#  elif defined(IMECORE_EXPORTS)
#    define IMECORE_API __declspec(dllexport)
#  else
#    define IMECORE_API __declspec(dllimport)
#  endif
#else
#  if defined(__GNUC__) && __GNUC__ >= 4
#    define IMECORE_API __attribute__((visibility("default")))
#  else
#    define IMECORE_API
#  endif
#endif

#ifdef __cplusplus
extern "C" {
#endif

#define IMECORE_ABI_VERSION 1u
#define IME_INVALID_HANDLE  ((uint64_t)0)

typedef uint64_t ime_engine_t;
typedef uint64_t ime_session_t;

typedef int32_t ime_language_t;
#define IME_LANGUAGE_ZH_HANS ((ime_language_t)0)
#define IME_LANGUAGE_JA      ((ime_language_t)1)

typedef enum ime_status {
    IME_OK                 = 0,
    IME_ERR_INVALID_ARG    = 1,
    IME_ERR_INVALID_HANDLE = 2,
    IME_ERR_IO             = 3,
    IME_ERR_INTERNAL       = 4
} ime_status_t;

typedef enum ime_source {
    IME_SRC_RAW  = -1,
    IME_SRC_SYS  = 0,
    IME_SRC_PHRASE = 1,
    IME_SRC_USER = 2
} ime_source_t;

typedef struct ime_config {
    int32_t page_size;      /* Candidates per page (default: 9) */
    int32_t max_candidates; /* Max candidates per query (default: 20) */
    int32_t enable_fuzzy;   /* 1 = enable fuzzy pinyin (default: 1) */
} ime_config_t;

typedef struct ime_desktop_options {
    int32_t english;
    int32_t vertical;
    int32_t show_pinyin;
    int32_t shift_switch;
    int32_t ctrl_space_switch;
} ime_desktop_options_t;

typedef struct ime_engine_stats {
    int32_t dict_entries;
    int32_t user_words;
    int32_t bigram_entries;
    int32_t has_sys_dict;
    int32_t has_mlp;
} ime_engine_stats_t;

typedef struct ime_candidate {
    char   *word;           /* UTF-8 candidate text */
    char   *pinyin;         /* Space-separated canonical pinyin */
    double  score;          /* Higher is better */
    int32_t src;            /* ime_source_t */
    int32_t consumed_chars; /* Bytes of raw input consumed by this candidate */
    int32_t is_full;        /* Non-zero if candidate covers the entire raw input */
    int32_t is_aligned;     /* Non-zero if exact syllable-aligned full candidate */
} ime_candidate_t;

typedef struct ime_candidate_list {
    ime_candidate_t *items;
    size_t           count;
} ime_candidate_list_t;

typedef struct ime_session_state {
    char               *raw_keys;         /* Remaining unconsumed raw pinyin keys */
    char               *preedit;          /* Formatted preedit (committed prefix + segmented pinyin) */
    char               *committed_prefix; /* Partial words selected so far in this composition */
    int32_t             composing;        /* Non-zero while composing */
    int32_t             page;             /* Current 0-based page index */
    int32_t             page_size;        /* Candidates per page */
    int32_t             total_pages;      /* Total page count */
    int32_t             total_candidates; /* Total candidates across all pages */
    ime_candidate_t    *candidates;       /* Candidates on the current page */
    size_t              candidate_count;  /* Length of candidates[] */
    int32_t             associating;      /* Non-zero while showing post-commit associations */
} ime_session_state_t;

typedef struct ime_select_result {
    char   *committed; /* Non-NULL UTF-8 committed text when done != 0; free with ime_free_select_result */
    int32_t handled;   /* Non-zero if selection index was valid */
    int32_t done;      /* Non-zero if composition finished and text should be committed to host */
} ime_select_result_t;

/* Japanese page details. Added as a new versioned snapshot; existing structs
 * and their sizes/offsets are unchanged. Free a page only with
 * ime_free_ja_page_v1 (it owns the embedded state and all nested strings). */
typedef struct ime_ja_detail_v1 {
    char   *reading;
    int64_t cost;
    int32_t has_cost;
    int32_t segment_count;
    int32_t unlisted;
    int32_t spelling_corrected;
} ime_ja_detail_v1_t;

typedef struct ime_ja_page_v1 {
    ime_session_state_t state;
    int32_t cursor_bytes;
    int32_t highlighted;
    uint64_t generation;
    char *aux_hint;
    ime_ja_detail_v1_t *details;
    size_t detail_count;
} ime_ja_page_v1_t;

#ifndef IMECORE_BUILDING_CGO

/* ---------- Library metadata & error reporting ---------- */

IMECORE_API uint32_t    ime_abi_version(void);
IMECORE_API const char *ime_version(void);

/* Copies the last error message (NUL-terminated) into buf and returns its length (excluding NUL).
 * Passing buf == NULL or cap == 0 queries the required length. */
IMECORE_API size_t      ime_last_error(char *buf, size_t cap);

/* ---------- Engine lifecycle & dictionary loading ---------- */

IMECORE_API ime_config_t ime_config_default(void);
IMECORE_API ime_engine_t ime_engine_new(const ime_config_t *cfg);
IMECORE_API ime_status_t ime_engine_free(ime_engine_t eng);

IMECORE_API ime_status_t ime_engine_set_config(ime_engine_t eng, const ime_config_t *cfg);
/* Independent typo and fixed-phonetic spelling correction controls (gn/mg->ng, uen->un,
 * iou->iu, uei->ui), added without changing ime_config_t's v1 layout.
 * New engines default to typo/phonetic correction on and literal-first ranking.
 * ime_engine_set_config preserves these two values. */
IMECORE_API ime_status_t ime_engine_set_correction(
    ime_engine_t eng,
    int32_t enable_typo_correction,
    int32_t prefer_correction
);
IMECORE_API ime_status_t ime_engine_get_stats(ime_engine_t eng, ime_engine_stats_t *out_stats);

IMECORE_API ime_status_t ime_engine_load_bigram(ime_engine_t eng, const char *path);
IMECORE_API ime_status_t ime_engine_load_native_dict(ime_engine_t eng, const char *path, int32_t *out_count);
IMECORE_API ime_status_t ime_engine_load_data_dir(ime_engine_t eng, const char *dir, int32_t *out_count);
/* Blocking explicit Japanese pack load. The desktop wrapper calls this from a
 * background task; new_language never performs I/O. On failure the previously
 * validated Japanese runtime (if any) remains available. */
IMECORE_API ime_status_t ime_engine_load_japanese(ime_engine_t eng, const char *data_dir);
/* Open on an empty user dictionary. Periodic writes stop and flush at engine_free. */
IMECORE_API ime_status_t ime_engine_open_user_dict(ime_engine_t eng, const char *path, int32_t interval_seconds);
IMECORE_API ime_status_t ime_engine_set_user_capacity(ime_engine_t eng, int32_t capacity);
IMECORE_API ime_status_t ime_engine_load_user_dict(ime_engine_t eng, const char *path, int32_t *out_count);
IMECORE_API ime_status_t ime_engine_save_user_dict(ime_engine_t eng, const char *path);
IMECORE_API ime_status_t ime_engine_load_mlp(ime_engine_t eng, const char *path);
IMECORE_API ime_status_t ime_engine_set_rerank_enabled(ime_engine_t eng, int32_t enabled);
/* Controls v-mode component/stroke lookup without changing ime_config_t's v1 layout.
 * New engines default to v-mode enabled (1). ime_engine_set_config preserves this flag. */
IMECORE_API ime_status_t ime_engine_set_vmode(ime_engine_t eng, int32_t enabled);
IMECORE_API ime_status_t ime_engine_load_radical_dict(ime_engine_t eng, const char *path, int32_t *out_count);
/* Hot-reloads custom.dict.yaml overlay(s) (< 1 ms) without unmapping imecore_dict.bin.
 * Missing custom.dict.yaml clears dynamic overlay entries and returns IME_OK with *out_count = 0. */
IMECORE_API ime_status_t ime_engine_reload_custom_dict(ime_engine_t eng, int32_t *out_count);

IMECORE_API ime_status_t ime_engine_add_word(ime_engine_t eng, const char *word, const char *pinyin, double score, int32_t src);
IMECORE_API ime_status_t ime_engine_learn(ime_engine_t eng, const char *word, const char *pinyin);

/* ---------- Stateless conversion ---------- */

IMECORE_API ime_status_t ime_engine_convert(
    ime_engine_t          eng,
    const char           *keys,
    const char           *prev_word,
    ime_candidate_list_t *out_list);

/* ---------- Stateful input session (one per host input context) ---------- */

IMECORE_API ime_session_t ime_session_new(ime_engine_t eng);
/* Create a session for an explicit language. Language support is an added
 * symbol set: a library with only ABI version 1 may not provide it. */
IMECORE_API ime_session_t ime_session_new_language(ime_engine_t eng, ime_language_t language);
IMECORE_API ime_status_t  ime_session_free(ime_session_t sess);

IMECORE_API int32_t      ime_session_push_key(ime_session_t sess, char ch);
IMECORE_API ime_status_t ime_session_set_input(ime_session_t sess, const char *keys);
IMECORE_API int32_t      ime_session_backspace(ime_session_t sess);
IMECORE_API ime_status_t ime_session_reset(ime_session_t sess);
IMECORE_API ime_status_t ime_session_commit_raw(ime_session_t sess, char **out_text);

IMECORE_API ime_status_t ime_session_select(ime_session_t sess, int32_t index, ime_select_result_t *out_res);
IMECORE_API ime_status_t ime_session_select_on_page(ime_session_t sess, int32_t page_index, ime_select_result_t *out_res);
IMECORE_API int32_t      ime_session_page_next(ime_session_t sess);
IMECORE_API int32_t      ime_session_page_prev(ime_session_t sess);
/* Opt into the desktop preferences file at focus time. */
IMECORE_API ime_status_t ime_session_load_preferences(ime_session_t sess, ime_desktop_options_t *out);
IMECORE_API ime_status_t ime_session_set_page_size(ime_session_t sess, int32_t page_size);
/* Inject host context supplied by the outer wrapper/service.
 * app_id is the host application identifier (bundle ID / program name); may be empty.
 * preceding_text is the raw text before the caret. Core segments it locally.
 * Pass "" when the caret is at the start of an empty/delimited field, or NULL when
 * the outer service cannot read surrounding text and wants to preserve session history. */
IMECORE_API ime_status_t ime_session_set_context(ime_session_t sess, const char *app_id, const char *preceding_text);

/* One translated XKB press. Filter Alt/Super shortcuts and releases in the host.
 * Free out_res with ime_free_select_result, as for ime_session_select. */
IMECORE_API ime_status_t ime_session_process_key(ime_session_t sess, uint32_t keysym,
    int32_t shift, int32_t ctrl, ime_select_result_t *out_res);

/* Zero-based index on the displayed page. */
IMECORE_API int32_t ime_session_candidate_pinned(ime_session_t sess, int32_t index);
IMECORE_API int32_t ime_session_candidate_corrected(ime_session_t sess, int32_t index);
/* Retrieves the current session auxiliary hint ("拆字: ...", "笔画: ...", "纠错: ...",
 * or bare-"v" usage prompt). Sets *out_hint = NULL when no hint is active.
 * Free non-NULL *out_hint with ime_free_string. */
IMECORE_API ime_status_t ime_session_get_aux_hint(ime_session_t sess, char **out_hint);
/* Retrieves the tone-marked reading annotation (e.g. "yàn") for a zero-based candidate
 * on the displayed page. Sets *out_reading = NULL for normal Pinyin candidates or
 * out-of-range indices. Free non-NULL *out_reading with ime_free_string. */
IMECORE_API ime_status_t ime_session_candidate_reading(ime_session_t sess, int32_t page_index, char **out_reading);

/* Query or update runtime session toggles without changing v1 struct layouts. */
IMECORE_API ime_status_t ime_session_get_modes(ime_session_t sess,
    int32_t *out_full_width, int32_t *out_ascii_punct, int32_t *out_traditional);
IMECORE_API ime_status_t ime_session_set_modes(ime_session_t sess,
    int32_t full_width, int32_t ascii_punct, int32_t traditional);

/* Incognito/private input hint: when non-zero, selections are not recorded in UserDict. */
IMECORE_API ime_status_t ime_session_set_private(ime_session_t sess, int32_t is_private);

IMECORE_API ime_status_t ime_session_get_state(ime_session_t sess, ime_session_state_t *out_state);
/* One consistent Japanese snapshot. Details are one-to-one with the page's
 * candidates only when force_details is non-zero or ja_show_reading is on;
 * otherwise details is NULL and detail_count is zero. */
IMECORE_API ime_status_t ime_session_get_ja_page_v1(ime_session_t sess,
    int32_t force_details, ime_ja_page_v1_t *out);
/* Atomic snapshot without changing the v1 state layout. Optional outputs give
 * a UTF-8 byte offset in preedit and a zero-based candidate index on this page. */
IMECORE_API ime_status_t ime_session_get_state_with_cursor(ime_session_t sess,
    ime_session_state_t *out_state, int32_t *cursor_bytes, int32_t *highlighted);

/* ---------- Memory cleanup ---------- */

IMECORE_API void ime_free_string(char *s);
IMECORE_API void ime_free_candidates(ime_candidate_list_t *list);
IMECORE_API void ime_free_session_state(ime_session_state_t *state);
IMECORE_API void ime_free_select_result(ime_select_result_t *res);
/* Frees the embedded state, details and strings, then zeroes *page. */
IMECORE_API void ime_free_ja_page_v1(ime_ja_page_v1_t *page);

#endif /* IMECORE_BUILDING_CGO */

#ifdef __cplusplus
}
#endif

#endif /* IMECORE_H */
