import Foundation
import CImeCore

public enum ImeCoreError: Error, LocalizedError {
    case failed(status: ime_status_t, message: String)

    public var errorDescription: String? {
        switch self {
        case .failed(let status, let message):
            return "ImeCore error (\(status.rawValue)): \(message)"
        }
    }
}

public struct ImeCandidate: Sendable {
    public let word: String
    public let pinyin: String
    public let score: Double
    public let src: Int32
    public let consumedChars: Int32
    public let isFull: Bool
    public let isAligned: Bool
}

public struct ImeSessionState: Sendable {
    public let rawKeys: String
    public let preedit: String
    public let committedPrefix: String
    public let composing: Bool
    public let associating: Bool
    public let page: Int32
    public let pageSize: Int32
    public let totalPages: Int32
    public let totalCandidates: Int32
    public let candidates: [ImeCandidate]
}

public struct ImeSelectResult: Sendable {
    public let handled: Bool
    public let done: Bool
    public let committed: String
}

private func lastErrorMessage() -> String {
    let needed = ime_last_error(nil, 0)
    guard needed > 0 else { return "" }
    var buf = [CChar](repeating: 0, count: needed + 1)
    ime_last_error(&buf, buf.count)
    return String(cString: buf)
}

private func checkStatus(_ status: ime_status_t, op: String) throws {
    guard status == IME_OK else {
        let msg = lastErrorMessage()
        throw ImeCoreError.failed(status: status, message: msg.isEmpty ? op : "\(op): \(msg)")
    }
}

public final class ImeEngine {
    internal let handle: ime_engine_t

    public init(
        pageSize: Int32 = 5,
        maxCandidates: Int32 = 20,
        enableFuzzy: Bool = true,
        enableTypoCorrection: Bool = true,
        preferCorrection: Bool = false
    ) throws {
        var cfg = ime_config_t(
            page_size: pageSize,
            max_candidates: maxCandidates,
            enable_fuzzy: enableFuzzy ? 1 : 0,
            enable_typo_correction: enableTypoCorrection ? 1 : 0,
            prefer_correction: preferCorrection ? 1 : 0
        )
        let h = ime_engine_new(&cfg)
        guard h != IME_INVALID_HANDLE else {
            throw ImeCoreError.failed(status: IME_ERR_INTERNAL, message: "ime_engine_new failed")
        }
        let correctionStatus = ime_engine_set_correction(
            h,
            enableTypoCorrection ? 1 : 0,
            preferCorrection ? 1 : 0
        )
        guard correctionStatus == IME_OK else {
            _ = ime_engine_free(h)
            throw ImeCoreError.failed(status: correctionStatus, message: "ime_engine_set_correction failed")
        }
        self.handle = h
    }

    deinit {
        _ = ime_engine_free(handle)
    }

    public func loadBigram(path: String) throws {
        try checkStatus(ime_engine_load_bigram(handle, path), op: "ime_engine_load_bigram")
    }

    @discardableResult
    public func loadNativeDict(path: String) throws -> Int32 {
        var count: Int32 = 0
        try checkStatus(ime_engine_load_native_dict(handle, path, &count), op: "ime_engine_load_native_dict")
        return count
    }

    @discardableResult
    public func loadDataDir(path: String) throws -> Int32 {
        var count: Int32 = 0
        try checkStatus(ime_engine_load_data_dir(handle, path, &count), op: "ime_engine_load_data_dir")
        return count
    }

    @discardableResult
    public func loadUserDict(path: String) throws -> Int32 {
        var count: Int32 = 0
        try checkStatus(ime_engine_load_user_dict(handle, path, &count), op: "ime_engine_load_user_dict")
        return count
    }

    public func saveUserDict(path: String) throws {
        try checkStatus(ime_engine_save_user_dict(handle, path), op: "ime_engine_save_user_dict")
    }

    public func loadMLP(path: String) throws {
        try checkStatus(ime_engine_load_mlp(handle, path), op: "ime_engine_load_mlp")
    }

    public func setRerankEnabled(_ enabled: Bool) throws {
        try checkStatus(
            ime_engine_set_rerank_enabled(handle, enabled ? 1 : 0),
            op: "ime_engine_set_rerank_enabled"
        )
    }

    public func newSession() throws -> ImeSession {
        let h = ime_session_new(handle)
        guard h != IME_INVALID_HANDLE else {
            throw ImeCoreError.failed(status: IME_ERR_INVALID_HANDLE, message: lastErrorMessage())
        }
        return ImeSession(handle: h)
    }
}

public final class ImeSession {
    private let handle: ime_session_t

    internal init(handle: ime_session_t) {
        self.handle = handle
    }

    deinit {
        _ = ime_session_free(handle)
    }

    @discardableResult
    public func pushKey(_ byte: UInt8) -> Bool {
        ime_session_push_key(handle, CChar(bitPattern: byte)) != 0
    }

    @discardableResult
    public func backspace() -> Bool {
        ime_session_backspace(handle) != 0
    }

    public func reset() {
        _ = ime_session_reset(handle)
    }

    public func commitRaw() -> String {
        var raw: UnsafeMutablePointer<CChar>?
        guard ime_session_commit_raw(handle, &raw) == IME_OK, let ptr = raw else {
            return ""
        }
        defer { ime_free_string(ptr) }
        return String(cString: ptr)
    }

    public func selectOnPage(_ pageIndex: Int32) -> ImeSelectResult {
        var res = ime_select_result_t()
        guard ime_session_select_on_page(handle, pageIndex, &res) == IME_OK else {
            return ImeSelectResult(handled: false, done: false, committed: "")
        }
        defer { ime_free_select_result(&res) }
        let committed = res.committed.map { String(cString: $0) } ?? ""
        return ImeSelectResult(handled: res.handled != 0, done: res.done != 0, committed: committed)
    }

    @discardableResult
    public func pageNext() -> Bool { ime_session_page_next(handle) != 0 }

    @discardableResult
    public func pagePrev() -> Bool { ime_session_page_prev(handle) != 0 }

    public func setContext(appID: String, precedingText: String) {
        _ = ime_session_set_context(handle, appID, precedingText)
    }

    public func state() -> ImeSessionState {
        var raw = ime_session_state_t()
        guard ime_session_get_state(handle, &raw) == IME_OK else {
            return ImeSessionState(
                rawKeys: "", preedit: "", committedPrefix: "",
                composing: false, associating: false, page: 0, pageSize: 5,
                totalPages: 0, totalCandidates: 0, candidates: []
            )
        }
        defer { ime_free_session_state(&raw) }

        var list: [ImeCandidate] = []
        if let base = raw.candidates, raw.candidate_count > 0 {
            list.reserveCapacity(raw.candidate_count)
            for i in 0..<raw.candidate_count {
                let c = base[i]
                list.append(ImeCandidate(
                    word: c.word.map { String(cString: $0) } ?? "",
                    pinyin: c.pinyin.map { String(cString: $0) } ?? "",
                    score: c.score,
                    src: c.src,
                    consumedChars: c.consumed_chars,
                    isFull: c.is_full != 0,
                    isAligned: c.is_aligned != 0
                ))
            }
        }

        return ImeSessionState(
            rawKeys: raw.raw_keys.map { String(cString: $0) } ?? "",
            preedit: raw.preedit.map { String(cString: $0) } ?? "",
            committedPrefix: raw.committed_prefix.map { String(cString: $0) } ?? "",
            composing: raw.composing != 0,
            associating: raw.associating != 0,
            page: raw.page,
            pageSize: raw.page_size,
            totalPages: raw.total_pages,
            totalCandidates: raw.total_candidates,
            candidates: list
        )
    }
}
