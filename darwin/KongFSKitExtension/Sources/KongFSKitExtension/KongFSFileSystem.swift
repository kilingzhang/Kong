import ExtensionFoundation
import FSKit
import Foundation
import os

@available(macOS 15.4, *)
@main
struct KongFSKitExtensionMain: UnaryFileSystemExtension {
    let fileSystem = KongUnaryFS()
}

@available(macOS 15.4, *)
private func posixError(_ code: Int32) -> NSError {
    NSError(domain: NSPOSIXErrorDomain, code: Int(code))
}

#if KONGFS_TRACE
private let traceLog = OSLog(subsystem: "app.kong.fskit", category: "fs")

/// Records which operation the kernel asks for and for which path. Only a
/// build made with -D KONGFS_TRACE has it: a release does not log the paths
/// of a workspace.
private func trace(_ operation: String, _ path: String) {
    os_log("kongfs %{public}s %{public}s", log: traceLog, type: .debug, operation, path)
}
#endif

@available(macOS 15.4, *)
final class KongUnaryFS: FSUnaryFileSystem, FSUnaryFileSystemOperations {
    func probeResource(resource: FSResource, replyHandler reply: @escaping (FSProbeResult?, Error?) -> Void) {
        if #available(macOS 26.0, *), let urlRes = resource as? FSGenericURLResource,
           urlRes.url.scheme == "kongws" {
            let volID = FSVolume.Identifier(uuid: UUID())
            reply(.usable(name: "Kong Remote Workspace", containerID: FSContainerIdentifier(uuid: volID.uuid)), nil)
            return
        }
        reply(.notRecognized, nil)
    }

    func loadResource(resource: FSResource, options: FSTaskOptions, replyHandler reply: @escaping (FSVolume?, Error?) -> Void) {
        if #available(macOS 26.0, *), let urlRes = resource as? FSGenericURLResource,
           urlRes.url.scheme == "kongws" {
            containerStatus = .ready
            guard let host = urlRes.url.host, !host.isEmpty,
                  let port = urlRes.url.port, port > 0, port <= 65535 else {
                reply(nil, posixError(EINVAL))
                return
            }
            let token = URLComponents(url: urlRes.url, resolvingAgainstBaseURL: false)?
                .queryItems?.first(where: { $0.name == "token" })?.value ?? ""
            do {
                let bridge = try SocketBridgeClient(host: host, port: UInt16(port), token: token)
                if #available(macOS 27.0, *) {
                    reply(KongFSCoherentVolume(bridge: bridge), nil)
                } else {
                    reply(KongFSOpenCloseVolume(bridge: bridge), nil)
                }
                return
            } catch {
                reply(nil, error)
                return
            }
        }
        reply(nil, posixError(ENOTSUP))
    }

    func unloadResource(resource: FSResource, options: FSTaskOptions, replyHandler reply: @escaping ((Error?) -> Void)) {
        reply(nil)
    }
}

/// One path of the mounted workspace. FSKit identifies an item by the fileID
/// in its attributes, so the same path must keep the same item for as long as
/// it exists; otherwise the kernel takes one file for two.
@available(macOS 15.4, *)
final class KongFSItem: FSItem {
    let itemID: FSItem.Identifier

    private let stateLock = NSLock()
    private var storedRelPath: String
    private var storedParentID: FSItem.Identifier
    private var storedIsDirectory: Bool
    private var storedOrphaned = false
    private var storedRefreshSize: Int64?

    // FSKit numbers each attribute set of an item to keep the newest one, so
    // the attributes of one item are always built while this is held.
    let attributesLock = NSLock()

    var relPath: String {
        stateLock.lock()
        defer { stateLock.unlock() }
        return storedRelPath
    }

    var parentID: FSItem.Identifier {
        stateLock.lock()
        defer { stateLock.unlock() }
        return storedParentID
    }

    var isDirectory: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return storedIsDirectory
    }

    /// True once the path of this item no longer stands for it, because the
    /// item was removed or another file was renamed onto it. The kernel can
    /// still hold the item for a descriptor that was open at the time.
    var isOrphaned: Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return storedOrphaned
    }

    init(relPath: String, itemID: FSItem.Identifier, parentID: FSItem.Identifier, isDirectory: Bool) {
        self.storedRelPath = relPath
        self.itemID = itemID
        self.storedParentID = parentID
        self.storedIsDirectory = isDirectory
        super.init()
    }

    func noteKind(_ kind: String) {
        stateLock.lock()
        storedIsDirectory = kind == "dir"
        stateLock.unlock()
    }

    func noteOrphaned() {
        stateLock.lock()
        storedOrphaned = true
        stateLock.unlock()
    }

    /// Remembers the file size a refresh request announced.
    func announceRefresh(size: Int64) {
        stateLock.lock()
        storedRefreshSize = size
        stateLock.unlock()
    }

    /// The size request that belongs to the refresh announced for this item,
    /// when it is the next size request and asks for the announced size. The
    /// announcement is dropped either way: a later request from a program is
    /// never taken for the refresh, and a refresh is never mistaken for one.
    func takeRefreshSize(matching requested: Int64) -> Int64? {
        stateLock.lock()
        defer { stateLock.unlock() }
        guard let size = storedRefreshSize else { return nil }
        storedRefreshSize = nil
        return size == requested ? size : nil
    }

    /// Renames the item, and every item below it when it is a directory.
    func move(toRelPath newRelPath: String, parentID newParentID: FSItem.Identifier) {
        stateLock.lock()
        storedRelPath = newRelPath
        storedParentID = newParentID
        stateLock.unlock()
    }
}

/// A workspace directory served by kongd over the loopback bridge.
///
/// File operations run on a concurrent queue and answer through their reply
/// handler, so one request waiting for the workspace host does not hold up
/// the others.
@available(macOS 15.4, *)
class KongFSVolume: FSVolume, FSVolume.Operations, FSVolume.ReadWriteOperations {
    /// How many pieces of one write travel at once, half of the bridge's
    /// connections.
    private static let writesAtOnce = 4
    fileprivate static let workQueue = DispatchQueue(label: "app.kong.fskit.operations", attributes: .concurrent)

    let bridge: SocketBridgeClient
    private let rootItem: KongFSItem
    private var nextID: UInt64 = 3
    private let lock = NSLock()
    private var items: [String: KongFSItem] = [:]

    var maximumLinkCount: Int { 1 }
    var maximumNameLength: Int { 255 }
    var maximumFileSize: UInt64 { UInt64(Int64.max) }
    var restrictsOwnershipChanges: Bool { true }
    var truncatesLongNames: Bool { false }

    init(bridge: SocketBridgeClient) {
        self.bridge = bridge
        self.rootItem = KongFSItem(relPath: ".", itemID: .rootDirectory, parentID: .parentOfRoot, isDirectory: true)
        let vid = FSVolume.Identifier(uuid: UUID())
        super.init(volumeID: vid, volumeName: FSFileName(string: "KongWorkspace"))
        items["."] = rootItem
    }

    deinit {
        bridge.shutdown()
    }

    var supportedVolumeCapabilities: FSVolume.SupportedCapabilities {
        let caps = FSVolume.SupportedCapabilities()
        caps.supportsSymbolicLinks = true
        caps.caseFormat = .sensitive
        caps.supportsHiddenFiles = true
        return caps
    }

    var volumeStatistics: FSStatFSResult {
        let res = FSStatFSResult(fileSystemTypeName: "kongws")
        res.blockSize = 4096
        res.ioSize = 65536
        res.totalBlocks = 16_777_216
        res.availableBlocks = 8_388_608
        res.freeBlocks = 8_388_608
        res.totalFiles = 1_000_000
        res.freeFiles = 999_000
        return res
    }

    fileprivate static func childPath(_ parent: String, _ name: String) -> String {
        parent == "." ? name : "\(parent)/\(name)"
    }

    fileprivate static func itemType(_ kind: String) -> FSItem.ItemType {
        switch kind {
        case "dir": return .directory
        case "symlink": return .symlink
        default: return .file
        }
    }

    fileprivate static func milliseconds(_ ts: timespec) -> Int64 {
        Int64(ts.tv_sec) * 1000 + Int64(ts.tv_nsec) / 1_000_000
    }

    /// The modification time that asks this file system to look at the file
    /// again instead of setting a time. macOS 26 keeps what it cached for a
    /// file until a set-attributes reply reports a different modification
    /// time, and it has no other way to learn that the workspace host
    /// changed the file. kongd sets this time on a file the host changed and
    /// then the size it just read from the host; the reply to the size
    /// reports this time, so that the kernel asks for the file again, and
    /// nothing reaches the host.
    fileprivate static let refreshModifySeconds: Int64 = 2_147_483_000
    fileprivate static let refreshModifyNanoseconds: Int64 = 123_456_000
    fileprivate static let refreshModifyTime = timespec(
        tv_sec: Int(refreshModifySeconds), tv_nsec: Int(refreshModifyNanoseconds))
    fileprivate static let refreshSizeBaseSeconds = 2_100_000_000

    /// The size a refresh request carries in its access time, so that the
    /// size request which follows is known to be part of the refresh. The
    /// milliseconds of the access time are the size in bytes.
    fileprivate static func refreshSize(_ accessTime: timespec) -> Int64? {
        guard accessTime.tv_sec >= refreshSizeBaseSeconds, accessTime.tv_nsec >= 0, accessTime.tv_nsec < 1_000_000_000 else {
            return nil
        }
        return Int64(accessTime.tv_sec - refreshSizeBaseSeconds) * 1_000 + Int64(accessTime.tv_nsec) / 1_000_000
    }

    /// The time the workspace host reported, kept to the millisecond. Build
    /// tools compare file times to decide what changed, and a file written
    /// twice inside one second must not carry the same time twice.
    fileprivate static func time(fromMilliseconds ms: Int64) -> timespec {
        var seconds = ms / 1000
        var remainder = ms % 1000
        if remainder < 0 {
            seconds -= 1
            remainder += 1000
        }
        return timespec(tv_sec: Int(seconds), tv_nsec: Int(remainder) * 1_000_000)
    }

    fileprivate static func invalidDirectoryCookie() -> NSError {
        NSError(domain: FSKitErrorDomain, code: FSError.Code.invalidDirectoryCookie.rawValue)
    }

    /// Returns the item that stands for relPath, creating it on first use.
    /// A directory stays registered for the life of the mount, so a lookup of
    /// ".." always finds the item that already stands for the parent.
    private func cachedItem(relPath: String, parentID: FSItem.Identifier, kind: String? = nil) -> KongFSItem {
        lock.lock()
        defer { lock.unlock() }
        if let existing = items[relPath] {
            if let kind = kind {
                existing.noteKind(kind)
            }
            return existing
        }
        let id = nextID
        nextID += 1
        let item = KongFSItem(
            relPath: relPath,
            itemID: FSItem.Identifier(rawValue: id) ?? .invalid,
            parentID: parentID,
            isDirectory: kind == "dir"
        )
        items[relPath] = item
        return item
    }

    private func parentItem(of item: KongFSItem) -> KongFSItem {
        let path = item.relPath
        guard let slash = path.lastIndex(of: "/") else {
            return rootItem
        }
        lock.lock()
        defer { lock.unlock() }
        return items[String(path[..<slash])] ?? rootItem
    }

    /// Forgets relPath and everything below it, for an item that was removed
    /// or replaced on the workspace host, and notes that those items are no
    /// longer at their paths.
    private func forget(_ relPath: String) {
        lock.lock()
        defer { lock.unlock() }
        let prefix = relPath + "/"
        for path in items.keys.filter({ $0 == relPath || $0.hasPrefix(prefix) }) {
            items.removeValue(forKey: path)?.noteOrphaned()
        }
    }

    private func makeAttrs(
        from wire: WSFSStatWire, of item: KongFSItem, wanted wantedAttributes: FSItem.Attribute? = nil,
        modifyTime: timespec? = nil
    ) -> FSItem.Attributes {
        item.attributesLock.lock()
        defer { item.attributesLock.unlock() }

        let attrs = FSItem.Attributes()
        let wanted: (FSItem.Attribute) -> Bool = { attribute in
            guard let wantedAttributes else { return true }
            return wantedAttributes.contains(attribute)
        }
        let size = UInt64(max(wire.size, 0))
        if wanted(.fileID) { attrs.fileID = item.itemID }
        if wanted(.parentID) { attrs.parentID = item.parentID }
        if wanted(.size) { attrs.size = size }
        if wanted(.allocSize) { attrs.allocSize = (size + 4095) & ~4095 }
        if wanted(.mode) { attrs.mode = wire.mode != 0 ? wire.mode : (wire.kind == "dir" ? 0o755 : 0o644) }
        if wanted(.linkCount) { attrs.linkCount = 1 }
        if wanted(.flags) { attrs.flags = 0 }
        if wanted(.type) {
            switch wire.kind {
            case "dir": attrs.type = .directory
            case "symlink": attrs.type = .symlink
            default: attrs.type = .file
            }
        }
        let modified = modifyTime ?? Self.time(fromMilliseconds: wire.mod_time_unix_ms)
        let accessed = Self.time(fromMilliseconds: wire.access_time_unix_ms ?? wire.mod_time_unix_ms)
        if wanted(.modifyTime) { attrs.modifyTime = modified }
        if wanted(.changeTime) { attrs.changeTime = modified }
        if wanted(.accessTime) { attrs.accessTime = accessed }
        if wanted(.addedTime) { attrs.addedTime = modified }
        return attrs
    }

    func activate(options: FSTaskOptions, replyHandler reply: @escaping (FSItem?, Error?) -> Void) {
        reply(rootItem, nil)
    }

    func deactivate(options: FSDeactivateOptions, replyHandler reply: @escaping (Error?) -> Void) {
        reply(nil)
    }

    func mount(options: FSTaskOptions, replyHandler reply: @escaping (Error?) -> Void) {
        reply(nil)
    }

    func unmount(replyHandler reply: @escaping () -> Void) {
        reply()
    }

    func synchronize(flags: FSSyncFlags, replyHandler reply: @escaping (Error?) -> Void) {
        reply(nil)
    }

    func reclaimItem(_ item: FSItem, replyHandler reply: @escaping (Error?) -> Void) {
        guard let kItem = item as? KongFSItem, kItem !== rootItem, !kItem.isDirectory else {
            reply(nil)
            return
        }
        if #available(macOS 27.0, *) {
            lock.lock()
            _ = item.tryReclaim {
                if self.items[kItem.relPath] === kItem {
                    self.items.removeValue(forKey: kItem.relPath)
                }
            }
            lock.unlock()
        }
        reply(nil)
    }

    func lookupItem(named name: FSFileName, inDirectory directory: FSItem, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(nil, nil, posixError(EINVAL))
            return
        }
        if nameStr == "." {
            reply(dir, name, nil)
            return
        }
        if nameStr == ".." {
            reply(parentItem(of: dir), name, nil)
            return
        }
        let rel = Self.childPath(dir.relPath, nameStr)
        let parentID = dir.itemID
        Self.workQueue.async { [self] in
            do {
                let st = try bridge.stat(rel)
                #if KONGFS_TRACE
                trace("lookup", rel)
                #endif
                reply(cachedItem(relPath: rel, parentID: parentID, kind: st.kind), name, nil)
            } catch {
                reply(nil, nil, error)
            }
        }
    }

    func createItem(named name: FSFileName, type: FSItem.ItemType, inDirectory directory: FSItem, attributes newAttributes: FSItem.SetAttributesRequest, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(nil, nil, posixError(EINVAL))
            return
        }
        let rel = Self.childPath(dir.relPath, nameStr)
        let parentID = dir.itemID
        let mode = newAttributes.isValid(.mode) ? newAttributes.mode : nil
        Self.workQueue.async { [self] in
            do {
                switch type {
                case .directory:
                    try bridge.mkdir(rel, mode: mode ?? 0o755)
                case .symlink:
                    // Symbolic links are created through createSymbolicLink.
                    throw posixError(EINVAL)
                default:
                    try bridge.write(rel, offset: 0, data: Data(), create: true, truncate: true, exclusive: true, mode: mode)
                }
                reply(cachedItem(relPath: rel, parentID: parentID, kind: type == .directory ? "dir" : "file"), name, nil)
            } catch {
                reply(nil, nil, error)
            }
        }
    }

    func createSymbolicLink(named name: FSFileName, inDirectory directory: FSItem, attributes newAttributes: FSItem.SetAttributesRequest, linkContents contents: FSFileName, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string, let target = contents.string else {
            reply(nil, nil, posixError(EINVAL))
            return
        }
        let rel = Self.childPath(dir.relPath, nameStr)
        let parentID = dir.itemID
        Self.workQueue.async { [self] in
            do {
                try bridge.symlink(rel, target: target)
                reply(cachedItem(relPath: rel, parentID: parentID, kind: "symlink"), name, nil)
            } catch {
                reply(nil, nil, error)
            }
        }
    }

    func createLink(to item: FSItem, named name: FSFileName, inDirectory directory: FSItem, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        // Hard links have no counterpart in the workspace protocol. EXDEV is
        // what a local file system reports for a link across devices, and
        // tools that see it fall back to copying the file.
        reply(nil, posixError(EXDEV))
    }

    func renameItem(_ item: FSItem, inDirectory sourceDirectory: FSItem, named sourceName: FSFileName, to destinationName: FSFileName, inDirectory destinationDirectory: FSItem, overItem: FSItem?, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        guard let srcDir = sourceDirectory as? KongFSItem,
              let dstDir = destinationDirectory as? KongFSItem,
              let src = sourceName.string,
              let dst = destinationName.string else {
            reply(nil, posixError(EINVAL))
            return
        }
        let oldRel = Self.childPath(srcDir.relPath, src)
        let newRel = Self.childPath(dstDir.relPath, dst)
        Self.workQueue.async { [self] in
            do {
                try bridge.rename(oldRel, to: newRel)
                // FSKit keeps using the same item objects after a rename, so
                // their paths must follow. Otherwise a later getAttributes
                // hits the old path, fails with ENOENT, and FSKit takes the
                // item for deleted.
                lock.lock()
                let moved = items[oldRel]
                if oldRel != newRel {
                    // The kernel may still hold the item of the file that is
                    // replaced for a descriptor that was open at the time.
                    (overItem as? KongFSItem)?.noteOrphaned()
                    let prefix = newRel + "/"
                    for path in items.keys.filter({ $0 == newRel || $0.hasPrefix(prefix) }) {
                        items.removeValue(forKey: path)?.noteOrphaned()
                    }
                }
                if let moved = moved {
                    let prefix = oldRel + "/"
                    let descendants = items.filter { $0.key != oldRel && $0.key.hasPrefix(prefix) }
                    for path in descendants.keys {
                        items.removeValue(forKey: path)
                    }
                    items.removeValue(forKey: oldRel)
                    for (path, child) in descendants {
                        let newPath = newRel + String(path.dropFirst(oldRel.count))
                        items[newPath] = child
                        child.move(toRelPath: newPath, parentID: child.parentID)
                    }
                    items[newRel] = moved
                    moved.move(toRelPath: newRel, parentID: dstDir.itemID)
                }
                lock.unlock()
                reply(destinationName, nil)
            } catch {
                reply(nil, error)
            }
        }
    }

    func removeItem(_ item: FSItem, named name: FSFileName, fromDirectory directory: FSItem, replyHandler reply: @escaping (Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(posixError(EINVAL))
            return
        }
        let rel = Self.childPath(dir.relPath, nameStr)
        Self.workQueue.async { [self] in
            do {
                try bridge.remove(rel, recursive: false)
                forget(rel)
                reply(nil)
            } catch {
                reply(error)
            }
        }
    }

    func readSymbolicLink(_ item: FSItem, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(nil, posixError(ENOENT))
            return
        }
        let path = kItem.relPath
        Self.workQueue.async { [self] in
            do {
                let st = try bridge.stat(path)
                guard let target = st.symlink_target, !target.isEmpty else {
                    throw posixError(EIO)
                }
                reply(FSFileName(string: target), nil)
            } catch {
                reply(nil, error)
            }
        }
    }

    func getAttributes(_ desiredAttributes: FSItem.GetAttributesRequest, of item: FSItem, replyHandler reply: @escaping (FSItem.Attributes?, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(nil, posixError(ENOENT))
            return
        }
        let path = kItem.relPath
        // Request objects belong to FSKit once the handler returns, so every
        // value the work needs is taken out of them first.
        let wantedAttributes = desiredAttributes.wantedAttributes
        #if KONGFS_TRACE
        trace("attrs", path)
        #endif
        Self.workQueue.async { [self] in
            do {
                let st = try bridge.stat(path)
                kItem.noteKind(st.kind)
                reply(makeAttrs(from: st, of: kItem, wanted: wantedAttributes), nil)
            } catch {
                reply(nil, error)
            }
        }
    }

    func setAttributes(_ newAttributes: FSItem.SetAttributesRequest, on item: FSItem, replyHandler reply: @escaping (FSItem.Attributes?, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(nil, posixError(ENOENT))
            return
        }
        let path = kItem.relPath
        let wantsSize = newAttributes.isValid(.size)
        let requestedSize = Int64(clamping: newAttributes.size)
        let wantsMode = newAttributes.isValid(.mode)
        let requestedMode = newAttributes.mode
        // A negative second is the kernel's marker for "leave this alone".
        let wantsModify = newAttributes.isValid(.modifyTime) && newAttributes.modifyTime.tv_sec >= 0
        let requestedModify = Self.milliseconds(newAttributes.modifyTime)
        let wantsAccess = newAttributes.isValid(.accessTime) && newAttributes.accessTime.tv_sec >= 0
        let requestedAccess = Self.milliseconds(newAttributes.accessTime)
        let asksForRefresh = wantsModify
            && newAttributes.modifyTime.tv_sec == Self.refreshModifySeconds
            && newAttributes.modifyTime.tv_nsec == Self.refreshModifyNanoseconds
        if asksForRefresh, wantsAccess, let size = Self.refreshSize(newAttributes.accessTime) {
            kItem.announceRefresh(size: size)
        }
        let refreshedSize = wantsSize && !asksForRefresh ? kItem.takeRefreshSize(matching: requestedSize) : nil
        // The file's kind decides which requests apply, so it is looked up
        // before the handler returns and hands the request back to FSKit.
        let before: WSFSStatWire
        do {
            before = try bridge.stat(path)
        } catch {
            reply(nil, error)
            return
        }
        kItem.noteKind(before.kind)
        var consumed = FSItem.Attribute()
        var mode: UInt32?
        var mtimeMs: Int64?
        var atimeMs: Int64?
        // The size of a directory or symbolic link is ignored, not refused.
        // A size the file already has changes nothing on the host, and the
        // size of a refresh only corrects what the kernel cached, so neither
        // is sent to the host.
        let resizesFile = wantsSize && before.kind == "file"
        let forwardsSize = resizesFile && refreshedSize == nil && requestedSize != before.size
        if resizesFile {
            consumed.insert(.size)
        }
        // Changing the mode or times of a link would change its target on the
        // workspace host, so those requests are skipped.
        if before.kind != "symlink" {
            if wantsMode {
                mode = requestedMode
                consumed.insert(.mode)
            }
            if asksForRefresh {
                consumed.insert(.modifyTime)
                if wantsAccess {
                    consumed.insert(.accessTime)
                }
            } else {
                if wantsModify {
                    mtimeMs = requestedModify
                    consumed.insert(.modifyTime)
                }
                if wantsAccess {
                    atimeMs = requestedAccess
                    consumed.insert(.accessTime)
                }
            }
        }
        newAttributes.consumedAttributes = consumed
        Self.workQueue.async { [self] in
            do {
                if forwardsSize {
                    try bridge.truncate(path, size: requestedSize)
                }
                if mode != nil || mtimeMs != nil || atimeMs != nil {
                    try bridge.setattr(path, mode: mode, mtimeMs: mtimeMs, atimeMs: atimeMs)
                }
                if asksForRefresh {
                    #if KONGFS_TRACE
                    trace("refresh", path)
                    #endif
                }
                if refreshedSize != nil {
                    reply(makeAttrs(from: try bridge.stat(path), of: kItem, modifyTime: Self.refreshModifyTime), nil)
                    return
                }
                reply(makeAttrs(from: try bridge.stat(path), of: kItem), nil)
            } catch {
                reply(nil, error)
            }
        }
    }

    func enumerateDirectory(_ directory: FSItem, startingAt cookie: FSDirectoryCookie, verifier: FSDirectoryVerifier, attributes: FSItem.GetAttributesRequest?, packer: FSDirectoryEntryPacker, replyHandler reply: @escaping (FSDirectoryVerifier, Error?) -> Void) {
        guard let dir = directory as? KongFSItem else {
            reply(verifier, posixError(ENOTDIR))
            return
        }
        let path = dir.relPath
        let dirID = dir.itemID
        #if KONGFS_TRACE
        trace("readdir", path)
        #endif
        // Without an attribute request the kernel expects "." and ".." first.
        let dotEntries = attributes == nil ? 2 : 0
        let wantedAttributes: FSItem.Attribute? = attributes?.wantedAttributes
        let origin = FSDirectoryCookie.initial.rawValue
        let startsIteration = cookie == FSDirectoryCookie.initial
        let distance = startsIteration || cookie.rawValue < origin ? 0 : Int(cookie.rawValue - origin)
        // The dot entries come first and take the first cookies, so a call
        // that resumes between them still packs the ones left.
        let dotsFrom = min(distance, dotEntries)
        let offset = max(0, distance - dotEntries)
        let continuesWith = startsIteration ? nil : verifier.rawValue
        let parentID = path == "." ? dirID : dir.parentID

        Self.workQueue.async { [self] in
            let finish: (UInt64) -> Void = { current in
                reply(FSDirectoryVerifier(rawValue: current), nil)
            }
            do {
                var page = try bridge.readdirPage(path, offset: offset, verifier: continuesWith)
                for dot in dotsFrom..<dotEntries {
                    let packed = packer.packEntry(
                        name: FSFileName(string: dot == 0 ? "." : ".."),
                        itemType: .directory,
                        itemID: dot == 0 ? dirID : parentID,
                        nextCookie: FSDirectoryCookie(rawValue: origin + UInt64(dot + 1)),
                        attributes: nil
                    )
                    if !packed {
                        finish(page.verifier)
                        return
                    }
                }
                var index = offset
                while true {
                    for entry in page.entries {
                        let child = cachedItem(
                            relPath: Self.childPath(path, entry.name),
                            parentID: dirID,
                            kind: entry.stat.kind
                        )
                        let packed = packer.packEntry(
                            name: FSFileName(string: entry.name),
                            itemType: Self.itemType(entry.stat.kind),
                            itemID: child.itemID,
                            nextCookie: FSDirectoryCookie(rawValue: origin + UInt64(dotEntries + index + 1)),
                            attributes: wantedAttributes.map { makeAttrs(from: entry.stat, of: child, wanted: $0) }
                        )
                        if !packed {
                            finish(page.verifier)
                            return
                        }
                        index += 1
                    }
                    if index >= page.total {
                        break
                    }
                    page = try bridge.readdirPage(path, offset: index, verifier: page.verifier)
                }
                finish(page.verifier)
            } catch {
                let failure = error as NSError
                if failure.domain == NSPOSIXErrorDomain, failure.code == Int(ESTALE) {
                    reply(verifier, Self.invalidDirectoryCookie())
                    return
                }
                reply(verifier, error)
            }
        }
    }

    func read(from item: FSItem, at offset: off_t, length: Int, into buffer: FSMutableFileDataBuffer, replyHandler reply: @escaping (Int, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(0, posixError(ENOENT))
            return
        }
        guard offset >= 0 else {
            reply(0, posixError(EINVAL))
            return
        }
        let path = kItem.relPath
        let wanted = max(0, min(length, Int(buffer.length)))
        guard wanted > 0 else {
            reply(0, nil)
            return
        }
        #if KONGFS_TRACE
        trace("read", path)
        #endif
        Self.workQueue.async { [self] in
            // The kernel takes a short result for the end of the file, so the
            // whole requested range is filled here, one piece per request.
            var filled = 0
            var failure: NSError?
            while filled < wanted {
                let want = min(wanted - filled, SocketBridgeClient.ioChunkBytes)
                do {
                    let data = try bridge.read(path, offset: Int64(offset) + Int64(filled), length: want)
                    if data.isEmpty {
                        break
                    }
                    let count = min(data.count, want)
                    try buffer.withUnsafeMutableBytes { raw in
                        guard let base = raw.baseAddress else {
                            throw posixError(EIO)
                        }
                        data.copyBytes(to: base.advanced(by: filled).assumingMemoryBound(to: UInt8.self), count: count)
                    }
                    filled += count
                    if data.count < want {
                        break
                    }
                } catch {
                    // Reporting part of a range as read would leave the rest
                    // zero-filled in the caller's view, so the read fails.
                    failure = error as NSError
                    filled = 0
                    break
                }
            }
            if failure == nil && filled < wanted {
                // The file ended inside the range. What the kernel does not
                // receive must read as zeros, not as whatever the buffer held.
                buffer.withUnsafeMutableBytes { raw in
                    guard let base = raw.baseAddress else { return }
                    memset(base.advanced(by: filled), 0, wanted - filled)
                }
            }
            reply(filled, failure)
        }
    }

    func write(contents: Data, to item: FSItem, at offset: off_t, replyHandler reply: @escaping (Int, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(0, posixError(ENOENT))
            return
        }
        guard offset >= 0 else {
            reply(0, posixError(EINVAL))
            return
        }
        let path = kItem.relPath
        // Data written through a descriptor of a file that was removed or
        // replaced belongs to that file, as on a local file system, where the
        // kernel writes it into the inode that lost its name. This file
        // system reaches files by path, so the write is counted and dropped.
        if kItem.isOrphaned {
            reply(contents.count, nil)
            return
        }
        #if KONGFS_TRACE
        trace("write", path)
        #endif
        Self.workQueue.async { [self] in
            let pieces = WritePieces(count: (contents.count + SocketBridgeClient.ioChunkBytes - 1) / SocketBridgeClient.ioChunkBytes)
            // Several pieces travel at once. The program hears back when all
            // of them have arrived.
            DispatchQueue.concurrentPerform(iterations: min(pieces.count, Self.writesAtOnce)) { _ in
                while let piece = pieces.next() {
                    let from = piece * SocketBridgeClient.ioChunkBytes
                    let to = min(from + SocketBridgeClient.ioChunkBytes, contents.count)
                    do {
                        try bridge.write(
                            path,
                            offset: Int64(offset) + Int64(from),
                            data: contents.subdata(in: (contents.startIndex + from)..<(contents.startIndex + to)),
                            create: false,
                            truncate: false,
                            exclusive: false,
                            mode: nil
                        )
                    } catch {
                        pieces.failed(piece, error)
                    }
                }
            }
            if let (piece, error) = pieces.firstFailure {
                // Everything before the first piece that failed was written.
                reply(piece * SocketBridgeClient.ioChunkBytes, error)
                return
            }
            reply(contents.count, nil)
        }
    }
}

/// Hands out the pieces of one write in order. After a failure it hands out no
/// more, so the pieces before the first one that failed all went out.
private final class WritePieces: @unchecked Sendable {
    let count: Int
    private let lock = NSLock()
    private var taken = 0
    private var failure: (piece: Int, error: Error)?

    init(count: Int) {
        self.count = count
    }

    func next() -> Int? {
        lock.withLock {
            guard failure == nil, taken < count else { return nil }
            taken += 1
            return taken - 1
        }
    }

    func failed(_ piece: Int, _ error: Error) {
        lock.withLock {
            if failure == nil || piece < failure!.piece {
                failure = (piece, error)
            }
        }
    }

    var firstFailure: (Int, Error)? {
        lock.withLock { failure.map { ($0.piece, $0.error) } }
    }
}

/// The volume for macOS 26, which has no way to steer the kernel's data cache.
@available(macOS 15.4, *)
final class KongFSOpenCloseVolume: KongFSVolume, FSVolume.OpenCloseOperations {
    func openItem(_ item: FSItem, modes: FSVolume.OpenModes, replyHandler reply: @escaping (Error?) -> Void) {
        #if KONGFS_TRACE
        if let kItem = item as? KongFSItem {
            trace("open", kItem.relPath)
        }
        #endif
        reply(nil)
    }

    func closeItem(_ item: FSItem, modes: FSVolume.OpenModes, replyHandler reply: @escaping (Error?) -> Void) {
        #if KONGFS_TRACE
        if let kItem = item as? KongFSItem {
            trace("close", kItem.relPath)
        }
        #endif
        reply(nil)
    }
}

/// The volume for macOS 27 and later. The kernel keeps file contents and
/// attributes in its data cache for as long as it likes, while the workspace
/// host can replace a file at any moment. Granting `.noCache` sends every read
/// to kongd, whose cache the change stream keeps current.
@available(macOS 27.0, *)
final class KongFSCoherentVolume: KongFSVolume, FSVolume.DataCacheHandler {
    func open(_ item: FSItem, modes: FSVolume.OpenModes, cacheMode: FSVolume.DataCacheMode, context: FSContext, replyHandler reply: @escaping (FSOpenItemResult?, Error?) -> Void) {
        reply(FSOpenItemResult(grantedCoherency: .noCache), nil)
    }

    func close(_ item: FSItem, context: FSContext, replyHandler reply: @escaping () -> Void) {
        reply()
    }

    func upgrade(_ item: FSItem, cacheMode: FSVolume.DataCacheMode, context: FSContext, replyHandler reply: @escaping (FSUpgradeItemResult?, Error?) -> Void) {
        reply(FSUpgradeItemResult(grantedCoherency: .noCache), nil)
    }
}
