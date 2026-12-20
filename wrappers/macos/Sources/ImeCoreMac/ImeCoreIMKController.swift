#if canImport(InputMethodKit) && canImport(Cocoa)
import Cocoa
import InputMethodKit

/// macOS InputMethodKit wrapper delegating all pinyin state & ranking to libimecore.
@objc(ImeCoreIMKController)
public final class ImeCoreIMKController: IMKInputController {
    private static var sharedEngine: ImeEngine?
    private static var userDictPath: String?

    private var session: ImeSession?
    private var candidatesWindow: IMKCandidates?

    public static func configureSharedEngine(dataDir: String, userDictPath: String? = nil) throws {
        let eng = try ImeEngine()
        _ = try eng.loadDataDir(path: dataDir)
        if let userPath = userDictPath {
            _ = try? eng.loadUserDict(path: userPath)
            self.userDictPath = userPath
        }
        self.sharedEngine = eng
    }

    public override init!(server: IMKServer!, delegate: Any!, client inputClient: Any!) {
        super.init(server: server, delegate: delegate, client: inputClient)
        self.session = try? Self.sharedEngine?.newSession()
        self.candidatesWindow = IMKCandidates(server: server, panelType: kIMKSingleRowSteppingCandidatePanel)
    }

    public override func activateServer(_ sender: Any!) {
        super.activateServer(sender)
        if let client = sender as? IMKTextInput {
            session?.setContext(appID: client.bundleIdentifier() ?? "", precedingText: Self.precedingText(from: client))
        }
    }

    public override func deactivateServer(_ sender: Any!) {
        commitComposition(sender)
        if let path = Self.userDictPath {
            try? Self.sharedEngine?.saveUserDict(path: path)
        }
        super.deactivateServer(sender)
    }

    public override func handle(_ event: NSEvent!, client sender: Any!) -> Bool {
        guard let event = event, event.type == .keyDown,
              let session = session,
              let client = sender as? IMKTextInput else {
            return false
        }
        if !event.modifierFlags.intersection([.command, .control, .option]).isEmpty {
            return false
        }

        session.setContext(appID: client.bundleIdentifier() ?? "", precedingText: Self.precedingText(from: client))

        let st = session.state()
        let keyCode = event.keyCode
        let chars = event.characters ?? ""

        // Backspace (51)
        if keyCode == 51 {
            guard st.composing else { return false }
            _ = session.backspace()
            syncUI(client: client)
            return true
        }
        // Escape (53)
        if keyCode == 53 {
            guard st.composing else { return false }
            session.reset()
            syncUI(client: client)
            return true
        }
        // Return (36) -> commit raw pinyin
        if keyCode == 36 {
            guard st.composing else { return false }
            let raw = session.commitRaw()
            commitText(raw, client: client)
            syncUI(client: client)
            return true
        }
        // Space (49) -> select first candidate on current page
        if keyCode == 49 {
            guard st.composing else { return false }
            applySelection(session.selectOnPage(0), client: client)
            return true
        }
        // Paging: '-' (27) / '=' (24) / PageUp (116) / PageDown (121)
        if st.composing && (keyCode == 27 || keyCode == 116) {
            _ = session.pagePrev()
            syncUI(client: client)
            return true
        }
        if st.composing && (keyCode == 24 || keyCode == 121) {
            _ = session.pageNext()
            syncUI(client: client)
            return true
        }

        // Number keys 1..9 -> select candidate on page
        if st.composing,
           chars.unicodeScalars.count == 1,
           let scalar = chars.unicodeScalars.first,
           scalar.value >= 0x31 && scalar.value <= 0x39 {
            let idx = Int32(scalar.value - 0x31)
            let res = session.selectOnPage(idx)
            if res.handled {
                applySelection(res, client: client)
                return true
            }
        }

        // Pinyin letters a..z and apostrophe (do not swallow Shift+letter uppercase input)
        if !event.modifierFlags.contains(.shift),
           chars.utf8.count == 1,
           let byte = chars.utf8.first,
           session.pushKey(byte) {
            syncUI(client: client)
            return true
        }

        return false
    }

    public override func candidates(_ sender: Any!) -> [Any]! {
        guard let session = session else { return [] }
        return session.state().candidates.map { $0.word }
    }

    public override func candidateSelected(_ candidateString: NSAttributedString!) {
        guard let session = session, let target = candidateString?.string else { return }
        let st = session.state()
        if let idx = st.candidates.firstIndex(where: { $0.word == target }),
           let client = self.client() as? IMKTextInput {
            applySelection(session.selectOnPage(Int32(idx)), client: client)
        }
    }

    public override func commitComposition(_ sender: Any!) {
        guard let session = session, let client = sender as? IMKTextInput else { return }
        let st = session.state()
        if st.composing {
            let raw = session.commitRaw()
            commitText(raw, client: client)
            syncUI(client: client)
        }
    }

    private func applySelection(_ res: ImeSelectResult, client: IMKTextInput) {
        if res.done && !res.committed.isEmpty {
            commitText(res.committed, client: client)
            session?.setContext(appID: client.bundleIdentifier() ?? "", precedingText: Self.precedingText(from: client))
        }
        syncUI(client: client)
    }

    private static func precedingText(from client: IMKTextInput) -> String {
        let selected = client.selectedRange()
        if selected.location == NSNotFound || selected.location == 0 {
            return ""
        }
        let start = max(0, selected.location - 32)
        let range = NSRange(location: start, length: selected.location - start)
        return client.attributedSubstring(from: range)?.string ?? ""
    }

    private func commitText(_ text: String, client: IMKTextInput) {
        client.insertText(text, replacementRange: NSRange(location: NSNotFound, length: NSNotFound))
    }

    private func syncUI(client: IMKTextInput) {
        guard let session = session else { return }
        let st = session.state()
        if st.composing {
            let marked = st.associating ? "" : st.preedit
            let attr = NSAttributedString(string: marked)
            client.setMarkedText(
                attr,
                selectionRange: NSRange(location: attr.length, length: 0),
                replacementRange: NSRange(location: NSNotFound, length: NSNotFound)
            )
            candidatesWindow?.update()
            candidatesWindow?.show()
        } else {
            client.setMarkedText(
                NSAttributedString(string: ""),
                selectionRange: NSRange(location: 0, length: 0),
                replacementRange: NSRange(location: NSNotFound, length: NSNotFound)
            )
            candidatesWindow?.hide()
        }
    }
}
#endif
