#ifdef _WIN32

#include <windows.h>
#include <msctf.h>
#include <atomic>
#include <memory>
#include <string>

#include "imecore_wrapper.hpp"

namespace {

std::wstring utf8_to_wide(const std::string &utf8) {
    if (utf8.empty()) {
        return {};
    }
    const int n = MultiByteToWideChar(CP_UTF8, 0, utf8.data(), static_cast<int>(utf8.size()), nullptr, 0);
    if (n <= 0) {
        return {};
    }
    std::wstring out(static_cast<std::size_t>(n), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, utf8.data(), static_cast<int>(utf8.size()), &out[0], n);
    return out;
}

std::string wide_to_utf8(const std::wstring &wide) {
    if (wide.empty()) {
        return {};
    }
    const int n = WideCharToMultiByte(CP_UTF8, 0, wide.data(), static_cast<int>(wide.size()), nullptr, 0, nullptr, nullptr);
    if (n <= 0) {
        return {};
    }
    std::string out(static_cast<std::size_t>(n), '\0');
    WideCharToMultiByte(CP_UTF8, 0, wide.data(), static_cast<int>(wide.size()), &out[0], n, nullptr, nullptr);
    return out;
}

std::wstring tail_chars(const std::wstring &text, std::size_t maxChars) {
    if (text.size() <= maxChars) {
        return text;
    }
    return text.substr(text.size() - maxChars);
}

class ImeCoreTextService final
    : public ITfTextInputProcessorEx,
      public ITfKeyEventSink,
      public ITfCompositionSink {
public:
    ImeCoreTextService() : engine_(imecore::Config::defaults()), session_(engine_.new_session()) {}

    // IUnknown
    STDMETHODIMP QueryInterface(REFIID riid, void **ppvObj) override {
        if (ppvObj == nullptr) {
            return E_INVALIDARG;
        }
        *ppvObj = nullptr;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, IID_ITfTextInputProcessor) ||
            IsEqualIID(riid, IID_ITfTextInputProcessorEx)) {
            *ppvObj = static_cast<ITfTextInputProcessorEx *>(this);
        } else if (IsEqualIID(riid, IID_ITfKeyEventSink)) {
            *ppvObj = static_cast<ITfKeyEventSink *>(this);
        } else if (IsEqualIID(riid, IID_ITfCompositionSink)) {
            *ppvObj = static_cast<ITfCompositionSink *>(this);
        } else {
            return E_NOINTERFACE;
        }
        AddRef();
        return S_OK;
    }

    STDMETHODIMP_(ULONG) AddRef() override { return ++refCount_; }
    STDMETHODIMP_(ULONG) Release() override {
        const ULONG n = --refCount_;
        if (n == 0) {
            delete this;
        }
        return n;
    }

    // ITfTextInputProcessor / ITfTextInputProcessorEx
    STDMETHODIMP Activate(ITfThreadMgr *pThreadMgr, TfClientId tfClientId) override {
        return ActivateEx(pThreadMgr, tfClientId, 0);
    }

    STDMETHODIMP ActivateEx(ITfThreadMgr *pThreadMgr, TfClientId tfClientId, DWORD) override {
        threadMgr_ = pThreadMgr;
        if (threadMgr_ != nullptr) {
            threadMgr_->AddRef();
        }
        clientId_ = tfClientId;

        ITfKeystrokeMgr *keyMgr = nullptr;
        if (threadMgr_ != nullptr &&
            SUCCEEDED(threadMgr_->QueryInterface(IID_ITfKeystrokeMgr, reinterpret_cast<void **>(&keyMgr)))) {
            keyMgr->AdviseKeyEventSink(clientId_, static_cast<ITfKeyEventSink *>(this), TRUE);
            keyMgr->Release();
        }
        return S_OK;
    }

    STDMETHODIMP Deactivate() override {
        if (threadMgr_ != nullptr) {
            ITfKeystrokeMgr *keyMgr = nullptr;
            if (SUCCEEDED(threadMgr_->QueryInterface(IID_ITfKeystrokeMgr, reinterpret_cast<void **>(&keyMgr)))) {
                keyMgr->UnadviseKeyEventSink(clientId_);
                keyMgr->Release();
            }
            threadMgr_->Release();
            threadMgr_ = nullptr;
        }
        session_.reset();
        if (!userDictPath_.empty()) {
            try {
                engine_.save_user_dict(userDictPath_);
            } catch (...) {
            }
        }
        return S_OK;
    }

    void LoadDictionaries(const std::string &dataDir, const std::string &userDictPath = {}) {
        userDictPath_ = userDictPath;
        engine_.load_data_dir(dataDir);
        if (!userDictPath_.empty()) {
            try {
                engine_.load_user_dict(userDictPath_);
            } catch (...) {
            }
        }
    }

    // ITfKeyEventSink
    STDMETHODIMP OnSetFocus(BOOL) override { return S_OK; }

    STDMETHODIMP OnTestKeyDown(ITfContext *, WPARAM wParam, LPARAM, BOOL *pfEaten) override {
        if (pfEaten == nullptr) {
            return E_INVALIDARG;
        }
        *pfEaten = shouldEatKey(wParam) ? TRUE : FALSE;
        return S_OK;
    }

    STDMETHODIMP OnKeyDown(ITfContext *pContext, WPARAM wParam, LPARAM, BOOL *pfEaten) override {
        if (pfEaten == nullptr) {
            return E_INVALIDARG;
        }
        *pfEaten = FALSE;
        if (!shouldEatKey(wParam)) {
            return S_OK;
        }

        const auto st = session_.state();
        if (wParam == VK_BACK && st.composing) {
            session_.backspace();
        } else if (wParam == VK_ESCAPE && st.composing) {
            session_.reset();
        } else         if (wParam == VK_RETURN && st.composing) {
            lastCommitted_ = utf8_to_wide(session_.commit_raw());
            append_preceding(lastCommitted_);
        } else if (wParam == VK_SPACE && st.composing) {
            const auto res = session_.select_on_page(0);
            if (res.done) {
                lastCommitted_ = utf8_to_wide(res.committed);
                append_preceding(lastCommitted_);
            }
        } else if (st.composing && (wParam == VK_PRIOR || wParam == VK_OEM_MINUS)) {
            session_.page_prev();
        } else if (st.composing && (wParam == VK_NEXT || wParam == VK_OEM_PLUS)) {
            session_.page_next();
        } else if (st.composing && wParam >= '1' && wParam <= '9') {
            const auto res = session_.select_on_page(static_cast<int32_t>(wParam - '1'));
            if (res.done) {
                lastCommitted_ = utf8_to_wide(res.committed);
                append_preceding(lastCommitted_);
            }
        } else if (wParam >= 'A' && wParam <= 'Z') {
            session_.set_context("", wide_to_utf8(tail_chars(preceding_, 32)));
            session_.push_key(static_cast<char>(wParam - 'A' + 'a'));
        } else if (wParam == VK_OEM_7) {
            session_.push_key('\'');
        }

        (void)pContext; // Host EditSession applies lastCommitted_ and session_.state().preedit
        *pfEaten = TRUE;
        return S_OK;
    }

    STDMETHODIMP OnTestKeyUp(ITfContext *, WPARAM, LPARAM, BOOL *pfEaten) override {
        if (pfEaten != nullptr) {
            *pfEaten = FALSE;
        }
        return S_OK;
    }

    STDMETHODIMP OnKeyUp(ITfContext *, WPARAM, LPARAM, BOOL *pfEaten) override {
        if (pfEaten != nullptr) {
            *pfEaten = FALSE;
        }
        return S_OK;
    }

    STDMETHODIMP OnPreservedKey(ITfContext *, REFGUID, BOOL *pfEaten) override {
        if (pfEaten != nullptr) {
            *pfEaten = FALSE;
        }
        return S_OK;
    }

    // ITfCompositionSink
    STDMETHODIMP OnCompositionTerminated(TfEditCookie, ITfComposition *) override {
        session_.reset();
        return S_OK;
    }

private:
    bool shouldEatKey(WPARAM wParam) const {
        if ((GetKeyState(VK_CONTROL) & 0x8000) != 0 || (GetKeyState(VK_MENU) & 0x8000) != 0) {
            return false;
        }
        const bool composing = session_.state().composing;
        if (wParam >= 'A' && wParam <= 'Z') {
            if ((GetKeyState(VK_SHIFT) & 0x8000) != 0) {
                return false;
            }
            return true;
        }
        if (!composing) {
            return false;
        }
        return wParam == VK_BACK || wParam == VK_ESCAPE || wParam == VK_RETURN ||
               wParam == VK_SPACE || wParam == VK_PRIOR || wParam == VK_NEXT ||
               wParam == VK_OEM_MINUS || wParam == VK_OEM_PLUS || wParam == VK_OEM_7 ||
               (wParam >= '1' && wParam <= '9');
    }

    std::atomic<ULONG> refCount_{1};
    ITfThreadMgr *threadMgr_ = nullptr;
    TfClientId clientId_ = TF_CLIENTID_NULL;
    imecore::Engine engine_;
    imecore::Session session_;
    std::string userDictPath_;
    std::wstring lastCommitted_;
    std::wstring preceding_;

    void append_preceding(const std::wstring &committed) {
        if (committed.empty()) {
            session_.set_context("", wide_to_utf8(tail_chars(preceding_, 32)));
            return;
        }
        preceding_ += committed;
        preceding_ = tail_chars(preceding_, 32);
        session_.set_context("", wide_to_utf8(preceding_));
    }
};

} // namespace

#endif // _WIN32
