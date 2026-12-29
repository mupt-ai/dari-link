import AppKit
import DariCore

/// The setup window. One button signs in to Dari in the browser, which hands
/// this Mac a pairing code with the state the app sent, and the app pairs by
/// itself. The Dari Link popup's Open Dari works too: a dari://pair link
/// without the app's state shows its code, and the user confirms with one
/// click, so no web page can pair this Mac on its own.
final class PairWindowController: NSWindowController, NSTextFieldDelegate {
    private enum Step { case start, code, waiting, working, done }

    private let icon = NSImageView()
    private let title = NSTextField(labelWithString: "")
    private let helper = NSTextField(wrappingLabelWithString: "")
    private let code = CodeField(placeholder: "K7Q-4XP", size: 22)
    private var codeField: NSTextField { code.field }
    private let message = NSTextField(wrappingLabelWithString: "")
    private let primary = ActionButton(filled: true)
    private let secondary = ActionButton(filled: false)
    private let spinner = NSProgressIndicator()
    private let stack = NSStackView()
    private var step = Step.start
    private var baseURL: String?
    // The state "Sign In" sent; a dari://pair link carrying it pairs at once.
    private var pendingState: String?
    /// Called once `dlink pair` has paired this Mac.
    var onPaired: (() -> Void)?
    /// "Add A Plan" on the last step: the Dari window, where plans are.
    var onManage: (() -> Void)?

    // Where Dari Link is: `DARI_LINK_URL` for a dev or local Dari, else Dari's own.
    private static let defaultBase = ProcessInfo.processInfo.environment["DARI_LINK_URL"] ?? "https://routing.dari.dev"

    init() {
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 400, height: 340),
            styleMask: [.titled, .closable, .fullSizeContentView],
            backing: .buffered, defer: false
        )
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.isMovableByWindowBackground = true
        window.isReleasedWhenClosed = false
        window.appearance = NSAppearance(named: .darkAqua)
        window.backgroundColor = Theme.card
        super.init(window: window)
        build()
        show(.start)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    private func build() {
        guard let content = window?.contentView else { return }
        icon.symbolConfiguration = .init(pointSize: 36, weight: .light)
        icon.imageScaling = .scaleProportionallyUpOrDown
        icon.translatesAutoresizingMaskIntoConstraints = false
        icon.widthAnchor.constraint(equalToConstant: 64).isActive = true
        icon.heightAnchor.constraint(equalToConstant: 64).isActive = true

        title.font = .systemFont(ofSize: 20, weight: .medium)
        title.textColor = Theme.ink
        title.alignment = .center

        helper.alignment = .center
        helper.textColor = Theme.muted
        helper.font = .systemFont(ofSize: 13)

        codeField.delegate = self

        message.alignment = .center
        message.font = .systemFont(ofSize: 12)
        message.textColor = Theme.error

        primary.target = self
        primary.keyEquivalent = "\r"

        secondary.target = self

        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false

        for view in [icon, title, helper, code, message, spinner, primary, secondary] as [NSView] { stack.addArrangedSubview(view) }
        stack.orientation = .vertical
        stack.alignment = .centerX
        stack.spacing = 10
        stack.setCustomSpacing(14, after: icon)
        stack.setCustomSpacing(6, after: title)
        stack.setCustomSpacing(22, after: helper)
        stack.setCustomSpacing(14, after: code)
        stack.setCustomSpacing(8, after: primary)
        stack.translatesAutoresizingMaskIntoConstraints = false
        content.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: content.leadingAnchor, constant: 36),
            stack.trailingAnchor.constraint(equalTo: content.trailingAnchor, constant: -36),
            // The window fits what the step shows, an error included.
            stack.topAnchor.constraint(equalTo: content.topAnchor, constant: 44),
            stack.bottomAnchor.constraint(equalTo: content.bottomAnchor, constant: -28),
            content.widthAnchor.constraint(equalToConstant: 400),
            code.widthAnchor.constraint(equalTo: stack.widthAnchor),
            helper.widthAnchor.constraint(equalTo: stack.widthAnchor),
            message.widthAnchor.constraint(equalTo: stack.widthAnchor),
            primary.widthAnchor.constraint(equalTo: stack.widthAnchor),
            secondary.widthAnchor.constraint(equalTo: stack.widthAnchor),
        ])
    }

    private func show(_ next: Step, email: String? = nil, hasPlans: Bool = false) {
        step = next
        switch next {
        case .start:
            title.stringValue = "Set Up Dari"
            helper.stringValue = "Use your own models in the apps you approve."
            primary.title = "Sign In"
            primary.action = #selector(signIn)
            // Plans connect on this Mac with or without a Dari account.
            secondary.title = "Manage Plans"
            secondary.action = #selector(addPlan)
        case .code:
            title.stringValue = "Pair This Mac"
            helper.stringValue = "Does this match your browser?"
            primary.title = "Pair"
            primary.action = #selector(pairTyped)
            secondary.title = "Sign In Instead"
            secondary.action = #selector(startOver)
        case .waiting:
            title.stringValue = "Finish In Your Browser"
            helper.stringValue = ""
            primary.title = "Open Again"
            primary.action = #selector(signIn)
            secondary.title = "Cancel"
            secondary.action = #selector(startOver)
        case .working:
            title.stringValue = "Setting Up"
            helper.stringValue = ""
        case .done:
            title.stringValue = "You’re Set Up"
            helper.stringValue = email ?? ""
            if !hasPlans {
                primary.title = "Add A Plan"
                primary.action = #selector(addPlan)
                secondary.title = "Done"
                secondary.action = #selector(done)
            } else {
                // Plans connected with the dari CLI are already here: nothing to add.
                primary.title = "Manage Plans"
                primary.action = #selector(addPlan)
                secondary.title = "Done"
                secondary.action = #selector(done)
            }
        }
        // Dari's mark, until the Mac is set up: then mint, as Dari confirms.
        if next == .done {
            icon.image = NSImage(systemSymbolName: "checkmark.circle", accessibilityDescription: "Set Up")
            icon.contentTintColor = Theme.mint
        } else {
            icon.image = NSApp.applicationIconImage
        }
        helper.isHidden = helper.stringValue.isEmpty
        stack.setCustomSpacing(helper.isHidden ? 22 : 6, after: title)
        code.isHidden = next != .code
        primary.isHidden = next == .working
        primary.isEnabled = next != .working
        secondary.isHidden = next == .working || secondary.title.isEmpty
        message.isHidden = true
        if next == .working { spinner.startAnimation(nil) } else { spinner.stopAnimation(nil) }
        updateButton()
        fit()
    }

    /// The window shrinks or grows to what the step shows, keeping its top edge.
    private func fit() {
        guard let window, let content = window.contentView else { return }
        content.layoutSubtreeIfNeeded()
        let size = content.fittingSize
        var frame = window.frameRect(forContentRect: NSRect(origin: .zero, size: size))
        frame.origin = NSPoint(x: window.frame.minX, y: window.frame.maxY - frame.height)
        window.setFrame(frame, display: true, animate: window.isVisible)
    }

    /// Shows the window in front, centered. A dari://pair link with the state
    /// "Sign In" sent pairs at once; any other fills its code in.
    func present(link: PairLink? = nil) {
        if let link, let state = link.state, state == pendingState {
            pendingState = nil
            baseURL = link.url
            bringForward()
            pair(code: link.code)
            return
        }
        if let link {
            show(.code)
            codeField.stringValue = link.code.uppercased()
            baseURL = link.url
            updateButton()
        } else if step != .waiting {
            show(.start)
        }
        bringForward()
        // The code field takes the keyboard; Return presses the button either way.
        window?.makeFirstResponder(step == .code && link == nil ? codeField : nil)
    }

    private func bringForward() {
        NSApp.activate(ignoringOtherApps: true)
        showWindow(nil)
        // Centered on the screen in use, a little above the middle: placed
        // before it is shown, a menu bar app's window can land in a corner.
        if let window, let screen = NSScreen.main ?? window.screen {
            let area = screen.visibleFrame
            window.setFrameOrigin(NSPoint(
                x: area.midX - window.frame.width / 2,
                y: area.midY - window.frame.height / 2 + area.height / 8
            ))
        }
        window?.makeKeyAndOrderFront(nil)
    }

    func controlTextDidBeginEditing(_: Notification) { code.setFocused(true) }
    func controlTextDidEndEditing(_: Notification) { code.setFocused(false) }

    func controlTextDidChange(_: Notification) {
        codeField.stringValue = codeField.stringValue.uppercased()
        message.isHidden = true
        updateButton()
    }

    private func updateButton() {
        guard step == .code else {
            primary.isEnabled = true
            return
        }
        primary.isEnabled = codeField.stringValue.filter { $0.isLetter || $0.isNumber }.count >= 6
    }

    @objc private func signIn() {
        let state = pendingState ?? Self.newState()
        pendingState = state
        show(.waiting)
        NSWorkspace.shared.open(signInURL(base: baseURL ?? Self.defaultBase, state: state))
    }

    @objc private func startOver() {
        pendingState = nil
        show(.start)
    }

    @objc private func pairTyped() {
        pair(code: codeField.stringValue.trimmingCharacters(in: .whitespaces))
    }

    private func pair(code: String) {
        // One pairing at a time, and none once this Mac is set up.
        guard step != .working, step != .done else { return }
        // Always named: a code is redeemed only with the host that minted it.
        let args = ["pair", code, "--url", baseURL ?? Self.defaultBase]
        let from = step
        show(.working)
        Task { @MainActor in
            do {
                _ = try await DariCLI.run(args, with: .dlink)
                codeField.stringValue = ""
                let status = try? await DariCLI.status()
                show(.done, email: status?.userEmail, hasPlans: status?.plans.isEmpty == false)
                onPaired?()
            } catch {
                show(from == .code ? .code : .start)
                let reason = error.localizedDescription
                message.stringValue = reason.prefix(1).uppercased() + reason.dropFirst()
                message.isHidden = false
                fit()
            }
        }
    }

    @objc private func addPlan() {
        close()
        onManage?()
    }

    @objc private func done() { close() }

    private static func newState() -> String {
        var bytes = [UInt8](repeating: 0, count: 24)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        return Data(bytes).base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }
}

/// Dari's colors (dari.dev and the Link pages): charcoal, bright secondary
/// text, hairline edges, one mint accent.
enum Theme {
    static let card = NSColor(srgbRed: 0x19 / 255, green: 0x19 / 255, blue: 0x1A / 255, alpha: 1)
    static let page = NSColor(srgbRed: 0x14 / 255, green: 0x14 / 255, blue: 0x15 / 255, alpha: 1)
    static let ink = NSColor(srgbRed: 0xED / 255, green: 0xED / 255, blue: 0xED / 255, alpha: 1)
    static let muted = NSColor(srgbRed: 0xB9 / 255, green: 0xB9 / 255, blue: 0xBD / 255, alpha: 1)
    static let faint = NSColor(srgbRed: 0x80 / 255, green: 0x80 / 255, blue: 0x87 / 255, alpha: 1)
    static let edge = NSColor(srgbRed: 0x40 / 255, green: 0x40 / 255, blue: 0x41 / 255, alpha: 1)
    /// A list's border and the rules between its rows.
    static let rule = NSColor(srgbRed: 0x30 / 255, green: 0x30 / 255, blue: 0x31 / 255, alpha: 1)
    static let warning = NSColor(srgbRed: 0xD6 / 255, green: 0xAD / 255, blue: 0x67 / 255, alpha: 1)
    /// A usage meter once full.
    static let full = NSColor(srgbRed: 0xD6 / 255, green: 0x45 / 255, blue: 0x48 / 255, alpha: 1)
    static let mint = NSColor(srgbRed: 0x8E / 255, green: 0xE6 / 255, blue: 0xBD / 255, alpha: 1)
    static let error = NSColor(srgbRed: 0xE6 / 255, green: 0x67 / 255, blue: 0x67 / 255, alpha: 1)
}

/// A full-width action, rounded like Link's buttons: filled for the main one,
/// outlined for the other.
final class ActionButton: NSButton {
    private let filled: Bool
    override var isEnabled: Bool { didSet { needsDisplay = true } }
    override var title: String { didSet { needsDisplay = true } }

    init(filled: Bool) {
        self.filled = filled
        super.init(frame: .zero)
        isBordered = false
        focusRingType = .none
        setButtonType(.momentaryChange)
        translatesAutoresizingMaskIntoConstraints = false
        heightAnchor.constraint(equalToConstant: 40).isActive = true
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        let shape = NSBezierPath(roundedRect: bounds.insetBy(dx: 0.5, dy: 0.5), xRadius: 6, yRadius: 6)
        if filled {
            let fill = isHighlighted ? Theme.ink.withAlphaComponent(0.85) : Theme.ink
            (isEnabled ? fill : fill.withAlphaComponent(0.4)).setFill()
            shape.fill()
        } else {
            Theme.ink.withAlphaComponent(isHighlighted ? 0.1 : 0.04).setFill()
            shape.fill()
            Theme.edge.setStroke()
            shape.stroke()
        }
        let text = NSAttributedString(string: title, attributes: [
            .font: NSFont.systemFont(ofSize: 14, weight: .medium),
            .foregroundColor: filled ? Theme.page : Theme.ink,
        ])
        let size = text.size()
        text.draw(at: NSPoint(x: bounds.midX - size.width / 2, y: bounds.midY - size.height / 2))
    }
}

/// The code field: a rounded input with the code large and spaced, centered
/// in its box (an NSTextField draws text from the top and clips a big font).
final class CodeField: NSView {
    let field = NSTextField()

    /// `code` is short and read letter by letter: large, spaced, and centered.
    init(placeholder: String, size: CGFloat, code: Bool = true) {
        super.init(frame: .zero)
        let font: NSFont = code ? .monospacedSystemFont(ofSize: size, weight: .medium) : .systemFont(ofSize: size)
        wantsLayer = true
        layer?.cornerRadius = 6
        layer?.borderWidth = 1
        layer?.borderColor = Theme.edge.cgColor
        layer?.backgroundColor = Theme.page.cgColor
        translatesAutoresizingMaskIntoConstraints = false
        field.isBezeled = false
        field.drawsBackground = false
        field.focusRingType = .none
        field.alignment = code ? .center : .left
        field.usesSingleLineMode = true
        field.cell?.isScrollable = true
        field.font = font
        field.textColor = Theme.ink
        // An attributed placeholder ignores the field's own alignment.
        let aligned = NSMutableParagraphStyle()
        aligned.alignment = field.alignment
        field.placeholderAttributedString = NSAttributedString(string: placeholder, attributes: [
            .paragraphStyle: aligned,
            .font: font,
            .foregroundColor: Theme.faint,
        ])
        field.translatesAutoresizingMaskIntoConstraints = false
        addSubview(field)
        NSLayoutConstraint.activate([
            heightAnchor.constraint(equalToConstant: size + 30),
            field.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 12),
            field.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -12),
            field.centerYAnchor.constraint(equalTo: centerYAnchor),
        ])
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    /// Mint edge while typing, as Link's inputs focus.
    func setFocused(_ focused: Bool) {
        layer?.borderColor = (focused ? Theme.mint : Theme.edge).cgColor
    }
}

#if DEBUG
extension PairWindowController {
    /// Every step of this window, with made-up data (Gallery.swift).
    func galleryScreens(_ shot: (String, String, NSWindow) -> Void) {
        guard let window else { return }
        show(.start); shot("setup-start", "Set Up", window)
        show(.waiting); shot("setup-browser", "Waiting For The Browser", window)
        show(.code); codeField.stringValue = "K7Q-4XP"; updateButton(); fit()
        shot("setup-code", "Confirm The Pairing Code", window)
        codeField.stringValue = ""; updateButton()
        shot("setup-code-empty", "Pairing Code, Empty", window)
        show(.working); shot("setup-working", "Setting Up", window)
        show(.done, email: "ada@example.com", hasPlans: false); shot("setup-done-no-plans", "Set Up, No Plans Yet", window)
        show(.done, email: "ada@example.com", hasPlans: true); shot("setup-done", "Set Up, With Plans", window)
        show(.start); message.stringValue = "That code expired. Get a new one."
        message.isHidden = false; fit(); shot("setup-error", "Pairing Failed", window)
    }
}
#endif
