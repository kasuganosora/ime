#include <fcitx/addonfactory.h>
#include <fcitx/addoninstance.h>
#include <fcitx/addonmanager.h>
#include <fcitx/candidatelist.h>
#include <fcitx/inputcontext.h>
#include <fcitx/inputcontextproperty.h>
#include <fcitx/inputmethodengine.h>
#include <fcitx/inputpanel.h>
#include <fcitx/instance.h>
#include <fcitx-utils/key.h>

#include <cstdlib>
#include <filesystem>
#include <memory>
#include <string>
#include <vector>

#include "imecore_wrapper.hpp"
#include "../user_dictionary.h"

namespace fcitx {

namespace {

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

std::string preceding_text(InputContext *ic) {
    if (ic == nullptr || !ic->capabilityFlags().test(CapabilityFlag::SurroundingText)) {
        return {};
    }
    const auto &surrounding = ic->surroundingText();
    const auto &text = surrounding.text();
    const auto cursor = surrounding.cursor();
    if (cursor == 0 || text.empty()) {
        return {};
    }
    std::size_t start = cursor;
    int chars = 0;
    while (start > 0 && chars < 32) {
        --start;
        while (start > 0 && (static_cast<unsigned char>(text[start]) & 0xC0) == 0x80) {
            --start;
        }
        ++chars;
    }
    return text.substr(start, cursor - start);
}

class ImeCoreEngine;

class ImeCoreCandidateWord : public CandidateWord {
public:
    ImeCoreCandidateWord(ImeCoreEngine *engine, int32_t pageIdx, Text text)
        : CandidateWord(std::move(text)), engine_(engine), pageIdx_(pageIdx) {}

    void select(InputContext *ic) const override;

private:
    ImeCoreEngine *engine_;
    int32_t pageIdx_;
};

class ImeCoreState : public InputContextProperty {
public:
    explicit ImeCoreState(imecore::Engine &eng) : session_(eng.new_session()) {}

    imecore::Session &session() { return session_; }
    KeySym pendingShift = FcitxKey_None;

private:
    imecore::Session session_;
};

bool password_field(InputContext *ic) {
    if (ic == nullptr) {
        return false;
    }
    const auto flags = ic->capabilityFlags();
    return flags.testAny(CapabilityFlag::PasswordOrSensitive) ||
           flags.test(CapabilityFlag::Disable);
}

bool text_input_focused(InputContext *ic) {
    if (ic == nullptr || !ic->hasFocus() || ic->frontendName() == "dummy") {
        return false;
    }
    // XIM focuses the context on the first key, including games that never
    // entered a text field. A real XIM field reports a cursor rectangle.
    if (ic->frontendName() == "xim") {
        const auto &rect = ic->cursorRect();
        if (rect.left() == 0 && rect.top() == 0 && rect.right() == 0 &&
            rect.bottom() == 0) {
            return false;
        }
    }
    return true;
}

class ImeCoreEngine : public InputMethodEngineV2 {
public:
    explicit ImeCoreEngine(Instance *instance)
        : instance_(instance),
          engine_(imecore::Config::defaults()),
          factory_([this](InputContext &) { return new ImeCoreState(engine_); }) {
        const std::string dataDir = default_data_dir();
        engine_.load_data_dir(dataDir);
        open_desktop_user_dictionary(engine_.handle(), default_user_dict_path().c_str());
        instance_->inputContextManager().registerProperty("imecoreState", &factory_);
    }

    void activate(const InputMethodEntry &, InputContextEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        ime_desktop_options_t next{};
        if (ime_session_load_preferences(state->session().handle(), &next) == IME_OK) {
            if (next.english != options_.english || (!next.shift_switch && !next.ctrl_space_switch)) {
                direct_ = next.english;
            }
            options_ = next;
        }
        if (!text_input_focused(ic) || directInput(ic)) {
            state->session().reset();
            updateUI(ic);
            return;
        }
        state->session().set_context(ic->program(), preceding_text(ic));
        updateUI(ic);
    }

    void deactivate(const InputMethodEntry &entry, InputContextEvent &event) override {
        reset(entry, event);
    }

    void reset(const InputMethodEntry &, InputContextEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        state->pendingShift = FcitxKey_None;
        state->session().reset();
        updateUI(ic);
    }

    void selectCandidateOnPage(InputContext *ic, int32_t pageIdx) {
        auto &sess = ic->propertyFor(&factory_)->session();
        const auto res = sess.select_on_page(pageIdx);
        if (res.done && !res.committed.empty()) {
            ic->commitString(res.committed);
            sess.set_context(ic->program(), preceding_text(ic));
        }
        updateUI(ic);
    }

    void keyEvent(const InputMethodEntry &, KeyEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
        auto &sess = state->session();
        const auto key = event.key();
        const bool tap = event.isRelease() && state->pendingShift != FcitxKey_None &&
                         key.sym() == state->pendingShift;
        state->pendingShift = FcitxKey_None;
        if (!text_input_focused(ic) || password_field(ic)) {
            if (sess.state().composing) {
                sess.reset();
                updateUI(ic);
            }
            return;
        }
        const auto mods = key.states();
        if (mods.testAny(KeyStates(KeyState::Alt) | KeyState::Super | KeyState::Super2 |
                         KeyState::Meta | KeyState::Hyper) || (event.isRelease() && !tap)) {
            return;
        }
        const bool ctrl = mods.test(KeyState::Ctrl);
        const bool shift = mods.test(KeyState::Shift);
        if (!event.isRelease() && (key.sym() == FcitxKey_Shift_L || key.sym() == FcitxKey_Shift_R)) {
            if (!ctrl && !shift) {
                state->pendingShift = key.sym();
            }
            return;
        }
        if ((options_.shift_switch && tap && !ctrl) ||
            (options_.ctrl_space_switch && key.check(FcitxKey_space, KeyState::Ctrl))) {
            if (!direct_) {
                auto raw = sess.commit_raw();
                if (!raw.empty()) {
                    ic->commitString(raw);
                }
            }
            direct_ = !direct_;
            sess.reset();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (direct_ || (ctrl && key.sym() != FcitxKey_period && key.sym() != FcitxKey_Up &&
                        key.sym() != FcitxKey_Down && key.sym() != FcitxKey_Delete)) {
            return;
        }
        sess.set_context(ic->program(), preceding_text(ic));
        const auto res = sess.process_key(key.sym(), shift, ctrl);
        if (res.done && !res.committed.empty()) {
            ic->commitString(res.committed);
        }
        updateUI(ic);
        if (res.handled) {
            event.filterAndAccept();
        }
    }

private:
    bool directInput(InputContext *ic) const {
        return direct_ || password_field(ic);
    }

    void updateUI(InputContext *ic) {
        auto &panel = ic->inputPanel();
        panel.reset();
        if (directInput(ic)) {
            ic->updatePreedit();
            ic->updateUserInterface(UserInterfaceComponent::InputPanel);
            return;
        }
        const auto &session = ic->propertyFor(&factory_)->session();
        const auto st = session.state();
        if (st.composing) {
            Text preedit(st.associating ? "" : st.preedit);
            preedit.setCursor(st.cursor_bytes);
            if (ic->capabilityFlags().test(CapabilityFlag::Preedit)) {
                panel.setClientPreedit(preedit);
            } else {
                panel.setPreedit(preedit);
            }

            if (st.total_pages > 1 || st.associating) {
                panel.setAuxDown(Text((st.associating ? "联想 " : "") +
                                     std::to_string(st.page + 1) + "/" + std::to_string(st.total_pages)));
            }
            auto candList = std::make_unique<CommonCandidateList>();
            candList->setPageSize(st.page_size);
            candList->setLayoutHint(options_.vertical ? CandidateLayoutHint::Vertical : CandidateLayoutHint::Horizontal);
            for (std::size_t i = 0; i < st.candidates.size(); ++i) {
                const bool pinned = !st.associating && ime_session_candidate_pinned(session.handle(), i);
                auto label = st.candidates[i].word + (pinned ? " ★" : "");
                if (options_.show_pinyin && !st.candidates[i].pinyin.empty()) {
                    label += "  " + st.candidates[i].pinyin;
                }
                candList->append<ImeCoreCandidateWord>(this, static_cast<int32_t>(i), Text(label));
            }
            if (!st.candidates.empty()) {
                candList->setGlobalCursorIndex(st.highlighted);
            }
            panel.setCandidateList(std::move(candList));
        }
        ic->updatePreedit();
        ic->updateUserInterface(UserInterfaceComponent::InputPanel);
    }

    Instance *instance_;
    imecore::Engine engine_;
    FactoryFor<ImeCoreState> factory_;
    ime_desktop_options_t options_{0, 0, 0, 1, 1};
    bool direct_ = false;
};

void ImeCoreCandidateWord::select(InputContext *ic) const {
    engine_->selectCandidateOnPage(ic, pageIdx_);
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
