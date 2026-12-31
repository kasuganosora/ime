#pragma once

#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "imecore.h"

static_assert(sizeof(ime_config_t) == 12, "ime_config_t must keep its v1 three-int32 layout");

namespace imecore {

class Error : public std::runtime_error {
public:
    explicit Error(ime_status_t status, const std::string &msg)
        : std::runtime_error(msg), status_(status) {}

    ime_status_t status() const noexcept { return status_; }

private:
    ime_status_t status_;
};

inline std::string last_error_message() {
    const std::size_t len = ime_last_error(nullptr, 0);
    if (len == 0) {
        return {};
    }
    std::string buf(len + 1, '\0');
    const std::size_t actual = ime_last_error(&buf[0], buf.size());
    buf.resize(actual < len ? actual : len);
    return buf;
}

inline void check_status(ime_status_t st, const char *op) {
    if (st == IME_OK) {
        return;
    }
    std::string msg = last_error_message();
    if (msg.empty()) {
        msg = std::string(op) + " failed (status=" + std::to_string(static_cast<int>(st)) + ")";
    } else {
        msg = std::string(op) + ": " + msg;
    }
    throw Error(st, msg);
}

struct Config {
    int32_t page_size = 9;
    int32_t max_candidates = 20;
    bool enable_fuzzy = true;
    bool enable_typo_correction = true;
    bool prefer_correction = false;
    bool enable_vmode = true;

    static Config defaults() {
        const ime_config_t c = ime_config_default();
        return Config{
            c.page_size,
            c.max_candidates,
            c.enable_fuzzy != 0,
            true,
            false,
            true,
        };
    }

    ime_config_t to_c() const noexcept {
        return ime_config_t{
            page_size,
            max_candidates,
            enable_fuzzy ? 1 : 0,
        };
    }
};

struct EngineStats {
    int32_t dict_entries = 0;
    int32_t user_words = 0;
    int32_t bigram_entries = 0;
    bool has_sys_dict = false;
    bool has_mlp = false;
};

struct Candidate {
    std::string word;
    std::string pinyin;
    double score = 0.0;
    ime_source_t src = IME_SRC_SYS;
    int32_t consumed_chars = 0;
    bool is_full = false;
    bool is_aligned = false;
};

struct SessionState {
    std::string raw_keys;
    std::string preedit;
    std::string committed_prefix;
    bool composing = false;
    bool associating = false;
    int32_t page = 0;
    int32_t page_size = 9;
    int32_t total_pages = 0;
    int32_t total_candidates = 0;
    std::vector<Candidate> candidates;
    int32_t cursor_bytes = 0;
    int32_t highlighted = 0;
};

struct SelectResult {
    bool handled = false;
    bool done = false;
    std::string committed;
};

struct SessionModes {
    bool full_width = false;
    bool ascii_punct = false;
    bool traditional = false;
};

struct JapaneseDetail {
    std::string reading;
    int64_t cost = 0;
    bool has_cost = false;
    int32_t segment_count = 0;
    bool unlisted = false;
    bool spelling_corrected = false;
};

struct JapanesePage {
    SessionState state;
    int32_t cursor_bytes = 0;
    int32_t highlighted = 0;
    uint64_t generation = 0;
    std::string aux_hint;
    std::vector<JapaneseDetail> details;
};

namespace detail {

inline Candidate from_c(const ime_candidate_t &c) {
    Candidate out;
    if (c.word != nullptr) {
        out.word = c.word;
    }
    if (c.pinyin != nullptr) {
        out.pinyin = c.pinyin;
    }
    out.score = c.score;
    out.src = static_cast<ime_source_t>(c.src);
    out.consumed_chars = c.consumed_chars;
    out.is_full = c.is_full != 0;
    out.is_aligned = c.is_aligned != 0;
    return out;
}

inline SessionState state_from_c(const ime_session_state_t &raw, int32_t cursor_bytes, int32_t highlighted) {
    SessionState st;
    if (raw.raw_keys != nullptr) {
        st.raw_keys = raw.raw_keys;
    }
    if (raw.preedit != nullptr) {
        st.preedit = raw.preedit;
    }
    if (raw.committed_prefix != nullptr) {
        st.committed_prefix = raw.committed_prefix;
    }
    st.composing = raw.composing != 0;
    st.associating = raw.associating != 0;
    st.page = raw.page;
    st.page_size = raw.page_size;
    st.total_pages = raw.total_pages;
    st.total_candidates = raw.total_candidates;
    st.candidates.reserve(raw.candidate_count);
    for (std::size_t i = 0; i < raw.candidate_count; ++i) {
        st.candidates.push_back(from_c(raw.candidates[i]));
    }
    st.cursor_bytes = cursor_bytes;
    st.highlighted = highlighted;
    return st;
}

// The Japanese symbol set was added in imecore 1.5.0. ABI major version 1
// alone does not prove that an older 1.x library exports these symbols.
inline void require_japanese_api() {
    static const bool available = []() {
        const char *v = ime_version();
        int major = 0, minor = 0, patch = 0;
        if (v == nullptr || std::sscanf(v, "%d.%d.%d", &major, &minor, &patch) < 2) {
            return false;
        }
        return major > 1 || (major == 1 && (minor > 5 || (minor == 5 && patch >= 0)));
    }();
    if (!available) {
        throw Error(IME_ERR_INTERNAL, "imecore 1.5.0 or newer is required for the Japanese API");
    }
}

} // namespace detail

class Engine;

class Session {
public:
    Session() = default;
    explicit Session(ime_session_t handle) noexcept : handle_(handle) {}

    ~Session() { close(); }

    Session(const Session &) = delete;
    Session &operator=(const Session &) = delete;

    Session(Session &&other) noexcept : handle_(other.handle_) {
        other.handle_ = IME_INVALID_HANDLE;
    }

    Session &operator=(Session &&other) noexcept {
        if (this != &other) {
            close();
            handle_ = other.handle_;
            other.handle_ = IME_INVALID_HANDLE;
        }
        return *this;
    }

    void close() noexcept {
        if (handle_ != IME_INVALID_HANDLE) {
            ime_session_free(handle_);
            handle_ = IME_INVALID_HANDLE;
        }
    }

    bool valid() const noexcept { return handle_ != IME_INVALID_HANDLE; }
    ime_session_t handle() const noexcept { return handle_; }

    bool push_key(char ch) const noexcept {
        return ime_session_push_key(handle_, ch) != 0;
    }

    void set_input(const std::string &keys) const {
        check_status(ime_session_set_input(handle_, keys.c_str()), "ime_session_set_input");
    }

    bool backspace() const noexcept {
        return ime_session_backspace(handle_) != 0;
    }

    void reset() const {
        check_status(ime_session_reset(handle_), "ime_session_reset");
    }

    std::string commit_raw() const {
        char *raw = nullptr;
        check_status(ime_session_commit_raw(handle_, &raw), "ime_session_commit_raw");
        struct Guard {
            char *p;
            ~Guard() { ime_free_string(p); }
        } guard{raw};
        return raw != nullptr ? std::string(raw) : std::string();
    }

    SelectResult process_key(uint32_t keysym, bool shift = false, bool ctrl = false) const {
        ime_select_result_t raw{};
        check_status(ime_session_process_key(handle_, keysym, shift, ctrl, &raw), "ime_session_process_key");
        return take_result(raw);
    }

    SelectResult select(int32_t index) const {
        ime_select_result_t raw{};
        check_status(ime_session_select(handle_, index, &raw), "ime_session_select");
        return take_result(raw);
    }

    SelectResult select_on_page(int32_t page_index) const {
        ime_select_result_t raw{};
        check_status(ime_session_select_on_page(handle_, page_index, &raw), "ime_session_select_on_page");
        return take_result(raw);
    }

    bool page_next() const noexcept {
        return ime_session_page_next(handle_) != 0;
    }

    bool page_prev() const noexcept {
        return ime_session_page_prev(handle_) != 0;
    }

    void set_page_size(int32_t page_size) const {
        check_status(ime_session_set_page_size(handle_, page_size), "ime_session_set_page_size");
    }

    void set_context(const std::string &app_id, const std::string &preceding_text) const {
        check_status(
            ime_session_set_context(handle_, app_id.c_str(), preceding_text.c_str()),
            "ime_session_set_context");
    }

    void set_app_id(const std::string &app_id) const {
        check_status(
            ime_session_set_context(handle_, app_id.c_str(), nullptr),
            "ime_session_set_context");
    }

    SessionModes modes() const {
        int32_t fw = 0, ap = 0, trad = 0;
        check_status(ime_session_get_modes(handle_, &fw, &ap, &trad), "ime_session_get_modes");
        return SessionModes{fw != 0, ap != 0, trad != 0};
    }

    void set_modes(bool full_width, bool ascii_punct, bool traditional) const {
        check_status(
            ime_session_set_modes(handle_, full_width ? 1 : 0, ascii_punct ? 1 : 0, traditional ? 1 : 0),
            "ime_session_set_modes");
    }

    void set_private(bool is_private) const {
        check_status(ime_session_set_private(handle_, is_private ? 1 : 0), "ime_session_set_private");
    }

    bool candidate_pinned(int32_t page_index) const noexcept {
        return ime_session_candidate_pinned(handle_, page_index) != 0;
    }

    bool candidate_corrected(int32_t page_index) const noexcept {
        return ime_session_candidate_corrected(handle_, page_index) != 0;
    }

    std::string aux_hint() const {
        char *raw = nullptr;
        check_status(ime_session_get_aux_hint(handle_, &raw), "ime_session_get_aux_hint");
        struct Guard {
            char *p;
            ~Guard() { ime_free_string(p); }
        } guard{raw};
        return raw != nullptr ? std::string(raw) : std::string();
    }

    std::string candidate_reading(int32_t page_index) const {
        char *raw = nullptr;
        check_status(ime_session_candidate_reading(handle_, page_index, &raw), "ime_session_candidate_reading");
        struct Guard {
            char *p;
            ~Guard() { ime_free_string(p); }
        } guard{raw};
        return raw != nullptr ? std::string(raw) : std::string();
    }

    SessionState state() const {
        ime_session_state_t raw{};
        int32_t cursor_bytes = 0;
        int32_t highlighted = 0;
        check_status(ime_session_get_state_with_cursor(handle_, &raw, &cursor_bytes, &highlighted),
                     "ime_session_get_state_with_cursor");
        struct Guard {
            ime_session_state_t *p;
            ~Guard() { ime_free_session_state(p); }
        } guard{&raw};
        return detail::state_from_c(raw, cursor_bytes, highlighted);
    }

    JapanesePage ja_page(bool force_details = false) const {
        detail::require_japanese_api();
        ime_ja_page_v1_t raw{};
        check_status(ime_session_get_ja_page_v1(handle_, force_details ? 1 : 0, &raw),
                     "ime_session_get_ja_page_v1");
        struct Guard {
            ime_ja_page_v1_t *p;
            ~Guard() { ime_free_ja_page_v1(p); }
        } guard{&raw};

        JapanesePage page;
        page.state = detail::state_from_c(raw.state, raw.cursor_bytes, raw.highlighted);
        page.cursor_bytes = raw.cursor_bytes;
        page.highlighted = raw.highlighted;
        page.generation = raw.generation;
        if (raw.aux_hint != nullptr) {
            page.aux_hint = raw.aux_hint;
        }
        page.details.reserve(raw.detail_count);
        for (std::size_t i = 0; i < raw.detail_count; ++i) {
            const ime_ja_detail_v1_t &d = raw.details[i];
            JapaneseDetail item;
            if (d.reading != nullptr) {
                item.reading = d.reading;
            }
            item.cost = d.cost;
            item.has_cost = d.has_cost != 0;
            item.segment_count = d.segment_count;
            item.unlisted = d.unlisted != 0;
            item.spelling_corrected = d.spelling_corrected != 0;
            page.details.push_back(std::move(item));
        }
        return page;
    }

private:
    static SelectResult take_result(ime_select_result_t &raw) {
        struct Guard {
            ime_select_result_t *p;
            ~Guard() { ime_free_select_result(p); }
        } guard{&raw};
        return SelectResult{raw.handled != 0, raw.done != 0, raw.committed ? raw.committed : ""};
    }

    ime_session_t handle_ = IME_INVALID_HANDLE;
};

class Engine {
public:
    explicit Engine(const Config &cfg = Config::defaults()) {
        const ime_config_t c = cfg.to_c();
        handle_ = ime_engine_new(&c);
        if (handle_ == IME_INVALID_HANDLE) {
            throw Error(IME_ERR_INTERNAL, "ime_engine_new returned invalid handle");
        }
        try {
            apply_correction_config(cfg);
        } catch (...) {
            close();
            throw;
        }
    }

    ~Engine() { close(); }

    Engine(const Engine &) = delete;
    Engine &operator=(const Engine &) = delete;

    Engine(Engine &&other) noexcept : handle_(other.handle_) {
        other.handle_ = IME_INVALID_HANDLE;
    }

    Engine &operator=(Engine &&other) noexcept {
        if (this != &other) {
            close();
            handle_ = other.handle_;
            other.handle_ = IME_INVALID_HANDLE;
        }
        return *this;
    }

    void close() noexcept {
        if (handle_ != IME_INVALID_HANDLE) {
            ime_engine_free(handle_);
            handle_ = IME_INVALID_HANDLE;
        }
    }

    bool valid() const noexcept { return handle_ != IME_INVALID_HANDLE; }
    ime_engine_t handle() const noexcept { return handle_; }

    static uint32_t abi_version() noexcept { return ime_abi_version(); }
    static std::string version() {
        const char *v = ime_version();
        return v != nullptr ? std::string(v) : std::string();
    }

    void set_config(const Config &cfg) const {
        const ime_config_t c = cfg.to_c();
        check_status(ime_engine_set_config(handle_, &c), "ime_engine_set_config");
        apply_correction_config(cfg);
    }

    EngineStats stats() const {
        ime_engine_stats_t raw{};
        check_status(ime_engine_get_stats(handle_, &raw), "ime_engine_get_stats");
        return EngineStats{
            raw.dict_entries,
            raw.user_words,
            raw.bigram_entries,
            raw.has_sys_dict != 0,
            raw.has_mlp != 0,
        };
    }

    void load_bigram(const std::string &path) const {
        check_status(ime_engine_load_bigram(handle_, path.c_str()), "ime_engine_load_bigram");
    }

    int32_t load_native_dict(const std::string &path) const {
        int32_t count = 0;
        check_status(
            ime_engine_load_native_dict(handle_, path.c_str(), &count),
            "ime_engine_load_native_dict");
        return count;
    }

    int32_t load_data_dir(const std::string &dir) const {
        int32_t count = 0;
        check_status(
            ime_engine_load_data_dir(handle_, dir.c_str(), &count),
            "ime_engine_load_data_dir");
        return count;
    }

    void load_japanese(const std::string &dir) const {
        detail::require_japanese_api();
        check_status(ime_engine_load_japanese(handle_, dir.c_str()), "ime_engine_load_japanese");
    }

    void open_user_dict(const std::string &path, int32_t seconds = 30) const {
        check_status(ime_engine_open_user_dict(handle_, path.c_str(), seconds), "ime_engine_open_user_dict");
    }

    void set_user_capacity(int32_t capacity) const {
        check_status(ime_engine_set_user_capacity(handle_, capacity), "ime_engine_set_user_capacity");
    }

    int32_t load_user_dict(const std::string &path) const {
        int32_t count = 0;
        check_status(ime_engine_load_user_dict(handle_, path.c_str(), &count), "ime_engine_load_user_dict");
        return count;
    }

    void save_user_dict(const std::string &path) const {
        check_status(ime_engine_save_user_dict(handle_, path.c_str()), "ime_engine_save_user_dict");
    }

    void load_mlp(const std::string &path) const {
        check_status(ime_engine_load_mlp(handle_, path.c_str()), "ime_engine_load_mlp");
    }

    void set_rerank_enabled(bool enabled) const {
        check_status(
            ime_engine_set_rerank_enabled(handle_, enabled ? 1 : 0),
            "ime_engine_set_rerank_enabled");
    }

    void set_vmode(bool enabled) const {
        check_status(
            ime_engine_set_vmode(handle_, enabled ? 1 : 0),
            "ime_engine_set_vmode");
    }

    int32_t load_radical_dict(const std::string &path) const {
        int32_t count = 0;
        check_status(
            ime_engine_load_radical_dict(handle_, path.c_str(), &count),
            "ime_engine_load_radical_dict");
        return count;
    }

    int32_t reload_custom_dict() const {
        int32_t count = 0;
        check_status(
            ime_engine_reload_custom_dict(handle_, &count),
            "ime_engine_reload_custom_dict");
        return count;
    }

    void add_word(const std::string &word, const std::string &pinyin, double score, ime_source_t src = IME_SRC_SYS) const {
        check_status(
            ime_engine_add_word(handle_, word.c_str(), pinyin.c_str(), score, static_cast<int32_t>(src)),
            "ime_engine_add_word");
    }

    void learn(const std::string &word, const std::string &pinyin) const {
        check_status(ime_engine_learn(handle_, word.c_str(), pinyin.c_str()), "ime_engine_learn");
    }

    std::vector<Candidate> convert(const std::string &keys, const std::string &prev_word = {}) const {
        ime_candidate_list_t raw{};
        const char *prev = prev_word.empty() ? nullptr : prev_word.c_str();
        check_status(ime_engine_convert(handle_, keys.c_str(), prev, &raw), "ime_engine_convert");
        struct Guard {
            ime_candidate_list_t *p;
            ~Guard() { ime_free_candidates(p); }
        } guard{&raw};

        std::vector<Candidate> out;
        out.reserve(raw.count);
        for (std::size_t i = 0; i < raw.count; ++i) {
            out.push_back(detail::from_c(raw.items[i]));
        }
        return out;
    }

    Session new_session() const {
        const ime_session_t s = ime_session_new(handle_);
        if (s == IME_INVALID_HANDLE) {
            throw Error(IME_ERR_INVALID_HANDLE, last_error_message());
        }
        return Session(s);
    }

    Session new_session(ime_language_t language) const {
        detail::require_japanese_api();
        const ime_session_t s = ime_session_new_language(handle_, language);
        if (s == IME_INVALID_HANDLE) {
            throw Error(IME_ERR_INVALID_HANDLE, last_error_message());
        }
        return Session(s);
    }

    Session new_japanese_session() const {
        return new_session(IME_LANGUAGE_JA);
    }

private:
    void apply_correction_config(const Config &cfg) const {
        check_status(
            ime_engine_set_correction(
                handle_,
                cfg.enable_typo_correction ? 1 : 0,
                cfg.prefer_correction ? 1 : 0),
            "ime_engine_set_correction");
        set_vmode(cfg.enable_vmode);
    }

    ime_engine_t handle_ = IME_INVALID_HANDLE;
};

} // namespace imecore
