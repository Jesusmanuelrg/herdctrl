import AppKit

// Grip is the top of the window, where people take hold of it. The page lies under the title bar and would keep the mouse to itself.
final class Grip: NSView {
    static let height: CGFloat = 36 // The page has nothing to press there before someone scrolls.

    static func add(to page: NSView) {
        let grip = Grip()
        grip.translatesAutoresizingMaskIntoConstraints = false
        page.addSubview(grip)
        NSLayoutConstraint.activate([
            grip.topAnchor.constraint(equalTo: page.topAnchor), grip.heightAnchor.constraint(equalToConstant: height),
            grip.leadingAnchor.constraint(equalTo: page.leadingAnchor), grip.trailingAnchor.constraint(equalTo: page.trailingAnchor),
        ])
    }

    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func mouseDown(with event: NSEvent) {
        guard event.clickCount == 2 else { window?.performDrag(with: event); return }
        // Twice does what the person chose for title bars in System Settings.
        switch UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick") {
        case "Minimize": window?.performMiniaturize(nil)
        case "None": break
        default: window?.performZoom(nil)
        }
    }
}
