// The Mac app: a menu bar item, a window and notifications around the herdctrl command that it carries.
import AppKit
import ServiceManagement
import UserNotifications
import WebKit

struct Seen: Decodable {
    struct Agent: Decodable { let Title: String; let Percent: Double; let Problem: String; let Looking: Bool? }
    struct Alert: Decodable { let ID: String; let Title: String; let Body: String }
    let Agents: [Agent]?
    let Alerts: [Alert]?
}

@main
final class App: NSObject, NSApplicationDelegate, NSMenuDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler, UNUserNotificationCenterDelegate {
    private var item: NSStatusItem!
    private var window: NSWindow?
    private var page: URL?
    private var herdctrl: Process?
    private var parent = Pipe()
    private var seen = Seen(Agents: nil, Alerts: nil)
    private var quitting = false
    private var invitation: String? // a herdctrl://join/ link that waits for the page

    static func main() {
        let app = NSApplication.shared
        let me = App()
        app.delegate = me
        app.setActivationPolicy(.accessory)
        withExtendedLifetime(me) { app.run() }
    }

    func applicationDidFinishLaunching(_ note: Notification) {
        if Place.onDisk { return moveIn() }
        Place.putAway()
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        item.button?.image = sheep()
        item.menu = NSMenu()
        item.menu?.delegate = self
        NSApp.mainMenu = editMenu()
        UNUserNotificationCenter.current().delegate = self
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
        // Someone who opens herdctrl wants to see it. A login or a new version is no reason to show a window.
        let event = NSAppleEventManager.shared().currentAppleEvent
        let login = event?.paramDescriptor(forKeyword: AEKeyword(keyAEPropData))?.enumCodeValue == OSType(keyAELaunchedAsLogInItem)
        if !login && !CommandLine.arguments.contains("--quiet") { open() }
        start()
        watchFromLogin()
        Timer.scheduledTimer(withTimeInterval: 5, repeats: true) { [weak self] _ in self?.refresh() }
    }

    // It can only notice that an agent ran out while it runs. So it asks macOS once to open it at login, and macOS tells the
    // person. Whoever switches that off, here or in System Settings, is not asked again.
    private func watchFromLogin() {
        guard !UserDefaults.standard.bool(forKey: "login") else { return }
        if SMAppService.mainApp.status != .enabled { do { try SMAppService.mainApp.register() } catch { return } }
        UserDefaults.standard.set(true, forKey: "login")
    }

    private func start() {
        let process = Process(), out = Pipe()
        process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/herdctrl")
        process.arguments = ["app", "--open=false"]
        process.environment = ProcessInfo.processInfo.environment.merging(["HERDCTRL_PARENT": "1"]) { $1 }
        process.standardOutput = out
        process.standardInput = parent
        var text = ""
        out.fileHandleForReading.readabilityHandler = { [weak self] file in
            let data = file.availableData
            if data.isEmpty { file.readabilityHandler = nil; return }
            DispatchQueue.main.async {
                guard let self, self.page == nil else { return }
                text += String(decoding: data, as: UTF8.self)
                guard let end = text.firstIndex(of: "\n") else { return }
                self.page = URL(string: String(text[..<end]))
                if let window = self.window { self.load(in: window) }
                self.refresh()
            }
        }
        process.terminationHandler = { [weak self] _ in
            DispatchQueue.main.async {
                guard let self, !self.quitting else { return }
                if process.terminationStatus == 75 { return self.startNew() }
                // When another herdctrl already watches, this one ends at once and its address stays valid.
                if self.page == nil { self.failed() } else if process.terminationStatus != 0 { self.page = nil; self.failed() }
            }
        }
        do { try process.run(); herdctrl = process } catch { failed() }
    }

    // herdctrl put a new version of this app in its place, so that one starts when this one is gone.
    private func startNew() {
        do { try Place.openAfterMe(Bundle.main.bundleURL, quiet: !NSApp.isActive); NSApp.terminate(nil) } catch { failed() }
    }

    // herdctrl was opened on the disk that it came on.
    private func moveIn() {
        quitting = true
        do { try Place.openAfterMe(Place.install(), quiet: false) } catch { tell("Drag herdctrl into Applications", "Then open it there. It could not go there by itself.") }
        NSApp.terminate(nil)
    }

    private func failed() {
        let alert = NSAlert()
        alert.messageText = "herdctrl stopped working"
        alert.informativeText = "Start it again? Until it runs, no task goes out or comes back. Your projects stay as they are."
        alert.addButton(withTitle: "Start again")
        alert.addButton(withTitle: "Quit")
        NSApp.activate(ignoringOtherApps: true)
        if alert.runModal() == .alertFirstButtonReturn { start() } else { NSApp.terminate(nil) }
    }

    private func request(_ path: String) -> URLRequest? {
        guard let page, let key = page.fragment, let url = URL(string: path, relativeTo: page) else { return nil }
        var request = URLRequest(url: url, timeoutInterval: 10)
        request.setValue(key, forHTTPHeaderField: "X-Herdctrl-Key")
        return request
    }

    private func refresh() {
        guard let request = request("/view") else { return }
        URLSession.shared.dataTask(with: request) { [weak self] data, _, _ in
            guard let data, let view = try? JSONDecoder().decode(Seen.self, from: data) else { return }
            DispatchQueue.main.async { self?.show(view) }
        }.resume()
    }

    private func show(_ view: Seen) {
        seen = view
        let alerts = view.Alerts ?? []
        item.button?.title = alerts.isEmpty ? "" : " \(alerts.count)"
        var told = UserDefaults.standard.stringArray(forKey: "told") ?? []
        for alert in alerts where !told.contains(alert.ID) {
            told.append(alert.ID)
            let content = UNMutableNotificationContent()
            content.title = alert.Title
            content.body = alert.Body
            content.sound = .default
            UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: alert.ID, content: content, trigger: nil))
        }
        UserDefaults.standard.set(Array(told.suffix(500)), forKey: "told")
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        for agent in seen.Agents ?? [] where agent.Problem.isEmpty && agent.Looking != true {
            menu.addItem(withTitle: "\(agent.Title): \(Int(max(0, 100 - agent.Percent)))% of your week left", action: nil, keyEquivalent: "")
        }
        for alert in (seen.Alerts ?? []).prefix(5) { add(menu, "\(alert.Title): \(alert.Body)", #selector(open)) }
        menu.addItem(.separator())
        add(menu, "Open herdctrl", #selector(open), "o")
        add(menu, "Open at Login", #selector(toggleLogin)).state = SMAppService.mainApp.status == .enabled ? .on : .off
        menu.addItem(.separator())
        add(menu, "Remove herdctrl…", #selector(remove))
        menu.addItem(withTitle: "Quit herdctrl", action: #selector(NSApplication.terminate), keyEquivalent: "q")
    }

    @discardableResult
    private func add(_ menu: NSMenu, _ title: String, _ action: Selector, _ key: String = "") -> NSMenuItem {
        let entry = menu.addItem(withTitle: title, action: action, keyEquivalent: key)
        entry.target = self
        return entry
    }

    // Without this menu, the usual copy and paste keys do nothing in the window.
    private func editMenu() -> NSMenu {
        let bar = NSMenu(), main = NSMenuItem(), edit = NSMenuItem()
        main.submenu = NSMenu()
        main.submenu?.addItem(withTitle: "Close Window", action: #selector(NSWindow.performClose), keyEquivalent: "w")
        main.submenu?.addItem(withTitle: "Quit herdctrl", action: #selector(NSApplication.terminate), keyEquivalent: "q")
        edit.submenu = NSMenu(title: "Edit")
        edit.submenu?.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        edit.submenu?.addItem(withTitle: "Cut", action: #selector(NSText.cut), keyEquivalent: "x")
        edit.submenu?.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.submenu?.addItem(withTitle: "Paste", action: #selector(NSText.paste), keyEquivalent: "v")
        edit.submenu?.addItem(withTitle: "Select All", action: #selector(NSText.selectAll), keyEquivalent: "a")
        bar.items = [main, edit]
        return bar
    }

    @objc private func toggleLogin() {
        do {
            if SMAppService.mainApp.status == .enabled { try SMAppService.mainApp.unregister() } else { try SMAppService.mainApp.register() }
        } catch { NSAlert(error: error).runModal() }
    }

    // The Trash runs no code of ours, so an app that is only dragged there leaves a key on GitHub. This takes back everything first.
    @objc private func remove() {
        guard !quitting else { return }
        run(["uninstall", "--check"]) { [weak self] _, lost in
            guard let self, !self.quitting else { return }
            let alert = NSAlert()
            alert.alertStyle = .warning
            alert.messageText = "Remove herdctrl from this Mac?"
            alert.informativeText = "This deletes your herdctrl key from GitHub, your invitations and tasks from your projects' remotes, the herdctrl skill from your agents, and the app with its settings. Your projects stay as they are." + (lost.isEmpty ? "" : "\n\nThis goes too:\n" + lost)
            alert.addButton(withTitle: "Remove")
            alert.addButton(withTitle: "Cancel")
            alert.showsSuppressionButton = true
            alert.suppressionButton?.title = "Keep my key, people and copies of tasks for later"
            NSApp.activate(ignoringOtherApps: true)
            guard alert.runModal() == .alertFirstButtonReturn else { return }
            self.quitting = true
            self.window?.orderOut(nil)
            self.item.button?.appearsDisabled = true
            try? self.parent.fileHandleForWriting.close()
            self.run(["uninstall", "--yes"] + (alert.suppressionButton?.state == .on ? ["--keep"] : [])) { ok, said in self.removed(ok, said) }
        }
    }

    private func removed(_ ok: Bool, _ said: String) {
        let link = "/usr/local/bin/herdctrl"
        var left = said.components(separatedBy: "This is left:\n").dropFirst().joined()
        if (try? FileManager.default.destinationOfSymbolicLink(atPath: link))?.hasPrefix(Bundle.main.bundlePath) == true { left += "\nThe command. Run: sudo rm \(link)" }
        guard ok else {
            tell("herdctrl was not removed", said.components(separatedBy: "herdctrl: ").last ?? said)
            quitting = false
            item.button?.appearsDisabled = false
            page = nil
            parent = Pipe()
            return start()
        }
        try? SMAppService.mainApp.unregister()
        let id = Bundle.main.bundleIdentifier ?? "dev.herdctrl.app"
        UserDefaults.standard.removePersistentDomain(forName: id)
        if let library = FileManager.default.urls(for: .libraryDirectory, in: .userDomainMask).first {
            for name in ["Caches/\(id)", "HTTPStorages/\(id)", "WebKit/\(id)", "Saved Application State/\(id).savedState"] {
                try? FileManager.default.removeItem(at: library.appendingPathComponent(name))
            }
        }
        NSWorkspace.shared.recycle([Bundle.main.bundleURL]) { [weak self] _, problem in
            DispatchQueue.main.async {
                if problem != nil { left += "\nThe app. Move it from Applications to the Trash." }
                if left.isEmpty { self?.tell("herdctrl is removed", "Nothing of it is left on GitHub, on your remotes or in your agents.") } else { self?.tell("herdctrl is removed, except for this", left.trimmingCharacters(in: .whitespacesAndNewlines)) }
                NSApp.terminate(nil)
            }
        }
    }

    private func tell(_ title: String, _ text: String) {
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = text
        NSApp.activate(ignoringOtherApps: true)
        alert.runModal()
    }

    // run calls the herdctrl command once and gives what it said.
    private func run(_ arguments: [String], then: @escaping (Bool, String) -> Void) {
        let process = Process(), out = Pipe()
        process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/herdctrl")
        process.arguments = arguments
        process.standardOutput = out
        process.standardError = out
        process.standardInput = FileHandle.nullDevice
        DispatchQueue.global().async {
            do { try process.run() } catch { return DispatchQueue.main.async { then(false, error.localizedDescription) } }
            let said = String(decoding: out.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
            process.waitUntilExit()
            DispatchQueue.main.async { then(process.terminationStatus == 0, said.trimmingCharacters(in: .whitespacesAndNewlines)) }
        }
    }

    @objc private func open() {
        if window == nil {
            let made = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 720, height: 760), styleMask: [.fullSizeContentView, .titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
            made.title = "herdctrl"
            made.titleVisibility = .hidden
            made.titlebarAppearsTransparent = true
            made.isReleasedWhenClosed = false
            made.minSize = NSSize(width: 420, height: 420)
            made.delegate = self
            made.center()
            made.setFrameAutosaveName("herdctrl")
            window = made
            load(in: made)
        }
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        window?.makeKeyAndOrderFront(nil)
    }

    private func load(in window: NSWindow) {
        guard let page else { return }
        let settings = WKWebViewConfiguration()
        settings.websiteDataStore = .nonPersistent()
        // The page asks the Mac for what a browser cannot do: the share sheet, the clipboard and a folder.
        settings.userContentController.add(self, name: "herdctrl")
        let web = WKWebView(frame: .zero, configuration: settings)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.underPageBackgroundColor = .textBackgroundColor
        window.contentView = web
        Grip.add(to: web)
        web.load(URLRequest(url: page))
    }

    func windowWillClose(_ note: Notification) { NSApp.setActivationPolicy(.accessory) }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let body = message.body as? [String: String], let web = message.webView else { return }
        let text = body["text"] ?? ""
        switch body["do"] {
        case "copy":
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
        case "share":
            let names: [String: NSSharingService.Name] = ["messages": .composeMessage, "mail": .composeEmail, "airdrop": .sendViaAirDrop]
            guard let name = names[body["via"] ?? ""], let service = NSSharingService(named: name) else { return }
            service.subject = body["subject"]
            // Over AirDrop the link itself goes, so it opens herdctrl on the other Mac.
            let items: [Any] = name == .sendViaAirDrop ? [URL(string: body["link"] ?? "") ?? text] : [text]
            if service.canPerform(withItems: items) { service.perform(withItems: items) } else { NSSound.beep() }
        case "folder":
            guard let window else { return }
            let panel = NSOpenPanel()
            panel.canChooseDirectories = true
            panel.canChooseFiles = false
            panel.prompt = "Add"
            panel.message = "Choose the folder of a git checkout."
            panel.beginSheetModal(for: window) { answer in
                guard answer == .OK, let path = panel.url?.path, let data = try? JSONSerialization.data(withJSONObject: [path]),
                      let json = String(data: data, encoding: .utf8) else { return }
                web.evaluateJavaScript("herdctrlFolder(\(json)[0])")
            }
        case "remove":
            remove()
        default:
            break
        }
    }

    // A herdctrl:// link opens the window, and the page asks whether to accept the invitation.
    func application(_ app: NSApplication, open urls: [URL]) {
        guard let url = urls.first(where: { $0.scheme == "herdctrl" }) else { return }
        invitation = url.absoluteString
        open()
        deliver()
    }

    private func deliver() {
        guard let invitation, let web = window?.contentView as? WKWebView, web.url != nil, !web.isLoading,
              let data = try? JSONSerialization.data(withJSONObject: [invitation]), let text = String(data: data, encoding: .utf8) else { return }
        self.invitation = nil
        web.evaluateJavaScript("herdctrlJoin(\(text)[0])")
    }

    func webView(_ web: WKWebView, didFinish navigation: WKNavigation!) { deliver() }

    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool { Place.putAway(); open(); return false }

    func applicationWillTerminate(_ note: Notification) {
        quitting = true
        try? parent.fileHandleForWriting.close() // herdctrl finishes what it is doing, then stops.
    }

    func webView(_ web: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        // A link opens in the browser, and only when the person clicks it. They are GitHub's and the one to the dashboard.
        if action.navigationType == .linkActivated, let url = action.request.url, url.scheme == "https" {
            NSWorkspace.shared.open(url)
            return decisionHandler(.cancel)
        }
        decisionHandler(action.request.url?.host == page?.host && action.request.url?.port == page?.port ? .allow : .cancel)
    }

    func webView(_ web: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "Continue")
        alert.addButton(withTitle: "Cancel")
        guard let window else { return completionHandler(false) }
        alert.beginSheetModal(for: window) { completionHandler($0 == .alertFirstButtonReturn) }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse, withCompletionHandler done: @escaping () -> Void) {
        DispatchQueue.main.async { self.open(); done() }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent note: UNNotification, withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void) {
        done([.banner, .sound])
    }
}

// The sheep of the icon, for the menu bar. As a template it is dark on a light bar and light on a dark one, so its wool is
// fainter than its head and legs.
func sheep() -> NSImage {
    let rows = ["....wwwwwww.....", "..wwwwwwwwwww...", ".wwwwwwwwwww##..", ".wwwwwwwwww####.", "wwwwwwwwwww#.###", ".wwwwwwwwww####.",
                ".wwwwwwwwwwww#..", "..wwwwwwwwww....", "...##.....##....", "...##.....##....", "...##.....##...."]
    let image = NSImage(size: NSSize(width: 16, height: 11), flipped: true) { _ in
        for (y, row) in rows.enumerated() {
            for (x, cell) in row.enumerated() where cell != "." {
                NSColor.black.withAlphaComponent(cell == "w" ? 0.45 : 1).setFill()
                NSRect(x: x, y: y, width: 1, height: 1).fill()
            }
        }
        return true
    }
    image.isTemplate = true
    image.accessibilityDescription = "herdctrl"
    return image
}
