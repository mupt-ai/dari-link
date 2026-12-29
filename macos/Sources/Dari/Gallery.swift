#if DEBUG
import AppKit
import DariCore

/// Draws every screen of the app to a folder of images, with made-up data and
/// no CLI or network call: `DARI_GALLERY=<folder> Dari`, in debug builds only.
@MainActor
enum Gallery {
    private static func status(paired: Bool, relay: String = "connected", paused: Bool = false, serving: String = "null", plans: String = "[]", limits: String = "{}") -> LinkStatus {
        try! LinkStatus(
            dari: Data(#"{"gateway":"running","device":{"id":"gw_1","name":"Ada’s MacBook Pro"},"plans":\#(plans),"local_limits":\#(limits)}"#.utf8),
            dlink: Data(#"{"paired":\#(paired),"paused":\#(paused),"relay":"\#(relay)","user_email":\#(paired ? #""ada@example.com""# : "null"),"serving":\#(serving)}"#.utf8))
    }

    private static func plan(_ id: String, _ provider: String, _ email: String, _ more: String = "") -> String {
        #"{"id":"\#(id)","provider":"\#(provider)","account_email":"\#(email)","needs_reconnect":false\#(more)}"#
    }

    private static let used = #","last_used_at":"\#(ISO8601DateFormatter().string(from: Date().addingTimeInterval(-720)))""#
    static let signedOut = status(paired: false, relay: "off")
    static let empty = status(paired: true)
    static let connecting = status(paired: true, relay: "connecting")
    static let paused = status(paired: true, relay: "off", paused: true)
    static let odd = status(paired: true, plans: "[" + plan("a", "openai_codex", "ada@example.com") + "," + plan("b", "meta_muse", "ada@example.com") + "]",
                            limits: #"{"b":[{"detail":"Usage unavailable"}]}"#)
    static let full = status(
        paired: true, serving: #"{"active":1}"#,
        plans: "[" + [
            plan("a", "anthropic_claude_code", "ada@example.com", used),
            plan("b", "openai_codex", "ada@example.com", #","sign_in":"codex""# + used),
            plan("c", "openai_codex", "ada@example.com", #","sign_in":"chatgpt","link_eligible":true"# + used),
        ].joined(separator: ",") + "]",
        limits: #"""
        {"a":[{"label":"5 Hour","percent_left":72,"even_left":55,"reset":"2h 10m","freshness":"fresh"},
              {"label":"Weekly","percent_left":38,"even_left":50,"reset":"3d 4h","freshness":"fresh"}],
         "b":[{"label":"Weekly","percent_left":8,"even_left":40,"reset":"2d 20h","freshness":"fresh"}]}
        """#)
    static let trouble = status(
        paired: true, relay: "off",
        plans: "[" + [
            plan("a", "anthropic_claude_code", "ada@example.com").replacingOccurrences(of: #""needs_reconnect":false"#, with: #""needs_reconnect":true"#),
            plan("b", "xai_grok", "ada@example.com", #","unavailable_until":"2099-01-01T00:00:00Z""#),
            plan("c", "openai_codex", "ada@example.com", #","sign_in":"chatgpt","link_eligible":true"#),
        ].joined(separator: ",") + "]",
        limits: #"{"b":[{"label":"Weekly","percent_left":0,"reset":"1d 2h","freshness":"fresh"}]}"#)

    static func run(to dir: URL) -> Never {
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.appearance = NSAppearance(named: .darkAqua)
        if let icon = Bundle.main.url(forResource: "AppIcon", withExtension: "icns") { app.applicationIconImage = NSImage(contentsOf: icon) }
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        var index: [[String: String]] = []
        func save(_ rep: NSBitmapImageRep, _ id: String, _ title: String) {
            try! rep.representation(using: .png, properties: [:])!.write(to: dir.appendingPathComponent(id + ".png"))
            index.append(["id": id, "title": title])
        }
        // The frame view, so the window's own buttons are in the picture.
        func shot(_ id: String, _ title: String, _ window: NSWindow) {
            window.contentView?.layoutSubtreeIfNeeded()
            RunLoop.main.run(until: Date().addingTimeInterval(0.05))
            guard let view = window.contentView?.superview ?? window.contentView else { return }
            let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(view.bounds.width * 2), pixelsHigh: Int(view.bounds.height * 2),
                                       bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                       colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
            rep.size = view.bounds.size
            NSGraphicsContext.saveGraphicsState()
            NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
            (window.backgroundColor ?? .windowBackgroundColor).setFill()
            view.bounds.fill()
            NSGraphicsContext.restoreGraphicsState()
            view.cacheDisplay(in: view.bounds, to: rep)
            save(rep, id, title)
        }
        app.finishLaunching()
        let delegate = AppDelegate()
        delegate.galleryScreens(shot) { id, title, alert in
            // Its background is drawn by the window server, so it is shown a moment.
            alert.icon = app.applicationIconImage
            alert.layout()
            alert.window.center()
            alert.window.orderFrontRegardless()
            RunLoop.main.run(until: Date().addingTimeInterval(0.4))
            if let image = CGWindowListCreateImage(.null, .optionIncludingWindow, CGWindowID(alert.window.windowNumber), [.boundsIgnoreFraming, .bestResolution]) {
                save(NSBitmapImageRep(cgImage: image), id, title)
            }
            alert.window.orderOut(nil)
        }
        for (id, title, status) in [
            ("menu-starting", "Menu, Starting", nil), ("menu-signed-out", "Menu, Signed Out", signedOut),
            ("menu-connecting", "Menu, Connecting", connecting), ("menu-online", "Menu, Online", full),
            ("menu-paused", "Menu, Paused", paused), ("menu-offline", "Menu, Offline", trouble),
        ] as [(String, String, LinkStatus?)] {
            let menu = delegate.galleryMenu(status)
            // A menu runs its own loop while open, so a timer in it takes the picture.
            let timer = Timer(timeInterval: 0.4, repeats: false) { _ in
                MainActor.assumeIsolated {
                    let mine = (CGWindowListCopyWindowInfo([.optionOnScreenOnly], kCGNullWindowID) as? [[String: Any]] ?? []).filter {
                        $0[kCGWindowOwnerPID as String] as? Int32 == getpid() && ($0[kCGWindowLayer as String] as? Int ?? 0) >= 101
                    }
                    if let id0 = mine.first?[kCGWindowNumber as String] as? CGWindowID,
                       let image = CGWindowListCreateImage(.null, .optionIncludingWindow, id0, [.boundsIgnoreFraming, .bestResolution]) {
                        save(NSBitmapImageRep(cgImage: image), id, title)
                    } else { print("no picture of", id) }
                    menu.cancelTrackingWithoutAnimation()
                }
            }
            RunLoop.main.add(timer, forMode: .eventTracking)
            menu.popUp(positioning: nil, at: NSPoint(x: 200, y: 700), in: nil)
        }
        try! JSONSerialization.data(withJSONObject: index, options: [.prettyPrinted]).write(to: dir.appendingPathComponent("index.json"))
        print("drew", index.count, "screens")
        exit(0)
    }
}
#endif
