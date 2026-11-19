import CoreServices
import Foundation

private struct BuildStamp: Equatable {
    let size: Int
    let modified: Date
}

@MainActor
private final class BuildWatcher {
    private let directory: URL
    private let command: [String]
    private var published: [String: BuildStamp] = [:]
    private var timer: Timer?
    private var retryDelay: TimeInterval = 15

    init(directory: URL, command: [String]) {
        self.directory = directory
        self.command = command
    }

    func schedule(after delay: TimeInterval = 2) {
        timer?.invalidate()
        timer = Timer.scheduledTimer(withTimeInterval: delay, repeats: false) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.publishChanges()
            }
        }
    }

    private func snapshot() -> [String: BuildStamp] {
        let keys: Set<URLResourceKey> = [.isRegularFileKey, .fileSizeKey, .contentModificationDateKey, .isSymbolicLinkKey]
        var result: [String: BuildStamp] = [:]
        guard let files = FileManager.default.enumerator(
            at: directory, includingPropertiesForKeys: Array(keys),
            options: [.skipsHiddenFiles, .skipsPackageDescendants]
        ) else { return result }
        for case let file as URL in files {
            if file.lastPathComponent.hasSuffix(".staging") {
                files.skipDescendants()
                continue
            }
            guard ["ipa", "apk", "aab"].contains(file.pathExtension.lowercased()),
                  let metadata = try? file.resourceValues(forKeys: keys),
                  metadata.isRegularFile == true, metadata.isSymbolicLink != true,
                  let size = metadata.fileSize, size > 0,
                  let modified = metadata.contentModificationDate else { continue }
            result[file.path] = BuildStamp(size: size, modified: modified)
        }
        return result
    }

    private func publishChanges() {
        let current = snapshot()
        let changed = current.keys.filter { current[$0] != published[$0] }.sorted()
        if changed.isEmpty {
            published = current
            return
        }

        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/python3")
        process.arguments = command + changed.flatMap { ["--file", $0] }
        do {
            try process.run()
            process.waitUntilExit()
            if process.terminationStatus == 0 {
                published = current
                retryDelay = 15
                return
            }
            print("Mobile package publication exited with status \(process.terminationStatus)")
        } catch {
            print("Could not start mobile package publication: \(error)")
        }
        schedule(after: retryDelay)
        retryDelay = min(retryDelay * 2, 120)
    }
}

let args = Array(CommandLine.arguments.dropFirst())
guard args.count >= 2 else {
    print("Usage: mobile-build-watch <build directory> <mobile-downloads.py> [publish arguments]")
    exit(2)
}
let directory = URL(fileURLWithPath: args[0], isDirectory: true)
let command = [args[1], "publish", directory.path] + Array(args.dropFirst(2))
private let watcher = BuildWatcher(directory: directory, command: command)
var context = FSEventStreamContext(
    version: 0, info: Unmanaged.passUnretained(watcher).toOpaque(),
    retain: nil, release: nil, copyDescription: nil
)
let callback: FSEventStreamCallback = { _, info, _, _, _, _ in
    guard let info else { return }
    MainActor.assumeIsolated {
        Unmanaged<BuildWatcher>.fromOpaque(info).takeUnretainedValue().schedule()
    }
}
guard let stream = FSEventStreamCreate(
    kCFAllocatorDefault, callback, &context, [directory.path] as CFArray,
    FSEventStreamEventId(kFSEventStreamEventIdSinceNow), 0.5,
    FSEventStreamCreateFlags(kFSEventStreamCreateFlagFileEvents)
) else {
    print("Could not create file-system event stream")
    exit(1)
}
FSEventStreamSetDispatchQueue(stream, .main)
guard FSEventStreamStart(stream) else {
    print("Could not start file-system event stream")
    exit(1)
}
watcher.schedule()
withExtendedLifetime(watcher) {
    RunLoop.main.run()
}
