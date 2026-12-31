#include <fcitx-config/configuration.h>
#include <fcitx-config/option.h>
#include <fcitx-utils/capabilityflags.h>
#include <fcitx-utils/event.h>
#include <fcitx-utils/key.h>
#include <fcitx-utils/misc.h>
#include <fcitx-utils/standardpath.h>
#include <fcitx-utils/textformatflags.h>
#include <fcitx-utils/trackableobject.h>
#include <fcitx-utils/unixfd.h>
#include <fcitx-utils/utf8.h>
#include <fcitx/action.h>
#include <fcitx/addonfactory.h>
#include <fcitx/addoninstance.h>
#include <fcitx/addonmanager.h>
#include <fcitx/candidatelist.h>
#include <fcitx/event.h>
#include <fcitx/inputcontext.h>
#include <fcitx/inputcontextmanager.h>
#include <fcitx/inputcontextproperty.h>
#include <fcitx/inputmethodengine.h>
#include <fcitx/inputpanel.h>
#include <fcitx/instance.h>
#include <fcitx/statusarea.h>
#include <fcitx/userinterfacemanager.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <filesystem>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <sys/inotify.h>
#include <sys/stat.h>
#include <thread>
#include <unistd.h>
#include <vector>

#include "imecore_wrapper.hpp"
#include "../user_dictionary.h"

namespace fcitx {

namespace {

constexpr auto kShiftTapWindow = std::chrono::milliseconds(800);
constexpr const char *kPrefFileName = "preferences.json";
constexpr const char *kCustomDictFileName = "custom.dict.yaml";

enum class Lang { Zh, Ja };

Lang entry_language(const InputMethodEntry *entry) {
    if (entry != nullptr &&
        (entry->uniqueName() == "sora-ja" || entry->languageCode() == "ja")) {
        return Lang::Ja;
    }
    return Lang::Zh;
}

bool is_ja_word_sym(uint32_t sym) {
    return (sym >= '0' && sym <= '9') || (sym >= 'A' && sym <= 'Z') ||
           (sym >= 'a' && sym <= 'z') ||
           (sym >= FcitxKey_KP_0 && sym <= FcitxKey_KP_9);
}

struct PrefStamp {
    bool initialized = false;
    bool exists = false;
    uint64_t dev = 0;
    uint64_t ino = 0;
    int64_t mtime_sec = 0;
    int64_t mtime_nsec = 0;
    int64_t size = 0;

    bool operator==(const PrefStamp &other) const noexcept {
        if (!initialized || !other.initialized || exists != other.exists) {
            return false;
        }
        if (!exists) {
            return true;
        }
        return dev == other.dev &&
               ino == other.ino &&
               mtime_sec == other.mtime_sec &&
               mtime_nsec == other.mtime_nsec &&
               size == other.size;
    }
};

std::string preferences_dir_path() {
    if (const char *xdg = std::getenv("XDG_CONFIG_HOME"); xdg != nullptr && *xdg != '\0') {
        return std::string(xdg) + "/imecore";
    }
    if (const char *home = std::getenv("HOME"); home != nullptr && *home != '\0') {
        return std::string(home) + "/.config/imecore";
    }
    return {};
}

std::string preferences_file_path() {
    const std::string dir = preferences_dir_path();
    return dir.empty() ? std::string() : (dir + "/" + kPrefFileName);
}

std::string custom_dict_file_path() {
    const std::string dir = preferences_dir_path();
    return dir.empty() ? std::string() : (dir + "/" + kCustomDictFileName);
}

PrefStamp read_file_stamp(const std::string &path) {
    PrefStamp out;
    out.initialized = true;
    struct stat st {};
    if (!path.empty() && ::stat(path.c_str(), &st) == 0) {
        out.exists = true;
        out.dev = static_cast<uint64_t>(st.st_dev);
        out.ino = static_cast<uint64_t>(st.st_ino);
        out.mtime_sec = static_cast<int64_t>(st.st_mtim.tv_sec);
        out.mtime_nsec = static_cast<int64_t>(st.st_mtim.tv_nsec);
        out.size = static_cast<int64_t>(st.st_size);
    }
    return out;
}

PrefStamp read_pref_stamp() {
    return read_file_stamp(preferences_file_path());
}

PrefStamp read_custom_dict_stamp() {
    return read_file_stamp(custom_dict_file_path());
}

std::string resolve_preferences_exec() {
    if (const char *env = std::getenv("SORA_PREFERENCES_EXEC"); env != nullptr && *env != '\0') {
        return env;
    }
#ifdef SORA_PREFERENCES_EXEC
    if (::access(SORA_PREFERENCES_EXEC, X_OK) == 0) {
        return SORA_PREFERENCES_EXEC;
    }
#endif
#ifdef SORA_BUILD_PREFERENCES_EXEC
    if (::access(SORA_BUILD_PREFERENCES_EXEC, X_OK) == 0) {
        return SORA_BUILD_PREFERENCES_EXEC;
    }
#endif
    if (auto found = StandardPath::findExecutable("sora-preferences"); !found.empty()) {
        return found;
    }
    return "sora-preferences";
}

bool data_dir_ready(const std::string &dir) {
    std::error_code ec;
    return std::filesystem::is_regular_file(std::filesystem::path(dir) / "imecore_dict.bin", ec);
}

std::string default_data_dir() {
    if (const char *override = std::getenv("IMECORE_DATA_DIR");
        override != nullptr && *override != '\0') {
        return override;
    }
    const char *candidates[] = {"/usr/share/imecore", "/usr/local/share/imecore"};
    for (const char *dir : candidates) {
        if (data_dir_ready(dir)) {
            return dir;
        }
    }
    if (const char *xdg = std::getenv("XDG_DATA_HOME"); xdg != nullptr && *xdg != '\0') {
        std::string dir = std::string(xdg) + "/imecore";
        if (data_dir_ready(dir)) {
            return dir;
        }
    } else if (const char *home = std::getenv("HOME"); home != nullptr && *home != '\0') {
        std::string dir = std::string(home) + "/.local/share/imecore";
        if (data_dir_ready(dir)) {
            return dir;
        }
    }
    return "/usr/share/imecore";
}

std::string resolve_ja_data_dir() {
    if (const char *override = std::getenv("SORA_JA_DATA_DIR");
        override != nullptr && *override != '\0') {
        return override;
    }
    std::vector<std::string> candidates{"/usr/share/imecore/ja",
                                        "/usr/local/share/imecore/ja"};
    if (const char *xdg = std::getenv("XDG_DATA_HOME");
        xdg != nullptr && *xdg != '\0') {
        candidates.push_back(std::string(xdg) + "/imecore/ja");
    } else if (const char *home = std::getenv("HOME");
               home != nullptr && *home != '\0') {
        candidates.push_back(std::string(home) + "/.local/share/imecore/ja");
    }
    for (const auto &dir : candidates) {
        std::error_code ec;
        const auto base = std::filesystem::path(dir);
        if (std::filesystem::is_regular_file(base / "current" / "manifest.json", ec)) {
            return (base / "current").string();
        }
        ec.clear();
        if (std::filesystem::is_regular_file(base / "manifest.json", ec)) {
            return dir;
        }
    }
    return "/usr/share/imecore/ja/current";
}

std::string default_user_dict_path() {
    if (const char *override = std::getenv("IMECORE_USER_DICT");
        override != nullptr && *override != '\0') {
        return override;
    }
    if (const char *xdg = std::getenv("XDG_DATA_HOME"); xdg != nullptr && *xdg != '\0') {
        return std::string(xdg) + "/imecore/user.dict";
    }
    if (const char *home = std::getenv("HOME"); home != nullptr && *home != '\0') {
        return std::string(home) + "/.local/share/imecore/user.dict";
    }
    return {};
}

// SurroundingText::cursor() and anchor() are Unicode character offsets.
// Return std::nullopt when the client does not support surrounding text so
// Session preserves its own committed word history across commits.
std::optional<std::string> preceding_text(InputContext *ic) {
    if (ic == nullptr || !ic->capabilityFlags().test(CapabilityFlag::SurroundingText)) {
        return std::nullopt;
    }
    const auto &surrounding = ic->surroundingText();
    if (!surrounding.isValid()) {
        return std::string();
    }
    const auto &text = surrounding.text();
    if (text.empty()) {
        return std::string();
    }
    const std::size_t totalChars = utf8::lengthValidated(text);
    if (totalChars == utf8::INVALID_LENGTH) {
        return std::string();
    }
    const std::size_t effChars = std::min<std::size_t>(
        std::min(surrounding.cursor(), surrounding.anchor()), totalChars);
    if (effChars == 0) {
        return std::string();
    }
    const std::size_t startChar = effChars > 32 ? effChars - 32 : 0;
    const auto startIt = utf8::nextNChar(text.begin(), startChar);
    const auto endIt = utf8::nextNChar(startIt, effChars - startChar);
    return std::string(startIt, endIt);
}

bool bypass_field(InputContext *ic) {
    if (ic == nullptr) {
        return false;
    }
    const auto flags = ic->capabilityFlags();
    return flags.testAny(CapabilityFlags(CapabilityFlag::Password) |
                         CapabilityFlag::Disable |
                         CapabilityFlag::Digit |
                         CapabilityFlag::Number |
                         CapabilityFlag::Dialable |
                         CapabilityFlag::Email);
}

bool incognito_field(InputContext *ic) {
    return ic != nullptr && ic->capabilityFlags().test(CapabilityFlag::Sensitive);
}

bool has_valid_cursor_rect(InputContext *ic) {
    if (ic == nullptr) {
        return false;
    }
    const auto &rect = ic->cursorRect();
    return rect.left() != 0 || rect.top() != 0 || rect.right() != 0 || rect.bottom() != 0;
}

FCITX_CONFIGURATION(
    ImeCoreAddonConfig,
    ExternalOption preferences{
        this, "Preferences", "Sora 首选项",
        resolve_preferences_exec()};
);

class ImeCoreEngine;

class ImeCoreCandidateWord : public CandidateWord {
public:
    ImeCoreCandidateWord(ImeCoreEngine *engine, int32_t pageIdx, Text text, Lang lang,
                         uint64_t generation)
        : CandidateWord(std::move(text)),
          engine_(engine),
          pageIdx_(pageIdx),
          lang_(lang),
          generation_(generation) {}

    void select(InputContext *ic) const override;

private:
    ImeCoreEngine *engine_;
    int32_t pageIdx_;
    Lang lang_;
    uint64_t generation_;
};

class ImeCoreCandidateList : public CandidateList,
                             public PageableCandidateList,
                             public CursorMovableCandidateList {
public:
    ImeCoreCandidateList(ImeCoreEngine *engine,
                         InputContext *ic,
                         const imecore::Session &session,
                         const imecore::SessionState &st,
                         bool vertical,
                         bool showPinyin,
                         bool japanese = false,
                         uint64_t generation = 0,
                         std::vector<std::string> readings = {})
        : engine_(engine),
          ic_(ic->watch()),
          layout_(vertical ? CandidateLayoutHint::Vertical : CandidateLayoutHint::Horizontal),
          cursor_(st.candidates.empty() ? -1 : std::clamp<int>(st.highlighted, 0, static_cast<int>(st.candidates.size()) - 1)),
          page_(std::max(0, st.page)),
          totalPages_(std::max(1, st.total_pages)),
          japanese_(japanese),
          generation_(generation) {
        setPageable(this);
        setCursorMovable(this);
        words_.reserve(st.candidates.size());
        labels_.reserve(st.candidates.size());
        for (std::size_t i = 0; i < st.candidates.size(); ++i) {
            const int32_t pageIdx = static_cast<int32_t>(i);
            const bool pinned =
                !japanese_ && !st.associating && session.candidate_pinned(pageIdx);
            std::string reading;
            if (japanese_) {
                if (i < readings.size()) {
                    reading = std::move(readings[i]);
                }
            } else {
                reading = !st.associating ? session.candidate_reading(pageIdx)
                                          : std::string();
            }
            std::string display = st.candidates[i].word;
            if (!reading.empty()) {
                display += " (" + reading + ")";
            }
            if (!japanese_ && pinned) {
                display += " ★";
            }
            if (!japanese_ && showPinyin && reading.empty() &&
                !st.candidates[i].pinyin.empty()) {
                display += "  " + st.candidates[i].pinyin;
            }
            words_.push_back(std::make_unique<ImeCoreCandidateWord>(
                engine_, pageIdx, Text(std::move(display)),
                japanese_ ? Lang::Ja : Lang::Zh, generation_));
            labels_.emplace_back(std::to_string(i + 1) + ". ");
        }
    }

    const Text &label(int idx) const override {
        if (idx < 0 || static_cast<std::size_t>(idx) >= labels_.size()) {
            return emptyText_;
        }
        return labels_[static_cast<std::size_t>(idx)];
    }

    const CandidateWord &candidate(int idx) const override {
        return *words_.at(static_cast<std::size_t>(idx));
    }

    int size() const override { return static_cast<int>(words_.size()); }
    int cursorIndex() const override { return cursor_; }
    CandidateLayoutHint layoutHint() const override { return layout_; }

    // PageableCandidateList
    bool hasPrev() const override { return page_ > 0; }
    bool hasNext() const override { return page_ + 1 < totalPages_; }
    void prev() override;
    void next() override;
    bool usedNextBefore() const override { return page_ > 0; }
    int totalPages() const override { return totalPages_; }
    int currentPage() const override { return page_; }
    void setPage(int page) override;

    // CursorMovableCandidateList
    void prevCandidate() override;
    void nextCandidate() override;

private:
    ImeCoreEngine *engine_;
    TrackableObjectReference<InputContext> ic_;
    CandidateLayoutHint layout_;
    int cursor_;
    int page_;
    int totalPages_;
    std::vector<std::unique_ptr<ImeCoreCandidateWord>> words_;
    std::vector<Text> labels_;
    Text emptyText_;
    bool japanese_;
    uint64_t generation_;
};

struct LangSettings {
    ime_desktop_options_t options{0, 0, 0, 1, 1};
    bool loaded = false;
    bool direct = false;
};

class ImeCoreState : public InputContextProperty {
public:
    explicit ImeCoreState(imecore::Engine &eng) : session_(eng.new_session()) {}

    imecore::Session &session() { return session_; }
    const imecore::Session &session() const { return session_; }
    imecore::Session *jaSession() { return ja_ ? &*ja_ : nullptr; }
    const imecore::Session *jaSession() const { return ja_ ? &*ja_ : nullptr; }
    bool createJaSession(imecore::Engine &eng) {
        if (ja_) {
            return true;
        }
        try {
            ja_.emplace(eng.new_japanese_session());
        } catch (...) {
            return false;
        }
        return ja_.has_value();
    }

    bool needCopy() const override { return true; }
    void copyTo(InputContextProperty *other) override {
        auto *dst = static_cast<ImeCoreState *>(other);
        if (dst == this) {
            return;
        }
        const auto m = session_.modes();
        dst->session_.set_modes(m.full_width, m.ascii_punct, m.traditional);
        if (ja_ && dst->ja_) {
            const auto jm = ja_->modes();
            dst->ja_->set_modes(jm.full_width, jm.ascii_punct, jm.traditional);
        }
    }

    KeySym pendingShift = FcitxKey_None;
    std::chrono::steady_clock::time_point pendingShiftTime{};
    uint64_t prefGen = 0;
    bool explicitlyBlurred = false;
    bool awaitingFocusTurn = false;
    std::unique_ptr<EventSource> focusDefer;
    bool jaPassthrough = false;

    void clearPendingShift() noexcept {
        pendingShift = FcitxKey_None;
        pendingShiftTime = {};
    }

private:
    imecore::Session session_;
    std::optional<imecore::Session> ja_;
};

class ImeCoreEngine : public InputMethodEngineV2 {
    enum class JaLoadState : int { Unloaded, Loading, Ready, Failed, Closed };

public:
    explicit ImeCoreEngine(Instance *instance)
        : instance_(instance),
          engine_(imecore::Config::defaults()),
          factory_([this](InputContext &) { return new ImeCoreState(engine_); }),
          jaDataDir_(resolve_ja_data_dir()) {
        const std::string dataDir = default_data_dir();
        engine_.load_data_dir(dataDir);
        open_desktop_user_dictionary(engine_.handle(), default_user_dict_path().c_str());
        instance_->inputContextManager().registerProperty("imecoreState", &factory_);

        prefStamp_ = read_pref_stamp();
        customDictStamp_ = read_custom_dict_stamp();
        initActions();
        initInotify();
        initJapaneseLoader();
        initEventWatchers();

        if (auto *dummy = instance_->inputContextManager().dummyInputContext()) {
            reloadPreferencesFromDisk(dummy->propertyFor(&factory_));
        }
    }

    ~ImeCoreEngine() override {
        closed_.store(true);
        jaLoadEvent_.reset();
        if (jaWorker_.joinable()) {
            jaWorker_.join();
        }
        jaPipeWrite_.reset();
        jaPipeRead_.reset();
        prefIoEvent_.reset();
        if (inotifyFd_.isValid() && prefWatchWd_ >= 0) {
            ::inotify_rm_watch(inotifyFd_.fd(), prefWatchWd_);
            prefWatchWd_ = -1;
        }
        inotifyFd_.reset();
        eventWatchers_.clear();
        actionConns_.clear();

        auto &ui = instance_->userInterfaceManager();
        for (Action *act : {static_cast<Action *>(&inputModeAction_),
                            static_cast<Action *>(&tradAction_),
                            static_cast<Action *>(&punctAction_),
                            static_cast<Action *>(&widthAction_),
                            static_cast<Action *>(&sepAction_),
                            static_cast<Action *>(&setupAction_)}) {
            ui.unregisterAction(act);
        }

        if (factory_.registered()) {
            factory_.unregister();
        }
        engine_.close();
    }

    const Configuration *getConfig() const override {
        // Re-evaluate SORA_PREFERENCES_EXEC dynamically in case environment/PATH changed.
        config_ = ImeCoreAddonConfig{};
        return &config_;
    }

    void setConfig(const RawConfig &) override {}

    std::string subMode(const InputMethodEntry &entry, InputContext &ic) override {
        const Lang lang = entry_language(&entry);
        if (lang == Lang::Ja) {
            return directInput(&ic, lang) ? "英文モード" : "日本語モード";
        }
        return directInput(&ic, lang) ? "英文模式" : "中文模式";
    }

    std::string subModeLabelImpl(const InputMethodEntry &entry, InputContext &ic) override {
        const Lang lang = entry_language(&entry);
        if (lang == Lang::Ja) {
            return directInput(&ic, lang) ? "英" : "日";
        }
        return directInput(&ic, lang) ? "英" : "中";
    }

    void activate(const InputMethodEntry &entry, InputContextEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        const Lang lang = entry_language(&entry);
        state->jaPassthrough = false;
        syncPreferencesIfNeeded(state);

        if (event.type() == EventType::InputContextSwitchInputMethod) {
            const auto &sw = static_cast<InputContextSwitchInputMethodEvent &>(event);
            if ((sw.reason() == InputMethodSwitchedReason::Trigger ||
                 sw.reason() == InputMethodSwitchedReason::AltTrigger ||
                 sw.reason() == InputMethodSwitchedReason::Activate) &&
                !settingsFor(lang).options.english) {
                settingsFor(lang).direct = false;
            }
        }

        if (lang == Lang::Ja) {
            startJapaneseLoadIfNeeded(true);
        }
        attachStatusActions(ic);
        if (lang == Lang::Ja) {
            if (jaState_.load() == JaLoadState::Ready) {
                ensureJapaneseSession(ic, state);
            }
            if (auto *ja = state->jaSession()) {
                ja->set_private(incognito_field(ic));
            }
            if (!textInputFocused(ic, state) || directInput(ic)) {
                if (auto *ja = state->jaSession()) {
                    ja->reset();
                }
                state->jaPassthrough = false;
                updateStatusArea(ic);
                updateUI(ic);
                return;
            }
            updateStatusArea(ic);
            updateUI(ic);
            return;
        }

        state->session().set_private(incognito_field(ic));
        if (!textInputFocused(ic, state) || directInput(ic)) {
            state->session().reset();
            updateStatusArea(ic);
            updateUI(ic);
            return;
        }
        syncContext(ic, state->session());
        updateStatusArea(ic);
        updateUI(ic);
    }

    void deactivate(const InputMethodEntry &entry, InputContextEvent &event) override {
        const Lang lang = entry_language(&entry);
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        if (event.type() == EventType::InputContextSwitchInputMethod) {
            const auto &sw = static_cast<InputContextSwitchInputMethodEvent &>(event);
            if (lang == Lang::Ja) {
                if (sw.reason() != InputMethodSwitchedReason::CapabilityChanged) {
                    if (auto *ja = state->jaSession()) {
                        const auto st = ja->state();
                        if (st.composing && textInputFocused(ic, state) &&
                            !bypass_field(ic)) {
                            const auto res = ja->process_key(FcitxKey_Return, false, false);
                            if (res.done && !res.committed.empty()) {
                                ic->commitString(res.committed);
                            }
                        }
                    }
                }
            } else if (sw.reason() == InputMethodSwitchedReason::Trigger ||
                       sw.reason() == InputMethodSwitchedReason::AltTrigger ||
                       sw.reason() == InputMethodSwitchedReason::Deactivate) {
                const auto st = state->session().state();
                if (st.composing && !st.associating) {
                    auto raw = state->session().commit_raw();
                    if (!raw.empty()) {
                        ic->commitString(raw);
                    }
                }
            }
        }
        resetContextSessions(state);
        ic->inputPanel().reset();
        ic->updatePreedit();
        ic->updateUserInterface(UserInterfaceComponent::InputPanel);
    }

    void reset(const InputMethodEntry &, InputContextEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        resetContextSessions(state);
        updateUI(ic);
    }

    void selectCandidateOnPage(InputContext *ic, int32_t pageIdx, Lang expectedLang,
                               uint64_t expectedGeneration = 0) {
        if (ic == nullptr || !isActiveOn(ic) || activeLang(ic) != expectedLang) {
            return;
        }
        auto *state = ic->propertyFor(&factory_);
        state->clearPendingShift();
        if (!textInputFocused(ic, state) || directInput(ic)) {
            return;
        }
        imecore::Session *sess =
            expectedLang == Lang::Ja ? state->jaSession() : &state->session();
        if (sess == nullptr ||
            (expectedLang == Lang::Ja && jaState_.load() != JaLoadState::Ready)) {
            return;
        }
        if (expectedLang == Lang::Ja) {
            const auto page = sess->ja_page();
            if (expectedGeneration != 0 && page.generation != expectedGeneration) {
                return;
            }
        }
        sess->set_private(incognito_field(ic));
        const auto res = sess->select_on_page(pageIdx);
        if (res.done && !res.committed.empty()) {
            ic->commitString(res.committed);
        }
        updateUI(ic);
    }

    void pageCandidates(InputContext *ic, bool next, int targetPage = -1,
                        Lang expectedLang = Lang::Zh, uint64_t expectedGeneration = 0) {
        if (ic == nullptr || !isActiveOn(ic) || activeLang(ic) != expectedLang) {
            return;
        }
        auto *state = ic->propertyFor(&factory_);
        state->clearPendingShift();
        if (!textInputFocused(ic, state) || directInput(ic)) {
            return;
        }
        imecore::Session *sess =
            expectedLang == Lang::Ja ? state->jaSession() : &state->session();
        if (sess == nullptr ||
            (expectedLang == Lang::Ja && jaState_.load() != JaLoadState::Ready)) {
            return;
        }
        int currentPage = 0;
        int totalPages = 1;
        if (expectedLang == Lang::Ja) {
            const auto page = sess->ja_page();
            if (expectedGeneration != 0 && page.generation != expectedGeneration) {
                return;
            }
            if (!page.state.composing) {
                return;
            }
            currentPage = page.state.page;
            totalPages = std::max(1, static_cast<int>(page.state.total_pages));
        } else {
            const auto st = sess->state();
            if (!st.composing) {
                return;
            }
            currentPage = st.page;
            totalPages = std::max(1, static_cast<int>(st.total_pages));
        }
        bool changed = false;
        if (targetPage >= 0) {
            targetPage = std::clamp(targetPage, 0, totalPages - 1);
            if (targetPage == currentPage) {
                return;
            }
            while (currentPage < targetPage && sess->page_next()) {
                ++currentPage;
                changed = true;
            }
            while (currentPage > targetPage && sess->page_prev()) {
                --currentPage;
                changed = true;
            }
        } else {
            changed = next ? sess->page_next() : sess->page_prev();
        }
        if (changed) {
            updateUI(ic);
        }
    }

    void moveCandidateCursor(InputContext *ic, bool prev, Lang expectedLang = Lang::Zh,
                             uint64_t expectedGeneration = 0) {
        if (ic == nullptr || !isActiveOn(ic) || activeLang(ic) != expectedLang) {
            return;
        }
        auto *state = ic->propertyFor(&factory_);
        state->clearPendingShift();
        if (!textInputFocused(ic, state) || directInput(ic)) {
            return;
        }
        imecore::Session *sess =
            expectedLang == Lang::Ja ? state->jaSession() : &state->session();
        if (sess == nullptr ||
            (expectedLang == Lang::Ja && jaState_.load() != JaLoadState::Ready)) {
            return;
        }
        if (expectedLang == Lang::Ja) {
            const auto page = sess->ja_page();
            if (expectedGeneration != 0 && page.generation != expectedGeneration) {
                return;
            }
            if (!page.state.composing) {
                return;
            }
        } else if (!sess->state().composing) {
            return;
        }
        sess->process_key(prev ? FcitxKey_Up : FcitxKey_Down, false, false);
        updateUI(ic);
    }

    void keyEvent(const InputMethodEntry &entry, KeyEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        const Lang lang = entry_language(&entry);

        // Frontends such as dbusfrontend and xim call ic->focusIn() synchronously
        // inside processKeyEvent() when an unfocused context receives a stray key.
        // Reject that synthetic focus and restore unfocused state until a genuine
        // FocusIn, SetSurroundingText, or SetCursorRect arrives.
        if (state->awaitingFocusTurn) {
            state->awaitingFocusTurn = false;
            state->focusDefer.reset();
            resetContextSessions(state);
            updateUI(ic);
            ic->focusOut();
            return;
        }

        const auto key = event.rawKey();
        const auto rawStates = key.states();
        const auto now = std::chrono::steady_clock::now();
        const bool tap = event.isRelease() &&
                         state->pendingShift != FcitxKey_None &&
                         key.sym() == state->pendingShift &&
                         (now - state->pendingShiftTime) <= kShiftTapWindow;
        state->clearPendingShift();
        if (!textInputFocused(ic, state) || bypass_field(ic)) {
            state->jaPassthrough = false;
            auto *active = sessionFor(lang, state);
            if (active != nullptr && active->state().composing) {
                active->reset();
                updateUI(ic);
            }
            return;
        }

        syncPreferencesIfNeeded(state);
        if (lang == Lang::Ja) {
            if (jaState_.load() == JaLoadState::Unloaded) {
                startJapaneseLoadIfNeeded(false);
            }
            if (jaState_.load() != JaLoadState::Ready) {
                const bool hasShortcutMod = rawStates.testAny(
                    KeyStates(KeyState::Ctrl) | KeyState::Alt | KeyState::Super |
                    KeyState::Super2 | KeyState::Meta | KeyState::Hyper | KeyState::Hyper2);
                if (!event.isRelease() && !hasShortcutMod &&
                    is_ja_word_sym(static_cast<uint32_t>(key.sym()))) {
                    state->jaPassthrough = true;
                }
                updateUI(ic);
                return;
            }
            if (!ensureJapaneseSession(ic, state)) {
                updateUI(ic);
                return;
            }
        }
        imecore::Session *sess = sessionFor(lang, state);
        if (sess == nullptr) {
            updateUI(ic);
            return;
        }
        sess->set_private(incognito_field(ic));

        if (rawStates.testAny(KeyStates(KeyState::Alt) | KeyState::Super | KeyState::Super2 |
                              KeyState::Meta | KeyState::Hyper | KeyState::Hyper2) ||
            (event.isRelease() && !tap)) {
            return;
        }
        const bool ctrl = rawStates.test(KeyState::Ctrl);
        const bool shift = rawStates.test(KeyState::Shift);
        const bool capsLock = rawStates.test(KeyState::CapsLock);
        const bool isRepeat = rawStates.test(KeyState::Repeat);

        if (!event.isRelease() && (key.sym() == FcitxKey_Shift_L || key.sym() == FcitxKey_Shift_R)) {
            if (!ctrl && !shift && !isRepeat) {
                state->pendingShift = key.sym();
                state->pendingShiftTime = now;
            }
            return;
        }

        const bool isSpaceSym = (key.sym() == FcitxKey_space || key.sym() == FcitxKey_KP_Space);
        LangSettings &cfg = settingsFor(lang);
        if ((cfg.options.shift_switch && tap && !ctrl) ||
            (cfg.options.ctrl_space_switch && ctrl && !shift && isSpaceSym)) {
            toggleDirectMode(ic, state);
            event.filterAndAccept();
            return;
        }
        if (event.isRelease()) {
            return;
        }
        if (cfg.direct) {
            state->jaPassthrough = false;
            return;
        }

        if (lang == Lang::Ja && state->jaPassthrough) {
            if (ctrl) {
                state->jaPassthrough = false;
                return;
            }
            if (is_ja_word_sym(static_cast<uint32_t>(key.sym()))) {
                return;
            }
            // Non-word delimiter ends load-time passthrough; fall through so
            // punctuation and spaces follow normal Japanese idle rules.
            state->jaPassthrough = false;
        }

        if (lang == Lang::Zh) {
            const bool allowedCtrl = (!shift && (key.sym() == FcitxKey_period ||
                                                 key.sym() == FcitxKey_Up ||
                                                 key.sym() == FcitxKey_Down ||
                                                 key.sym() == FcitxKey_Delete ||
                                                 key.sym() == FcitxKey_KP_Up ||
                                                 key.sym() == FcitxKey_KP_Down ||
                                                 key.sym() == FcitxKey_KP_Delete)) ||
                                     (shift && (key.sym() == FcitxKey_F || key.sym() == FcitxKey_f));
            if (ctrl && !allowedCtrl) {
                return;
            }

            if (capsLock && !ctrl && !(shift && isSpaceSym)) {
                if (!sess->modes().full_width) {
                    const auto st = sess->state();
                    if (st.composing && !st.associating) {
                        auto raw = sess->commit_raw();
                        if (!raw.empty()) {
                            ic->commitString(raw);
                        }
                        updateUI(ic);
                    } else if (st.composing) {
                        sess->reset();
                        updateUI(ic);
                    }
                    return;
                }
            }
            syncContext(ic, *sess);
        } else {
            const bool allowedJaCtrl = !shift && (key.sym() == FcitxKey_period);
            if (ctrl && !allowedJaCtrl) {
                return;
            }
            if (capsLock && !ctrl && !(shift && isSpaceSym)) {
                if (!sess->modes().full_width) {
                    const auto st = sess->state();
                    if (st.composing) {
                        const auto res = sess->process_key(FcitxKey_Return, false, false);
                        if (res.done && !res.committed.empty()) {
                            ic->commitString(res.committed);
                        }
                        updateUI(ic);
                    }
                    return;
                }
            }
        }

        const auto modesBefore = sess->modes();
        const uint32_t rawSym = static_cast<uint32_t>(key.sym());
        const auto res = sess->process_key(rawSym, shift, ctrl);
        if (res.done && !res.committed.empty()) {
            ic->commitString(res.committed);
        }
        const auto modesAfter = sess->modes();
        if (modesBefore.full_width != modesAfter.full_width ||
            modesBefore.ascii_punct != modesAfter.ascii_punct ||
            modesBefore.traditional != modesAfter.traditional) {
            ic->updateProperty(&factory_);
            updateStatusArea(ic);
        }
        updateUI(ic);
        if (res.handled) {
            event.filterAndAccept();
        }
    }

private:
    bool isActiveOn(InputContext *ic) const {
        return ic != nullptr && instance_->inputMethodEngine(ic) == this;
    }

    Lang activeLang(InputContext *ic) const {
        return entry_language(instance_->inputMethodEntry(ic));
    }

    LangSettings &settingsFor(Lang lang) {
        return lang == Lang::Ja ? jaSettings_ : zhSettings_;
    }

    const LangSettings &settingsFor(Lang lang) const {
        return lang == Lang::Ja ? jaSettings_ : zhSettings_;
    }

    imecore::Session *sessionFor(Lang lang, ImeCoreState *state) const {
        if (state == nullptr) {
            return nullptr;
        }
        if (lang == Lang::Ja) {
            if (jaState_.load() != JaLoadState::Ready) {
                return nullptr;
            }
            return state->jaSession();
        }
        return &state->session();
    }

    imecore::Session *activeSession(InputContext *ic, ImeCoreState *state) const {
        return sessionFor(activeLang(ic), state);
    }

    void resetContextSessions(ImeCoreState *state) {
        if (state == nullptr) {
            return;
        }
        state->clearPendingShift();
        state->session().reset();
        if (auto *ja = state->jaSession()) {
            ja->reset();
        }
        state->jaPassthrough = false;
    }

    void resetActiveSession(InputContext *ic, ImeCoreState *state) {
        if (state == nullptr) {
            return;
        }
        const Lang lang = activeLang(ic);
        if (auto *sess = sessionFor(lang, state)) {
            sess->reset();
        }
        if (lang == Lang::Ja) {
            state->jaPassthrough = false;
        }
    }

    bool directInput(InputContext *ic, Lang lang) const {
        return settingsFor(lang).direct || bypass_field(ic);
    }

    bool directInput(InputContext *ic) const {
        return directInput(ic, activeLang(ic));
    }

    imecore::SessionModes activeModes(InputContext *ic, ImeCoreState *state) const {
        if (state != nullptr) {
            if (activeLang(ic) == Lang::Ja) {
                if (auto *ja = state->jaSession()) {
                    return ja->modes();
                }
            } else {
                return state->session().modes();
            }
        }
        return imecore::SessionModes{};
    }

    bool textInputFocused(InputContext *ic, const ImeCoreState *state) const {
        if (ic == nullptr || !ic->hasFocus() || ic->frontendName() == "dummy") {
            return false;
        }
        if (state != nullptr && state->awaitingFocusTurn) {
            return false;
        }
        // XIM focuses the context on the first key, including games that never
        // entered a text field. A real XIM field reports a cursor rectangle.
        if (ic->frontendName() == "xim" && !has_valid_cursor_rect(ic)) {
            return false;
        }
        return true;
    }

    InputContext *resolveActionContext(InputContext *ic) const {
        if (ic != nullptr && ic->frontendName() != "dummy") {
            return ic;
        }
        if (auto *focused = instance_->lastFocusedInputContext();
            focused != nullptr && focused->frontendName() != "dummy") {
            return focused;
        }
        return instance_->mostRecentInputContext();
    }

    std::string jaStatusHint() const {
        switch (jaState_.load()) {
        case JaLoadState::Loading:
            return "Sora 日本語: 辞書を読み込み中…";
        case JaLoadState::Failed:
            return "Sora 日本語: 辞書を読み込めません（日本語データを確認してください）";
        default:
            return "Sora 日本語: 辞書を準備中…";
        }
    }

    bool ensureJapaneseSession(InputContext *ic, ImeCoreState *state) {
        if (state == nullptr || jaState_.load() != JaLoadState::Ready) {
            return false;
        }
        if (state->jaSession() == nullptr) {
            if (!state->createJaSession(engine_)) {
                return false;
            }
            loadPreferencesForSession(Lang::Ja, *state->jaSession());
        }
        if (ic != nullptr) {
            state->jaSession()->set_private(incognito_field(ic));
        }
        return true;
    }

    void initJapaneseLoader() {
        int fds[2];
        if (::pipe2(fds, O_NONBLOCK | O_CLOEXEC) != 0) {
            return;
        }
        jaPipeRead_ = UnixFD::own(fds[0]);
        jaPipeWrite_ = UnixFD::own(fds[1]);
        jaLoadEvent_ = instance_->eventLoop().addIOEvent(
            jaPipeRead_.fd(), IOEventFlag::In,
            [this](EventSourceIO *, int, IOEventFlags) {
                onJapaneseLoadDone();
                return true;
            });
    }

    void startJapaneseLoadIfNeeded(bool retryFailed) {
        const JaLoadState cur = jaState_.load();
        if (cur == JaLoadState::Loading || cur == JaLoadState::Ready ||
            cur == JaLoadState::Closed) {
            return;
        }
        if (cur == JaLoadState::Failed && !retryFailed) {
            return;
        }
        if (jaWorker_.joinable()) {
            jaWorker_.join();
        }
        if (jaPipeRead_.isValid()) {
            char drainBuf[64];
            while (::read(jaPipeRead_.fd(), drainBuf, sizeof(drainBuf)) > 0) {
            }
        }
        {
            std::lock_guard<std::mutex> lock(jaErrorMutex_);
            jaError_.clear();
        }
        jaDataDir_ = resolve_ja_data_dir();
        jaState_.store(JaLoadState::Loading);
        const std::string dir = jaDataDir_;
        const int writeFd = jaPipeWrite_.isValid() ? jaPipeWrite_.fd() : -1;
        try {
            jaWorker_ = std::thread([this, dir, writeFd]() {
                const auto status = ime_engine_load_japanese(engine_.handle(), dir.c_str());
                if (closed_.load()) {
                    jaState_.store(JaLoadState::Closed);
                    return;
                }
                if (status == IME_OK) {
                    jaState_.store(JaLoadState::Ready);
                } else {
                    char errBuf[512] = {};
                    if (ime_last_error(errBuf, sizeof(errBuf)) > 0) {
                        std::lock_guard<std::mutex> lock(jaErrorMutex_);
                        jaError_ = errBuf;
                    }
                    jaState_.store(JaLoadState::Failed);
                }
                if (writeFd >= 0) {
                    const char byte = 1;
                    (void)::write(writeFd, &byte, 1);
                }
            });
        } catch (...) {
            {
                std::lock_guard<std::mutex> lock(jaErrorMutex_);
                jaError_ = "failed to start Japanese loader thread";
            }
            jaState_.store(JaLoadState::Failed);
            if (writeFd >= 0) {
                const char byte = 1;
                (void)::write(writeFd, &byte, 1);
            }
        }
    }

    void onJapaneseLoadDone() {
        char buf[64];
        while (::read(jaPipeRead_.fd(), buf, sizeof(buf)) > 0) {
        }
        if (jaState_.load() == JaLoadState::Loading) {
            return;
        }
        if (jaWorker_.joinable()) {
            jaWorker_.join();
        }
        if (jaState_.load() == JaLoadState::Closed) {
            return;
        }
        instance_->inputContextManager().foreach([this](InputContext *ic) {
            if (!isActiveOn(ic) || activeLang(ic) != Lang::Ja) {
                return true;
            }
            auto *st = ic->propertyFor(&factory_);
            if (ic->hasFocus()) {
                if (jaState_.load() == JaLoadState::Ready) {
                    ensureJapaneseSession(ic, st);
                }
                updateStatusArea(ic);
                updateUI(ic);
            }
            return true;
        });
    }

    void toggleDirectMode(InputContext *ic, ImeCoreState *state) {
        const Lang lang = activeLang(ic);
        LangSettings &cfg = settingsFor(lang);
        if (!cfg.direct) {
            if (lang == Lang::Ja) {
                if (auto *ja = state->jaSession()) {
                    const auto st = ja->state();
                    if (st.composing) {
                        const auto res = ja->process_key(FcitxKey_Return, false, false);
                        if (res.done && !res.committed.empty()) {
                            ic->commitString(res.committed);
                        }
                    }
                }
            } else {
                auto raw = state->session().commit_raw();
                if (!raw.empty()) {
                    ic->commitString(raw);
                }
            }
        }
        cfg.direct = !cfg.direct;
        if (lang == Lang::Ja) {
            if (auto *ja = state->jaSession()) {
                ja->reset();
            }
            state->jaPassthrough = false;
        } else {
            state->session().reset();
            if (!cfg.direct && textInputFocused(ic, state)) {
                syncContext(ic, state->session());
            }
        }
        updateStatusArea(ic);
        updateUI(ic);
    }

    void initActions() {
        auto &ui = instance_->userInterfaceManager();

        inputModeAction_.setShortText("中");
        inputModeAction_.setLongText("中文模式 — 切换中英文 (Shift / Ctrl+Space)");
        ui.registerAction("sora-input-mode", &inputModeAction_);
        actionConns_.emplace_back(inputModeAction_.connect<SimpleAction::Activated>(
            [this](InputContext *rawIc) {
                auto *ic = resolveActionContext(rawIc);
                if (ic == nullptr || !isActiveOn(ic) || bypass_field(ic)) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->clearPendingShift();
                syncPreferencesIfNeeded(state);
                if (activeLang(ic) == Lang::Ja &&
                    !ensureJapaneseSession(ic, state)) {
                    return;
                }
                toggleDirectMode(ic, state);
            }));

        tradAction_.setShortText("简");
        tradAction_.setLongText("简体中文 — 切换简繁体 (Ctrl+Shift+F)");
        ui.registerAction("sora-trad", &tradAction_);
        actionConns_.emplace_back(tradAction_.connect<SimpleAction::Activated>(
            [this](InputContext *rawIc) {
                auto *ic = resolveActionContext(rawIc);
                if (ic == nullptr || !isActiveOn(ic) || bypass_field(ic) ||
                    activeLang(ic) == Lang::Ja) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->clearPendingShift();
                syncPreferencesIfNeeded(state);
                const auto m = state->session().modes();
                state->session().set_modes(m.full_width, m.ascii_punct, !m.traditional);
                ic->updateProperty(&factory_);
                updateStatusArea(ic);
                if (textInputFocused(ic, state) && !directInput(ic)) {
                    updateUI(ic);
                }
            }));

        punctAction_.setShortText("，。");
        punctAction_.setLongText("中文标点 (，。) — 切换中英文标点 (Ctrl+.)");
        ui.registerAction("sora-punct", &punctAction_);
        actionConns_.emplace_back(punctAction_.connect<SimpleAction::Activated>(
            [this](InputContext *rawIc) {
                auto *ic = resolveActionContext(rawIc);
                if (ic == nullptr || !isActiveOn(ic) || directInput(ic)) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->clearPendingShift();
                syncPreferencesIfNeeded(state);
                const Lang lang = activeLang(ic);
                imecore::Session *sess = sessionFor(lang, state);
                if (sess == nullptr) {
                    return;
                }
                const auto m = sess->modes();
                sess->set_modes(m.full_width, !m.ascii_punct, m.traditional);
                ic->updateProperty(&factory_);
                updateStatusArea(ic);
                if (textInputFocused(ic, state)) {
                    updateUI(ic);
                }
            }));

        widthAction_.setShortText("半");
        widthAction_.setLongText("半角字符 — 切换全半角 (Shift+Space)");
        ui.registerAction("sora-width", &widthAction_);
        actionConns_.emplace_back(widthAction_.connect<SimpleAction::Activated>(
            [this](InputContext *rawIc) {
                auto *ic = resolveActionContext(rawIc);
                if (ic == nullptr || !isActiveOn(ic) || directInput(ic)) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->clearPendingShift();
                syncPreferencesIfNeeded(state);
                const Lang lang = activeLang(ic);
                imecore::Session *sess = sessionFor(lang, state);
                if (sess == nullptr) {
                    return;
                }
                const auto m = sess->modes();
                sess->set_modes(!m.full_width, m.ascii_punct, m.traditional);
                ic->updateProperty(&factory_);
                updateStatusArea(ic);
                if (textInputFocused(ic, state)) {
                    updateUI(ic);
                }
            }));

        sepAction_.setSeparator(true);
        ui.registerAction("sora-sep", &sepAction_);

        setupAction_.setShortText("Sora 首选项…");
        setupAction_.setLongText("打开 Sora 首选项");
        setupAction_.setIcon("fcitx-sora");
        ui.registerAction("sora-setup", &setupAction_);
        actionConns_.emplace_back(setupAction_.connect<SimpleAction::Activated>(
            [](InputContext *) {
                startProcess({resolve_preferences_exec()});
            }));
    }

    void attachStatusActions(InputContext *ic) {
        if (ic == nullptr) {
            return;
        }
        auto &sa = ic->statusArea();
        auto existing = sa.actions(StatusGroup::InputMethod);
        if (std::find(existing.begin(), existing.end(), &inputModeAction_) == existing.end()) {
            sa.addAction(StatusGroup::InputMethod, &inputModeAction_);
            sa.addAction(StatusGroup::InputMethod, &tradAction_);
            sa.addAction(StatusGroup::InputMethod, &punctAction_);
            sa.addAction(StatusGroup::InputMethod, &widthAction_);
            sa.addAction(StatusGroup::InputMethod, &sepAction_);
            sa.addAction(StatusGroup::InputMethod, &setupAction_);
        }
        existing = sa.actions(StatusGroup::InputMethod);
        const bool hasTrad =
            std::find(existing.begin(), existing.end(), &tradAction_) != existing.end();
        if (activeLang(ic) == Lang::Ja && hasTrad) {
            sa.removeAction(&tradAction_);
        } else if (activeLang(ic) == Lang::Zh && !hasTrad) {
            sa.addAction(StatusGroup::InputMethod, &tradAction_);
        }
    }

    void updateStatusArea(InputContext *ic) {
        if (ic == nullptr || !isActiveOn(ic)) {
            return;
        }
        attachStatusActions(ic);
        auto *state = ic->propertyFor(&factory_);
        const Lang lang = activeLang(ic);
        const bool locked = bypass_field(ic);
        const bool direct = directInput(ic);
        const auto m = activeModes(ic, state);

        if (lang == Lang::Ja) {
            inputModeAction_.setShortText(direct ? "英" : "日");
            inputModeAction_.setLongText(
                locked ? "英文モード (現在の入力欄では日本語入力を無効化)"
                       : (direct ? "英文モード — 日本語/英語の切替 (Shift / Ctrl+Space)"
                                 : "日本語モード — 日本語/英語の切替 (Shift / Ctrl+Space)"));

            const bool asciiPunct = m.ascii_punct || direct;
            punctAction_.setShortText(asciiPunct ? ",." : "、。");
            punctAction_.setLongText(
                asciiPunct ? "ASCII 句読点 (,.) — 句読点の切替 (Ctrl+.)"
                           : "日本語句読点 (、。) — 句読点の切替 (Ctrl+.)");

            widthAction_.setShortText(m.full_width ? "全" : "半");
            widthAction_.setLongText(
                m.full_width ? "全角文字 — 全角/半角の切替 (Shift+Space)"
                             : "半角文字 — 全角/半角の切替 (Shift+Space)");

            setupAction_.setShortText("Sora 設定…");
            setupAction_.setLongText("Sora の設定を開く");
        } else {
            inputModeAction_.setShortText(direct ? "英" : "中");
            inputModeAction_.setLongText(
                locked ? "英文模式 (当前输入框禁用中文)"
                       : (direct ? "英文模式 — 切换中英文 (Shift / Ctrl+Space)"
                                 : "中文模式 — 切换中英文 (Shift / Ctrl+Space)"));

            tradAction_.setShortText(m.traditional ? "繁" : "简");
            tradAction_.setLongText(
                m.traditional ? "繁體中文 — 切换简繁体 (Ctrl+Shift+F)"
                              : "简体中文 — 切换简繁体 (Ctrl+Shift+F)");

            const bool asciiPunct = m.ascii_punct || direct;
            punctAction_.setShortText(asciiPunct ? ",." : "，。");
            punctAction_.setLongText(
                asciiPunct ? "英文标点 (,.) — 切换中英文标点 (Ctrl+.)"
                           : "中文标点 (，。) — 切换中英文标点 (Ctrl+.)");

            widthAction_.setShortText(m.full_width ? "全" : "半");
            widthAction_.setLongText(
                m.full_width ? "全角字符 — 切换全半角 (Shift+Space)"
                             : "半角字符 — 切换全半角 (Shift+Space)");

            setupAction_.setShortText("Sora 首选项…");
            setupAction_.setLongText("打开 Sora 首选项");
        }

        inputModeAction_.update(ic);
        if (lang == Lang::Zh) {
            tradAction_.update(ic);
        }
        punctAction_.update(ic);
        widthAction_.update(ic);
        setupAction_.update(ic);
        ic->updateUserInterface(UserInterfaceComponent::StatusArea);
    }

    void initInotify() {
        const std::string dir = preferences_dir_path();
        if (dir.empty()) {
            return;
        }
        std::error_code ec;
        std::filesystem::create_directories(dir, ec);
        if (ec) {
            return;
        }
        int fd = ::inotify_init1(IN_NONBLOCK | IN_CLOEXEC);
        if (fd < 0) {
            return;
        }
        inotifyFd_ = UnixFD::own(fd);
        rewatchPrefDir(dir);
        if (prefWatchWd_ < 0) {
            inotifyFd_.reset();
            return;
        }
        prefIoEvent_ = instance_->eventLoop().addIOEvent(
            inotifyFd_.fd(), IOEventFlag::In,
            [this](EventSourceIO *, int watchFd, IOEventFlags) {
                onInotifyEvent(watchFd);
                return true;
            });
    }

    void rewatchPrefDir(const std::string &dir) {
        if (!inotifyFd_.isValid() || dir.empty()) {
            return;
        }
        if (prefWatchWd_ >= 0) {
            ::inotify_rm_watch(inotifyFd_.fd(), prefWatchWd_);
            prefWatchWd_ = -1;
        }
        std::error_code ec;
        std::filesystem::create_directories(dir, ec);
        prefWatchWd_ = ::inotify_add_watch(
            inotifyFd_.fd(),
            dir.c_str(),
            IN_CLOSE_WRITE | IN_MOVED_TO | IN_MOVED_FROM | IN_CREATE |
                IN_DELETE | IN_MODIFY | IN_DELETE_SELF | IN_MOVE_SELF);
    }

    void onInotifyEvent(int fd) {
        alignas(struct inotify_event) char buf[4096];
        bool prefChanged = false;
        bool customDictChanged = false;
        bool dirGone = false;
        while (true) {
            const ssize_t n = ::read(fd, buf, sizeof(buf));
            if (n <= 0) {
                break;
            }
            std::size_t off = 0;
            while (off < static_cast<std::size_t>(n)) {
                const auto *ev = reinterpret_cast<const struct inotify_event *>(buf + off);
                off += sizeof(struct inotify_event) + ev->len;
                if (ev->wd != prefWatchWd_) {
                    continue;
                }
                if ((ev->mask & IN_IGNORED) != 0) {
                    prefWatchWd_ = -1;
                    dirGone = true;
                    continue;
                }
                if ((ev->mask & (IN_DELETE_SELF | IN_MOVE_SELF)) != 0) {
                    dirGone = true;
                }
                if (ev->len > 0) {
                    if (std::strcmp(ev->name, kPrefFileName) == 0) {
                        prefChanged = true;
                    } else if (std::strcmp(ev->name, kCustomDictFileName) == 0) {
                        customDictChanged = true;
                    }
                }
            }
        }
        if (dirGone) {
            if (const std::string dir = preferences_dir_path(); !dir.empty()) {
                rewatchPrefDir(dir);
            }
            prefChanged = true;
            customDictChanged = true;
        }
        if (customDictChanged) {
            reloadCustomDictFromDisk();
        }
        if (prefChanged) {
            reloadAllContextsPreferences();
        }
    }

    void initEventWatchers() {
        eventWatchers_.emplace_back(instance_->watchEvent(
            EventType::InputContextFocusIn, EventWatcherPhase::Default,
            [this](Event &ev) {
                auto *ic = static_cast<InputContextEvent &>(ev).inputContext();
                if (ic == nullptr || ic->frontendName() == "dummy") {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                if (state->explicitlyBlurred) {
                    state->awaitingFocusTurn = true;
                    auto ref = ic->watch();
                    state->focusDefer = instance_->eventLoop().addDeferEvent(
                        [this, ref](EventSource *) {
                            if (auto *ctx = ref.get()) {
                                acceptVerifiedFocus(ctx);
                            }
                            return false;
                        });
                    return;
                }
                if (isActiveOn(ic)) {
                    if (activeLang(ic) == Lang::Ja) {
                        if (jaState_.load() == JaLoadState::Unloaded) {
                            startJapaneseLoadIfNeeded(false);
                        }
                        if (jaState_.load() == JaLoadState::Ready) {
                            ensureJapaneseSession(ic, state);
                            if (auto *ja = state->jaSession()) {
                                ja->set_private(incognito_field(ic));
                            }
                        }
                    }
                    attachStatusActions(ic);
                    updateStatusArea(ic);
                    if (activeLang(ic) == Lang::Ja) {
                        updateUI(ic);
                    }
                }
            }));

        eventWatchers_.emplace_back(instance_->watchEvent(
            EventType::InputContextFocusOut, EventWatcherPhase::Default,
            [this](Event &ev) {
                auto *ic = static_cast<InputContextEvent &>(ev).inputContext();
                if (ic == nullptr || ic->frontendName() == "dummy") {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->focusDefer.reset();
                state->awaitingFocusTurn = false;
                state->explicitlyBlurred = true;
                resetContextSessions(state);
                if (isActiveOn(ic)) {
                    updateUI(ic);
                }
            }));

        eventWatchers_.emplace_back(instance_->watchEvent(
            EventType::InputContextSurroundingTextUpdated, EventWatcherPhase::Default,
            [this](Event &ev) {
                auto *ic = static_cast<InputContextEvent &>(ev).inputContext();
                if (ic == nullptr || ic->frontendName() == "dummy") {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                if (ic->surroundingText().isValid() &&
                    ic->surroundingText().cursor() != ic->surroundingText().anchor()) {
                    // Shift+Click mouse selection must not trigger a Shift-tap mode switch.
                    state->clearPendingShift();
                }
                if (state->awaitingFocusTurn) {
                    acceptVerifiedFocus(ic);
                    return;
                }
                if (!isActiveOn(ic)) {
                    return;
                }
                if (directInput(ic)) {
                    resetActiveSession(ic, state);
                    updateUI(ic);
                    return;
                }
                if (textInputFocused(ic, state)) {
                    if (activeLang(ic) != Lang::Zh) {
                        updateUI(ic);
                        return;
                    }
                    const auto st = state->session().state();
                    const bool activelyEditing = st.composing && !st.associating;
                    if (!activelyEditing) {
                        syncContext(ic, state->session());
                        updateUI(ic);
                    }
                }
            }));

        eventWatchers_.emplace_back(instance_->watchEvent(
            EventType::InputContextCursorRectChanged, EventWatcherPhase::Default,
            [this](Event &ev) {
                auto *ic = static_cast<InputContextEvent &>(ev).inputContext();
                if (ic == nullptr || !has_valid_cursor_rect(ic)) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                if (state->awaitingFocusTurn) {
                    acceptVerifiedFocus(ic);
                    return;
                }
                if (isActiveOn(ic) && ic->frontendName() == "xim" &&
                    textInputFocused(ic, state) && !directInput(ic)) {
                    if (activeLang(ic) != Lang::Zh) {
                        updateUI(ic);
                        return;
                    }
                    const auto st = state->session().state();
                    if (!st.composing) {
                        syncContext(ic, state->session());
                        updateUI(ic);
                    }
                }
            }));

        eventWatchers_.emplace_back(instance_->watchEvent(
            EventType::InputContextCapabilityChanged, EventWatcherPhase::Default,
            [this](Event &ev) {
                auto *ic = static_cast<InputContextEvent &>(ev).inputContext();
                if (!isActiveOn(ic)) {
                    return;
                }
                auto *state = ic->propertyFor(&factory_);
                state->clearPendingShift();
                const Lang lang = activeLang(ic);
                imecore::Session *sess = sessionFor(lang, state);
                if (sess != nullptr) {
                    sess->set_private(incognito_field(ic));
                }
                if (directInput(ic)) {
                    state->jaPassthrough = false;
                    if (sess != nullptr) {
                        sess->reset();
                    }
                } else if (textInputFocused(ic, state) && lang == Lang::Zh &&
                           sess != nullptr) {
                    syncContext(ic, state->session());
                }
                updateStatusArea(ic);
                updateUI(ic);
            }));
    }

    void acceptVerifiedFocus(InputContext *ic) {
        auto *state = ic->propertyFor(&factory_);
        state->focusDefer.reset();
        state->awaitingFocusTurn = false;
        state->explicitlyBlurred = false;
        if (!isActiveOn(ic) || !ic->hasFocus()) {
            return;
        }
        syncPreferencesIfNeeded(state);
        const Lang lang = activeLang(ic);
        if (lang == Lang::Ja) {
            if (jaState_.load() == JaLoadState::Unloaded) {
                startJapaneseLoadIfNeeded(false);
            }
            if (jaState_.load() == JaLoadState::Ready) {
                ensureJapaneseSession(ic, state);
            }
            if (auto *ja = state->jaSession()) {
                ja->set_private(incognito_field(ic));
            }
            attachStatusActions(ic);
            if (directInput(ic) || !textInputFocused(ic, state)) {
                if (auto *ja = state->jaSession()) {
                    ja->reset();
                }
                state->jaPassthrough = false;
            }
            updateStatusArea(ic);
            updateUI(ic);
            return;
        }
        state->session().set_private(incognito_field(ic));
        attachStatusActions(ic);
        if (directInput(ic) || !textInputFocused(ic, state)) {
            state->session().reset();
        } else {
            syncContext(ic, state->session());
        }
        updateStatusArea(ic);
        updateUI(ic);
    }

    void syncContext(InputContext *ic, imecore::Session &sess) const {
        if (const auto prev = preceding_text(ic); prev.has_value()) {
            sess.set_context(ic->program(), *prev);
        } else {
            sess.set_app_id(ic->program());
        }
    }

    void applyLoadedOptions(Lang lang, const ime_desktop_options_t &next) {
        LangSettings &cfg = settingsFor(lang);
        if (!cfg.loaded || next.english != cfg.options.english ||
            (!next.shift_switch && !next.ctrl_space_switch)) {
            cfg.direct = next.english != 0;
        }
        cfg.options = next;
        cfg.loaded = true;
    }

    bool loadPreferencesForSession(Lang lang, imecore::Session &sess) {
        ime_desktop_options_t next{};
        if (ime_session_load_preferences(sess.handle(), &next) == IME_OK) {
            applyLoadedOptions(lang, next);
            return true;
        }
        return false;
    }

    bool loadPreferencesForState(ImeCoreState *state) {
        if (state == nullptr) {
            return false;
        }
        bool any = loadPreferencesForSession(Lang::Zh, state->session());
        if (auto *ja = state->jaSession()) {
            if (loadPreferencesForSession(Lang::Ja, *ja)) {
                any = true;
            }
        }
        return any;
    }

    void refreshComposingSessionIfNeeded(InputContext *ic, ImeCoreState *st) {
        if (activeLang(ic) != Lang::Zh || !isActiveOn(ic) || !ic->hasFocus() ||
            directInput(ic) || !textInputFocused(ic, st)) {
            return;
        }
        const auto cur = st->session().state();
        if (cur.composing && !cur.associating && cur.committed_prefix.empty() && !cur.raw_keys.empty()) {
            try {
                st->session().set_input(cur.raw_keys);
            } catch (...) {
            }
        }
    }

    void reloadCustomDictFromDisk() {
        customDictStamp_ = read_custom_dict_stamp();
        try {
            engine_.reload_custom_dict();
        } catch (...) {
            return;
        }
        instance_->inputContextManager().foreach([this](InputContext *ic) {
            if (isActiveOn(ic) && ic->hasFocus()) {
                auto *st = ic->propertyFor(&factory_);
                refreshComposingSessionIfNeeded(ic, st);
                updateUI(ic);
            }
            return true;
        });
    }

    void reloadPreferencesFromDisk(ImeCoreState *state) {
        if (loadPreferencesForState(state)) {
            state->prefGen = prefGen_;
        }
    }

    void reloadAllContextsPreferences() {
        prefStamp_ = read_pref_stamp();
        ++prefGen_;
        bool loadedZh = false;
        instance_->inputContextManager().foreach([this, &loadedZh](InputContext *ic) {
            auto *st = ic->propertyFor(&factory_);
            if (loadPreferencesForSession(Lang::Zh, st->session())) {
                loadedZh = true;
            }
            if (auto *ja = st->jaSession()) {
                loadPreferencesForSession(Lang::Ja, *ja);
            }
            st->prefGen = prefGen_;
            if (isActiveOn(ic)) {
                if (activeLang(ic) == Lang::Ja) {
                    if (directInput(ic)) {
                        st->jaPassthrough = false;
                        if (jaState_.load() == JaLoadState::Ready) {
                            if (auto *ja = st->jaSession()) {
                                ja->reset();
                            }
                        }
                    }
                } else if (directInput(ic)) {
                    st->session().reset();
                } else {
                    refreshComposingSessionIfNeeded(ic, st);
                }
                if (ic->hasFocus()) {
                    updateStatusArea(ic);
                    updateUI(ic);
                }
            }
            return true;
        });
        if (!loadedZh) {
            if (auto *dummy = instance_->inputContextManager().dummyInputContext()) {
                reloadPreferencesFromDisk(dummy->propertyFor(&factory_));
            }
        }
    }

    void syncPreferencesIfNeeded(ImeCoreState *state) {
        if (inotifyFd_.isValid() && prefWatchWd_ < 0) {
            if (const std::string dir = preferences_dir_path(); !dir.empty()) {
                rewatchPrefDir(dir);
            }
        }
        if (!prefIoEvent_ || prefWatchWd_ < 0) {
            const PrefStamp curCustom = read_custom_dict_stamp();
            if (!(curCustom == customDictStamp_)) {
                reloadCustomDictFromDisk();
            }
            const PrefStamp cur = read_pref_stamp();
            if (!(cur == prefStamp_)) {
                prefStamp_ = cur;
                reloadAllContextsPreferences();
                return;
            }
        }
        if (state->prefGen != prefGen_) {
            if (loadPreferencesForState(state)) {
                state->prefGen = prefGen_;
            }
        }
    }

    void updateUI(InputContext *ic) {
        auto &panel = ic->inputPanel();
        panel.reset();
        auto *state = ic->propertyFor(&factory_);
        if (!textInputFocused(ic, state)) {
            ic->updatePreedit();
            ic->updateUserInterface(UserInterfaceComponent::InputPanel);
            return;
        }
        if (activeLang(ic) == Lang::Ja) {
            if (bypass_field(ic)) {
                ic->updatePreedit();
                ic->updateUserInterface(UserInterfaceComponent::InputPanel);
                return;
            }
            if (jaState_.load() == JaLoadState::Unloaded) {
                startJapaneseLoadIfNeeded(false);
            }
            if (jaState_.load() != JaLoadState::Ready) {
                panel.setAuxUp(Text(jaStatusHint()));
                ic->updatePreedit();
                ic->updateUserInterface(UserInterfaceComponent::InputPanel);
                return;
            }
            if (!ensureJapaneseSession(ic, state)) {
                panel.setAuxUp(Text(jaStatusHint()));
                ic->updatePreedit();
                ic->updateUserInterface(UserInterfaceComponent::InputPanel);
                return;
            }
            if (settingsFor(Lang::Ja).direct) {
                ic->updatePreedit();
                ic->updateUserInterface(UserInterfaceComponent::InputPanel);
                return;
            }
            auto *ja = state->jaSession();
            ja->set_private(incognito_field(ic));
            const auto page = ja->ja_page(false);
            const auto &jst = page.state;
            if (jst.composing) {
                const std::string preeditStr = jst.preedit;
                if (ic->capabilityFlags().test(CapabilityFlag::Preedit)) {
                    Text clientPreedit;
                    if (!preeditStr.empty()) {
                        clientPreedit.append(
                            preeditStr,
                            TextFormatFlags{TextFormatFlag::Underline,
                                            TextFormatFlag::DontCommit});
                    }
                    clientPreedit.setCursor(std::clamp<int>(
                        jst.cursor_bytes, 0, static_cast<int>(preeditStr.size())));
                    panel.setClientPreedit(clientPreedit);
                } else if (!preeditStr.empty()) {
                    Text preedit(preeditStr, TextFormatFlag::Underline);
                    preedit.setCursor(std::clamp<int>(
                        jst.cursor_bytes, 0, static_cast<int>(preeditStr.size())));
                    panel.setPreedit(preedit);
                }

                if (!page.aux_hint.empty()) {
                    std::string hint = page.aux_hint;
                    if (jst.total_pages > 1) {
                        hint += "  " + std::to_string(jst.page + 1) + "/" +
                                std::to_string(jst.total_pages);
                    }
                    panel.setAuxUp(Text(hint));
                } else if (jst.total_pages > 1) {
                    panel.setAuxUp(Text(std::to_string(jst.page + 1) + "/" +
                                        std::to_string(jst.total_pages)));
                }
                if (!jst.candidates.empty()) {
                    std::vector<std::string> readings;
                    readings.reserve(jst.candidates.size());
                    for (std::size_t i = 0; i < jst.candidates.size(); ++i) {
                        if (i < page.details.size()) {
                            readings.push_back(page.details[i].reading);
                        } else {
                            readings.emplace_back();
                        }
                    }
                    panel.setCandidateList(std::make_unique<ImeCoreCandidateList>(
                        this, ic, *ja, jst, settingsFor(Lang::Ja).options.vertical != 0,
                        false, true, page.generation, std::move(readings)));
                }
            }
            ic->updatePreedit();
            ic->updateUserInterface(UserInterfaceComponent::InputPanel);
            return;
        }
        if (directInput(ic)) {
            ic->updatePreedit();
            ic->updateUserInterface(UserInterfaceComponent::InputPanel);
            return;
        }
        const auto &session = state->session();
        const auto st = session.state();
        if (st.composing) {
            const std::string preeditStr = st.associating ? std::string() : st.preedit;
            if (ic->capabilityFlags().test(CapabilityFlag::Preedit)) {
                Text clientPreedit;
                if (!preeditStr.empty()) {
                    clientPreedit.append(
                        preeditStr,
                        TextFormatFlags{TextFormatFlag::Underline, TextFormatFlag::DontCommit});
                }
                clientPreedit.setCursor(std::clamp<int>(
                    st.cursor_bytes, 0, static_cast<int>(preeditStr.size())));
                panel.setClientPreedit(clientPreedit);
            } else if (!preeditStr.empty()) {
                Text preedit(preeditStr, TextFormatFlag::Underline);
                preedit.setCursor(std::clamp<int>(
                    st.cursor_bytes, 0, static_cast<int>(preeditStr.size())));
                panel.setPreedit(preedit);
            }

            const std::string auxHint = !st.associating ? session.aux_hint() : std::string();
            if (!auxHint.empty()) {
                std::string hint = auxHint;
                if (st.total_pages > 1) {
                    hint += "  " + std::to_string(st.page + 1) + "/" + std::to_string(st.total_pages);
                }
                panel.setAuxUp(Text(hint));
            } else if (st.total_pages > 1 || st.associating) {
                panel.setAuxUp(Text((st.associating ? "联想 " : "") +
                                    std::to_string(st.page + 1) + "/" + std::to_string(st.total_pages)));
            }
            if (!st.candidates.empty()) {
                panel.setCandidateList(std::make_unique<ImeCoreCandidateList>(
                    this, ic, session, st, settingsFor(Lang::Zh).options.vertical != 0,
                    settingsFor(Lang::Zh).options.show_pinyin != 0));
            }
        }
        ic->updatePreedit();
        ic->updateUserInterface(UserInterfaceComponent::InputPanel);
    }

    Instance *instance_;
    imecore::Engine engine_;
    FactoryFor<ImeCoreState> factory_;
    std::string jaDataDir_;
    mutable ImeCoreAddonConfig config_;

    SimpleAction inputModeAction_;
    SimpleAction tradAction_;
    SimpleAction punctAction_;
    SimpleAction widthAction_;
    SimpleAction sepAction_;
    SimpleAction setupAction_;
    std::vector<ScopedConnection> actionConns_;

    UnixFD inotifyFd_;
    int prefWatchWd_ = -1;
    std::unique_ptr<EventSourceIO> prefIoEvent_;
    std::vector<std::unique_ptr<HandlerTableEntry<EventHandler>>> eventWatchers_;

    LangSettings zhSettings_;
    LangSettings jaSettings_;
    std::atomic<JaLoadState> jaState_{JaLoadState::Unloaded};
    std::atomic<bool> closed_{false};
    std::thread jaWorker_;
    std::mutex jaErrorMutex_;
    std::string jaError_;
    UnixFD jaPipeRead_;
    UnixFD jaPipeWrite_;
    std::unique_ptr<EventSourceIO> jaLoadEvent_;
    PrefStamp prefStamp_{};
    PrefStamp customDictStamp_{};
    uint64_t prefGen_ = 1;
};

void ImeCoreCandidateWord::select(InputContext *ic) const {
    engine_->selectCandidateOnPage(ic, pageIdx_, lang_, generation_);
}

void ImeCoreCandidateList::prev() {
    if (auto *ic = ic_.get()) {
        engine_->pageCandidates(ic, /*next=*/false, -1,
                                japanese_ ? Lang::Ja : Lang::Zh, generation_);
    }
}

void ImeCoreCandidateList::next() {
    if (auto *ic = ic_.get()) {
        engine_->pageCandidates(ic, /*next=*/true, -1,
                                japanese_ ? Lang::Ja : Lang::Zh, generation_);
    }
}

void ImeCoreCandidateList::setPage(int page) {
    if (auto *ic = ic_.get()) {
        engine_->pageCandidates(ic, /*next=*/false, page,
                                japanese_ ? Lang::Ja : Lang::Zh, generation_);
    }
}

void ImeCoreCandidateList::prevCandidate() {
    if (auto *ic = ic_.get()) {
        engine_->moveCandidateCursor(ic, /*prev=*/true,
                                     japanese_ ? Lang::Ja : Lang::Zh, generation_);
    }
}

void ImeCoreCandidateList::nextCandidate() {
    if (auto *ic = ic_.get()) {
        engine_->moveCandidateCursor(ic, /*prev=*/false,
                                     japanese_ ? Lang::Ja : Lang::Zh, generation_);
    }
}

class ImeCoreAddonFactory : public AddonFactory {
public:
    AddonInstance *create(AddonManager *manager) override {
        return new ImeCoreEngine(manager->instance());
    }
};

} // namespace

} // namespace fcitx

FCITX_ADDON_FACTORY(fcitx::ImeCoreAddonFactory)
