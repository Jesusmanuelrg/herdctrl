// Keeps one herdctrl on a Mac: the one in Applications, and not a second one on the disk that it came on.
import AppKit

enum Place {
    static let me = Bundle.main.bundleURL
    static var name: String { me.lastPathComponent }

    // Where macOS runs an app from its disk image, it cannot write. That is the image itself, or a hidden look at it.
    static var onDisk: Bool { (try? me.resourceValues(forKeys: [.volumeIsReadOnlyKey]))?.volumeIsReadOnly == true }

    // install puts this app into Applications, unless the one there is as new, and gives the one to open.
    static func install() throws -> URL {
        let files = FileManager.default
        var folders = [URL(fileURLWithPath: "/Applications"), files.homeDirectoryForCurrentUser.appendingPathComponent("Applications")]
        if let has = folders.first(where: { version($0.appendingPathComponent(name)) != nil }) { folders = [has] }
        var problem: Error = CocoaError(.fileWriteNoPermission)
        for folder in folders {
            let place = folder.appendingPathComponent(name)
            if let there = version(place), there.compare(version(me) ?? "", options: .numeric) != .orderedAscending { return place }
            let next = folder.appendingPathComponent(".herdctrl-new-\(ProcessInfo.processInfo.processIdentifier).app")
            defer { try? files.removeItem(at: next) }
            do {
                try files.createDirectory(at: folder, withIntermediateDirectories: true)
                try files.copyItem(at: me, to: next)
                // Its owner has opened it already, so macOS need not ask again.
                try command("/usr/bin/xattr", "-dr", "com.apple.quarantine", next.path)
                try command("/usr/bin/codesign", "--verify", "--deep", "--strict", next.path)
                stop(place)
                if files.fileExists(atPath: place.path) { _ = try files.replaceItemAt(place, withItemAt: next) } else { try files.moveItem(at: next, to: place) }
                return place
            } catch { problem = error }
        }
        throw problem
    }

    // putAway closes the disk images that herdctrl came on, so that no second herdctrl is in the Finder.
    static func putAway() {
        for disk in FileManager.default.mountedVolumeURLs(includingResourceValuesForKeys: [.volumeIsReadOnlyKey], options: .skipHiddenVolumes) ?? [] {
            let app = disk.appendingPathComponent(name)
            guard disk.path.hasPrefix("/Volumes/"), (try? disk.resourceValues(forKeys: [.volumeIsReadOnlyKey]))?.volumeIsReadOnly == true,
                  let id = Bundle.main.bundleIdentifier, info(app)?["CFBundleIdentifier"] as? String == id else { continue }
            FileManager.default.unmountVolume(at: disk, options: [.allPartitionsAndEjectDisk, .withoutUI]) { _ in }
        }
    }

    // openAfterMe opens an app when this one is gone. Quiet means without its window.
    static func openAfterMe(_ app: URL, quiet: Bool) throws {
        let next = Process()
        next.executableURL = URL(fileURLWithPath: "/bin/sh")
        next.arguments = ["-c", "pid=$1; app=$2; shift 2; while kill -0 \"$pid\" 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open \"$app\" \"$@\"", "sh",
                          "\(ProcessInfo.processInfo.processIdentifier)", app.path] + (quiet ? ["--args", "--quiet"] : [])
        try next.run()
    }

    // Bundle remembers what it read, so this reads the file.
    private static func info(_ app: URL) -> NSDictionary? { NSDictionary(contentsOf: app.appendingPathComponent("Contents/Info.plist")) }
    private static func version(_ app: URL) -> String? { info(app)?["CFBundleShortVersionString"] as? String }

    // The one that runs from there finishes what it is doing first.
    private static func stop(_ place: URL) {
        let running = NSWorkspace.shared.runningApplications.filter { $0.bundleURL?.standardizedFileURL.path == place.path }
        for app in running { app.terminate() }
        let end = Date().addingTimeInterval(15)
        while running.contains(where: { !$0.isTerminated }), Date() < end { RunLoop.current.run(until: Date().addingTimeInterval(0.1)) }
    }

    private static func command(_ path: String, _ arguments: String...) throws {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: path)
        process.arguments = arguments
        process.standardError = FileHandle.nullDevice
        try process.run()
        process.waitUntilExit()
        if process.terminationStatus != 0 { throw CocoaError(.fileReadCorruptFile) }
    }
}
