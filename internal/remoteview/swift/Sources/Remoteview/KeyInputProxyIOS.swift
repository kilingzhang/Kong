#if os(iOS)
import UIKit

@MainActor
final class KeyInputProxy: UIView, UITextInput {
    var onText: ((String) -> Void)?
    var onDeleteBackward: (() -> Void)?
    var onHardwareKey: ((Int, Bool, [String]) -> Void)?
    var onKeyboardVisibilityChanged: ((Bool) -> Void)?
    /// How far a finger held on the space bar moved, and whether it is still down.
    var onSlide: ((CGFloat, CGFloat, Bool) -> Void)?

    private var textBuffer = ""
    private var markedRangeStorage: NSRange?
    private var selectedRangeStorage = NSRange(location: 0, length: 0)
    private var lastCommitted = ""

    private final class Position: UITextPosition {
        let offset: Int
        init(_ offset: Int) { self.offset = offset }
    }

    private final class Range: UITextRange {
        let startPos: Position
        let endPos: Position
        init(_ start: Int, _ end: Int) {
            self.startPos = Position(start)
            self.endPos = Position(end)
        }
        override var start: UITextPosition { startPos }
        override var end: UITextPosition { endPos }
        override var isEmpty: Bool { startPos.offset == endPos.offset }
    }

    var inputDelegate: UITextInputDelegate?
    lazy var tokenizer: UITextInputTokenizer = UITextInputStringTokenizer(textInput: self)

    var keyboardType: UIKeyboardType = .default
    var autocapitalizationType: UITextAutocapitalizationType = .none
    var autocorrectionType: UITextAutocorrectionType = .no
    var spellCheckingType: UITextSpellCheckingType = .no
    var smartQuotesType: UITextSmartQuotesType = .no
    var smartDashesType: UITextSmartDashesType = .no
    var smartInsertDeleteType: UITextSmartInsertDeleteType = .no
    var returnKeyType: UIReturnKeyType = .default

    // The keyboard forwards keystrokes to the remote Mac, so Writing Tools
    // cannot edit this text. Opting out also keeps iOS 27's "Write with Siri"
    // bar from building itself for a custom UITextInput.
    @available(iOS 18.0, *)
    @objc var writingToolsBehavior: UIWritingToolsBehavior {
        get { .none }
        set {}
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        isHidden = false
        alpha = 1.0
        backgroundColor = .clear
        isOpaque = false
        isUserInteractionEnabled = true
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? { nil }
    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool { false }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override var canBecomeFirstResponder: Bool { true }

    /// UIKit takes the keyboard from the first responder up the chain that has
    /// one to offer. The engine's surface around this view offers an empty one
    /// while none of its own fields is edited, so the chain goes past it.
    override var next: UIResponder? { window }

    @discardableResult
    override func becomeFirstResponder() -> Bool {
        let became = super.becomeFirstResponder()
        if became {
            onKeyboardVisibilityChanged?(true)
        }
        return became
    }

    @discardableResult
    override func resignFirstResponder() -> Bool {
        let resigned = super.resignFirstResponder()
        if resigned {
            resetBuffer()
            onKeyboardVisibilityChanged?(false)
        }
        return resigned
    }

    func resetBuffer() {
        let hadContent = !textBuffer.isEmpty || markedRangeStorage != nil || selectedRangeStorage.location != 0 || selectedRangeStorage.length != 0
        if hadContent {
            inputDelegate?.selectionWillChange(self)
            inputDelegate?.textWillChange(self)
        }
        textBuffer = ""
        lastCommitted = ""
        markedRangeStorage = nil
        selectedRangeStorage = NSRange(location: 0, length: 0)
        if hadContent {
            inputDelegate?.textDidChange(self)
            inputDelegate?.selectionDidChange(self)
        }
    }

    // MARK: - UIKeyInput

    var hasText: Bool { true }

    func insertText(_ text: String) {
        if text == "\n" {
            resetBuffer()
            onHardwareKey?(36, true, [])
            onHardwareKey?(36, false, [])
            return
        }
        if let marked = markedRangeStorage {
            replaceBuffer(in: marked, with: text, marked: false)
        } else {
            let ns = textBuffer as NSString
            let loc = min(max(selectedRangeStorage.location, 0), ns.length)
            let len = min(max(selectedRangeStorage.length, 0), ns.length - loc)
            replaceBuffer(in: NSRange(location: loc, length: len), with: text, marked: false)
        }
    }

    func deleteBackward() {
        if let marked = markedRangeStorage, marked.length > 0 {
            let ns = textBuffer as NSString
            let end = min(marked.location + marked.length, ns.length)
            if end > marked.location {
                let rawSeq = ns.rangeOfComposedCharacterSequence(at: end - 1)
                let delStart = max(marked.location, rawSeq.location)
                let delRange = NSRange(location: delStart, length: max(1, end - delStart))
                inputDelegate?.selectionWillChange(self)
                inputDelegate?.textWillChange(self)
                textBuffer = ns.replacingCharacters(in: delRange, with: "")
                let nextLen = max(0, marked.length - delRange.length)
                markedRangeStorage = nextLen > 0 ? NSRange(location: marked.location, length: nextLen) : nil
                selectedRangeStorage = NSRange(location: marked.location + nextLen, length: 0)
                inputDelegate?.textDidChange(self)
                inputDelegate?.selectionDidChange(self)
            }
            return
        }
        if !textBuffer.isEmpty {
            let ns = textBuffer as NSString
            let cursor = min(max(selectedRangeStorage.location, 0), ns.length)
            if cursor > 0 {
                let delRange = ns.rangeOfComposedCharacterSequence(at: cursor - 1)
                textBuffer = ns.replacingCharacters(in: delRange, with: "")
                selectedRangeStorage = NSRange(location: delRange.location, length: 0)
                lastCommitted = textBuffer
            }
        }
        onDeleteBackward?()
    }

    // MARK: - UITextInput

    var markedTextStyle: [NSAttributedString.Key: Any]?

    var selectedTextRange: UITextRange? {
        get { Range(selectedRangeStorage.location, selectedRangeStorage.location + selectedRangeStorage.length) }
        set {
            guard let r = newValue as? Range else { return }
            let maxLen = (textBuffer as NSString).length
            let start = min(max(r.startPos.offset, 0), maxLen)
            let end = min(max(r.endPos.offset, start), maxLen)
            selectedRangeStorage = NSRange(location: start, length: end - start)
        }
    }

    var markedTextRange: UITextRange? {
        guard let m = markedRangeStorage else { return nil }
        return Range(m.location, m.location + m.length)
    }

    var beginningOfDocument: UITextPosition { Position(0) }
    var endOfDocument: UITextPosition { Position((textBuffer as NSString).length) }

    func text(in range: UITextRange) -> String? {
        guard let r = range as? Range else { return nil }
        let ns = textBuffer as NSString
        let start = min(max(r.startPos.offset, 0), ns.length)
        let end = min(max(r.endPos.offset, start), ns.length)
        return ns.substring(with: NSRange(location: start, length: end - start))
    }

    func replace(_ range: UITextRange, withText text: String) {
        guard let r = range as? Range else { return }
        replaceBuffer(in: NSRange(location: r.startPos.offset, length: max(0, r.endPos.offset - r.startPos.offset)), with: text, marked: false)
    }

    func setMarkedText(_ markedText: String?, selectedRange: NSRange) {
        let text = markedText ?? ""
        let target = markedRangeStorage ?? selectedRangeStorage
        replaceBuffer(in: target, with: text, marked: !text.isEmpty)
        if let m = markedRangeStorage {
            selectedRangeStorage = NSRange(location: m.location + min(selectedRange.location, m.length), length: selectedRange.length)
        }
    }

    func unmarkText() {
        guard markedRangeStorage != nil else { return }
        markedRangeStorage = nil
        flushCommittedDiff()
    }

    func textRange(from fromPosition: UITextPosition, to toPosition: UITextPosition) -> UITextRange? {
        guard let a = fromPosition as? Position, let b = toPosition as? Position else { return nil }
        return Range(min(a.offset, b.offset), max(a.offset, b.offset))
    }

    func position(from position: UITextPosition, offset: Int) -> UITextPosition? {
        guard let p = position as? Position else { return nil }
        let next = p.offset + offset
        let maxLen = (textBuffer as NSString).length
        guard next >= 0, next <= maxLen else { return nil }
        return Position(next)
    }

    func position(from position: UITextPosition, in direction: UITextLayoutDirection, offset: Int) -> UITextPosition? {
        let signed = (direction == .left || direction == .up) ? -offset : offset
        return self.position(from: position, offset: signed)
    }

    func compare(_ position: UITextPosition, to other: UITextPosition) -> ComparisonResult {
        guard let a = position as? Position, let b = other as? Position else { return .orderedSame }
        if a.offset < b.offset { return .orderedAscending }
        if a.offset > b.offset { return .orderedDescending }
        return .orderedSame
    }

    func offset(from: UITextPosition, to toPosition: UITextPosition) -> Int {
        guard let a = from as? Position, let b = toPosition as? Position else { return 0 }
        return b.offset - a.offset
    }

    func position(within range: UITextRange, farthestIn direction: UITextLayoutDirection) -> UITextPosition? {
        guard let r = range as? Range else { return nil }
        return (direction == .left || direction == .up) ? r.startPos : r.endPos
    }

    func characterRange(byExtending position: UITextPosition, in direction: UITextLayoutDirection) -> UITextRange? {
        guard let p = position as? Position else { return nil }
        let maxLen = (textBuffer as NSString).length
        return (direction == .left || direction == .up) ? Range(0, p.offset) : Range(p.offset, maxLen)
    }

    func baseWritingDirection(for position: UITextPosition, in direction: UITextStorageDirection) -> NSWritingDirection { .natural }
    func setBaseWritingDirection(_ writingDirection: NSWritingDirection, for range: UITextRange) {}
    func firstRect(for range: UITextRange) -> CGRect { CGRect(x: 0, y: 0, width: 2, height: 18) }
    func caretRect(for position: UITextPosition) -> CGRect { CGRect(x: 0, y: 0, width: 2, height: 18) }
    func selectionRects(for range: UITextRange) -> [UITextSelectionRect] { [] }
    func closestPosition(to point: CGPoint) -> UITextPosition? { endOfDocument }
    func closestPosition(to point: CGPoint, within range: UITextRange) -> UITextPosition? { range.end }
    func characterRange(at point: CGPoint) -> UITextRange? { nil }

    private func replaceBuffer(in range: NSRange, with text: String, marked: Bool) {
        let ns = textBuffer as NSString
        let loc = min(max(range.location, 0), ns.length)
        let len = min(max(range.length, 0), ns.length - loc)
        textBuffer = ns.replacingCharacters(in: NSRange(location: loc, length: len), with: text)
        let addedLen = (text as NSString).length
        markedRangeStorage = (marked && addedLen > 0) ? NSRange(location: loc, length: addedLen) : nil
        selectedRangeStorage = NSRange(location: loc + addedLen, length: 0)
        flushCommittedDiff()
    }

    private func flushCommittedDiff() {
        let committed: String
        if let m = markedRangeStorage {
            let ns = textBuffer as NSString
            let loc = min(max(m.location, 0), ns.length)
            let len = min(max(m.length, 0), ns.length - loc)
            committed = ns.replacingCharacters(in: NSRange(location: loc, length: len), with: "")
        } else {
            committed = textBuffer
        }
        guard committed != lastCommitted else { return }
        let kept = zip(lastCommitted, committed).prefix { $0 == $1 }.count
        let deleting = lastCommitted.count - kept
        lastCommitted = committed
        for _ in 0..<deleting {
            onDeleteBackward?()
        }
        let added = String(committed.dropFirst(kept))
        if !added.isEmpty {
            onText?(added)
        }
        // Keep buffer bounded when no marked composition is in progress
        if markedRangeStorage == nil && textBuffer.count > 64 {
            resetBuffer()
        }
    }

    // MARK: - The space bar as a trackpad

    private var slideAt: CGPoint?

    /// iOS keeps the places it reports inside the bounds, so they are wide while
    /// a finger slides.
    override var bounds: CGRect {
        get { slideAt == nil ? super.bounds : CGRect(x: -5000, y: -5000, width: 10000, height: 10000) }
        set { super.bounds = newValue }
    }

    func beginFloatingCursor(at point: CGPoint) {
        resetBuffer()
        slideAt = point
    }

    func updateFloatingCursor(at point: CGPoint) {
        guard let from = slideAt else { return }
        slideAt = point
        onSlide?(point.x - from.x, point.y - from.y, true)
    }

    func endFloatingCursor() {
        guard slideAt != nil else { return }
        slideAt = nil
        onSlide?(0, 0, false)
    }

    // MARK: - iPadOS Hardware Keyboard

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        var handled = false
        for press in presses {
            if let key = press.key, let code = macKeyCode(for: key.keyCode) {
                onHardwareKey?(code, true, modifierStrings(from: key.modifierFlags))
                handled = true
            }
        }
        if !handled {
            super.pressesBegan(presses, with: event)
        }
    }

    override func pressesEnded(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        var handled = false
        for press in presses {
            if let key = press.key, let code = macKeyCode(for: key.keyCode) {
                onHardwareKey?(code, false, modifierStrings(from: key.modifierFlags))
                handled = true
            }
        }
        if !handled {
            super.pressesEnded(presses, with: event)
        }
    }

    override func pressesCancelled(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        pressesEnded(presses, with: event)
    }

    private func modifierStrings(from flags: UIKeyModifierFlags) -> [String] {
        var out: [String] = []
        if flags.contains(.command) { out.append("cmd") }
        if flags.contains(.control) { out.append("ctrl") }
        if flags.contains(.alternate) { out.append("alt") }
        if flags.contains(.shift) { out.append("shift") }
        return out
    }

    private func macKeyCode(for usage: UIKeyboardHIDUsage) -> Int? {
        switch usage {
        case .keyboardA: return 0
        case .keyboardS: return 1
        case .keyboardD: return 2
        case .keyboardF: return 3
        case .keyboardH: return 4
        case .keyboardG: return 5
        case .keyboardZ: return 6
        case .keyboardX: return 7
        case .keyboardC: return 8
        case .keyboardV: return 9
        case .keyboardB: return 11
        case .keyboardQ: return 12
        case .keyboardW: return 13
        case .keyboardE: return 14
        case .keyboardR: return 15
        case .keyboardY: return 16
        case .keyboardT: return 17
        case .keyboard1: return 18
        case .keyboard2: return 19
        case .keyboard3: return 20
        case .keyboard4: return 21
        case .keyboard6: return 22
        case .keyboard5: return 23
        case .keyboardEqualSign: return 24
        case .keyboard9: return 25
        case .keyboard7: return 26
        case .keyboardHyphen: return 27
        case .keyboard8: return 28
        case .keyboard0: return 29
        case .keyboardCloseBracket: return 30
        case .keyboardO: return 31
        case .keyboardU: return 32
        case .keyboardOpenBracket: return 33
        case .keyboardI: return 34
        case .keyboardP: return 35
        case .keyboardReturnOrEnter: return 36
        case .keyboardL: return 37
        case .keyboardJ: return 38
        case .keyboardQuote: return 39
        case .keyboardK: return 40
        case .keyboardSemicolon: return 41
        case .keyboardBackslash: return 42
        case .keyboardComma: return 43
        case .keyboardSlash: return 44
        case .keyboardN: return 45
        case .keyboardM: return 46
        case .keyboardPeriod: return 47
        case .keyboardTab: return 48
        case .keyboardSpacebar: return 49
        case .keyboardGraveAccentAndTilde: return 50
        case .keyboardDeleteOrBackspace: return 51
        case .keyboardEscape: return 53
        case .keyboardRightGUI: return 54
        case .keyboardLeftGUI: return 55
        case .keyboardLeftShift: return 56
        case .keyboardCapsLock: return 57
        case .keyboardLeftAlt: return 58
        case .keyboardLeftControl: return 59
        case .keyboardRightShift: return 60
        case .keyboardRightAlt: return 61
        case .keyboardRightControl: return 62
        case .keyboardF5: return 96
        case .keyboardF6: return 97
        case .keyboardF7: return 98
        case .keyboardF3: return 99
        case .keyboardF8: return 100
        case .keyboardF9: return 101
        case .keyboardF11: return 103
        case .keyboardF10: return 109
        case .keyboardF12: return 111
        case .keyboardHome: return 115
        case .keyboardPageUp: return 116
        case .keyboardDeleteForward: return 117
        case .keyboardF4: return 118
        case .keyboardEnd: return 119
        case .keyboardF2: return 120
        case .keyboardPageDown: return 121
        case .keyboardF1: return 122
        case .keyboardLeftArrow: return 123
        case .keyboardRightArrow: return 124
        case .keyboardDownArrow: return 125
        case .keyboardUpArrow: return 126
        default: return nil
        }
    }
}
#endif
