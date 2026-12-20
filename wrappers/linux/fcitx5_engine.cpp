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
        userDictPath_ = default_user_dict_path();
        engine_.load_data_dir(dataDir);
        if (!userDictPath_.empty()) {
            try {
                engine_.load_user_dict(userDictPath_);
            } catch (...) {
            }
        }
        instance_->inputContextManager().registerProperty("imecoreState", &factory_);
    }

    ~ImeCoreEngine() override {
        if (!userDictPath_.empty()) {
            try {
                engine_.save_user_dict(userDictPath_);
            } catch (...) {
            }
        }
    }

    void activate(const InputMethodEntry &, InputContextEvent &event) override {
        auto *ic = event.inputContext();
        auto *state = ic->propertyFor(&factory_);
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
        ic->propertyFor(&factory_)->session().reset();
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
        if (event.isRelease()) {
            return;
        }
        auto *ic = event.inputContext();
        auto &sess = ic->propertyFor(&factory_)->session();
        if (!text_input_focused(ic)) {
            if (sess.state().composing) {
                sess.reset();
                updateUI(ic);
            }
            return;
        }
        const auto key = event.key();
        if (key.check(FcitxKey_space, KeyState::Ctrl)) {
            direct_ = !direct_;
            sess.reset();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (directInput(ic)) {
            if (sess.state().composing) {
                sess.reset();
                updateUI(ic);
            }
            return;
        }
        sess.set_context(ic->program(), preceding_text(ic));
        const auto st = sess.state();

        if (key.check(FcitxKey_BackSpace)) {
            if (!st.composing) {
                return;
            }
            sess.backspace();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (key.check(FcitxKey_Escape)) {
            if (!st.composing) {
                return;
            }
            sess.reset();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (key.check(FcitxKey_Return)) {
            if (!st.composing) {
                return;
            }
            const std::string raw = sess.commit_raw();
            if (!raw.empty()) {
                ic->commitString(raw);
            }
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (key.check(FcitxKey_space)) {
            if (!st.composing) {
                return;
            }
            selectCandidateOnPage(ic, 0);
            event.filterAndAccept();
            return;
        }
        if (st.composing && (key.check(FcitxKey_minus) || key.check(FcitxKey_Page_Up))) {
            sess.page_prev();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }
        if (st.composing && (key.check(FcitxKey_equal) || key.check(FcitxKey_Page_Down))) {
            sess.page_next();
            updateUI(ic);
            event.filterAndAccept();
            return;
        }

        if (st.composing && key.states() == KeyState::NoState &&
            key.sym() >= FcitxKey_1 && key.sym() <= FcitxKey_9) {
            const int32_t idx = static_cast<int32_t>(key.sym() - FcitxKey_1);
            const auto res = sess.select_on_page(idx);
            if (res.handled) {
                if (res.done && !res.committed.empty()) {
                    ic->commitString(res.committed);
                    sess.set_context(ic->program(), preceding_text(ic));
                }
                updateUI(ic);
                event.filterAndAccept();
                return;
            }
        }

        if (key.states() == KeyState::NoState &&
            ((key.sym() >= FcitxKey_a && key.sym() <= FcitxKey_z) || key.sym() == FcitxKey_apostrophe)) {
            if (sess.push_key(static_cast<char>(key.sym()))) {
                updateUI(ic);
                event.filterAndAccept();
            }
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
        const auto st = ic->propertyFor(&factory_)->session().state();
        if (st.composing) {
            Text preedit(st.associating ? "" : st.preedit);
            preedit.setCursor(static_cast<int>(st.associating ? 0 : st.preedit.size()));
            if (ic->capabilityFlags().test(CapabilityFlag::Preedit)) {
                panel.setClientPreedit(preedit);
            } else {
                panel.setPreedit(preedit);
            }

            auto candList = std::make_unique<CommonCandidateList>();
            candList->setPageSize(st.page_size);
            candList->setLayoutHint(CandidateLayoutHint::Horizontal);
            for (std::size_t i = 0; i < st.candidates.size(); ++i) {
                candList->append<ImeCoreCandidateWord>(
                    this, static_cast<int32_t>(i), Text(st.candidates[i].word));
            }
            if (!st.candidates.empty()) {
                candList->setGlobalCursorIndex(0);
            }
            panel.setCandidateList(std::move(candList));
        }
        ic->updatePreedit();
        ic->updateUserInterface(UserInterfaceComponent::InputPanel);
    }

    Instance *instance_;
    imecore::Engine engine_;
    std::string userDictPath_;
    FactoryFor<ImeCoreState> factory_;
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
