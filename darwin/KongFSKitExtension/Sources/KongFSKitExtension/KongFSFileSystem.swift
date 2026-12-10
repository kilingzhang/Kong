import ExtensionFoundation
import FSKit
import Foundation

@available(macOS 15.4, *)
@main
struct KongFSKitExtensionMain: UnaryFileSystemExtension {
    let fileSystem = KongUnaryFS()
}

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
        if #available(macOS 26.0, *), let urlRes = resource as? FSGenericURLResource {
            let rawSock = urlRes.url.absoluteString
                .replacingOccurrences(of: "kongws://", with: "")
                .replacingOccurrences(of: "%2F", with: "/")
            do {
                let bridge = try SocketBridgeClient(socketPath: rawSock)
                let vol = KongFSVolume(bridge: bridge)
                reply(vol, nil)
                return
            } catch {
                reply(nil, error)
                return
            }
        }
        reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOTSUP)))
    }

    func unloadResource(resource: FSResource, options: FSTaskOptions, replyHandler reply: @escaping ((Error?) -> Void)) {
        reply(nil)
    }
}

@available(macOS 15.4, *)
final class KongFSItem: FSItem {
    let relPath: String
    let itemID: FSItem.Identifier
    var isDir: Bool

    init(relPath: String, itemID: FSItem.Identifier, isDir: Bool) {
        self.relPath = relPath
        self.itemID = itemID
        self.isDir = isDir
        super.init()
    }
}

@available(macOS 15.4, *)
final class KongFSVolume: FSVolume, FSVolume.Operations, FSVolume.OpenCloseOperations, FSVolume.ReadWriteOperations {
    private let bridge: SocketBridgeClient
    private let rootItem: KongFSItem
    private var nextID: UInt64 = 3
    private let lock = NSLock()

    var maximumLinkCount: Int { 1 }
    var maximumNameLength: Int { 255 }
    var restrictsOwnershipChanges: Bool { true }
    var truncatesLongNames: Bool { false }

    init(bridge: SocketBridgeClient) {
        self.bridge = bridge
        self.rootItem = KongFSItem(relPath: ".", itemID: .rootDirectory, isDir: true)
        let vid = FSVolume.Identifier(uuid: UUID())
        super.init(volumeID: vid, volumeName: FSFileName(string: "KongWorkspace"))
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

    private func allocID() -> FSItem.Identifier {
        lock.lock()
        let v = nextID
        nextID += 1
        lock.unlock()
        return FSItem.Identifier(rawValue: v) ?? .invalid
    }

    private func makeAttrs(from wire: WSFSStatWire, itemID: FSItem.Identifier) -> FSItem.Attributes {
        let attrs = FSItem.Attributes()
        attrs.fileID = itemID
        attrs.parentID = .rootDirectory
        attrs.size = UInt64(max(wire.size, 0))
        attrs.allocSize = (attrs.size + 4095) & ~4095
        attrs.mode = wire.mode != 0 ? wire.mode : (wire.kind == "dir" ? 0o755 : 0o644)
        attrs.linkCount = 1
        switch wire.kind {
        case "dir": attrs.type = .directory
        case "symlink": attrs.type = .symlink
        default: attrs.type = .file
        }
        let sec = Double(wire.mod_time_unix_ms) / 1000.0
        let ts = timespec(tv_sec: Int(sec), tv_nsec: 0)
        attrs.modifyTime = ts
        attrs.changeTime = ts
        attrs.accessTime = ts
        attrs.addedTime = ts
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
        reply(nil)
    }

    func lookupItem(named name: FSFileName, inDirectory directory: FSItem, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(nil, nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT)))
            return
        }
        let rel = dir.relPath == "." ? nameStr : "\(dir.relPath)/\(nameStr)"
        do {
            let st = try bridge.stat(rel)
            let item = KongFSItem(relPath: rel, itemID: allocID(), isDir: st.kind == "dir")
            reply(item, name, nil)
        } catch {
            reply(nil, nil, error)
        }
    }

    func createItem(named name: FSFileName, type: FSItem.ItemType, inDirectory directory: FSItem, attributes newAttributes: FSItem.SetAttributesRequest, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(nil, nil, NSError(domain: NSPOSIXErrorDomain, code: Int(EINVAL)))
            return
        }
        let rel = dir.relPath == "." ? nameStr : "\(dir.relPath)/\(nameStr)"
        do {
            let mode = newAttributes.isValid(.mode) ? newAttributes.mode : nil
            if type == .directory {
                try bridge.mkdir(rel, mode: mode ?? 0o755)
            } else {
                try bridge.write(rel, offset: 0, data: Data(), create: true, truncate: true, exclusive: true, mode: mode)
            }
            let item = KongFSItem(relPath: rel, itemID: allocID(), isDir: type == .directory)
            reply(item, name, nil)
        } catch {
            reply(nil, nil, error)
        }
    }

    func createSymbolicLink(named name: FSFileName, inDirectory directory: FSItem, attributes newAttributes: FSItem.SetAttributesRequest, linkContents contents: FSFileName, replyHandler reply: @escaping (FSItem?, FSFileName?, Error?) -> Void) {
        reply(nil, nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOTSUP)))
    }

    func createLink(to item: FSItem, named name: FSFileName, inDirectory directory: FSItem, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOTSUP)))
    }

    func renameItem(_ item: FSItem, inDirectory sourceDirectory: FSItem, named sourceName: FSFileName, to destinationName: FSFileName, inDirectory destinationDirectory: FSItem, overItem: FSItem?, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        guard let srcDir = sourceDirectory as? KongFSItem,
              let dstDir = destinationDirectory as? KongFSItem,
              let src = sourceName.string,
              let dst = destinationName.string else {
            reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(EINVAL)))
            return
        }
        let oldRel = srcDir.relPath == "." ? src : "\(srcDir.relPath)/\(src)"
        let newRel = dstDir.relPath == "." ? dst : "\(dstDir.relPath)/\(dst)"
        do {
            try bridge.rename(oldRel, to: newRel)
            reply(destinationName, nil)
        } catch {
            reply(nil, error)
        }
    }

    func removeItem(_ item: FSItem, named name: FSFileName, fromDirectory directory: FSItem, replyHandler reply: @escaping (Error?) -> Void) {
        guard let dir = directory as? KongFSItem, let nameStr = name.string else {
            reply(NSError(domain: NSPOSIXErrorDomain, code: Int(EINVAL)))
            return
        }
        let rel = dir.relPath == "." ? nameStr : "\(dir.relPath)/\(nameStr)"
        do {
            try bridge.remove(rel, recursive: false)
            reply(nil)
        } catch {
            reply(error)
        }
    }

    func readSymbolicLink(_ item: FSItem, replyHandler reply: @escaping (FSFileName?, Error?) -> Void) {
        reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOTSUP)))
    }

    func getAttributes(_ desiredAttributes: FSItem.GetAttributesRequest, of item: FSItem, replyHandler reply: @escaping (FSItem.Attributes?, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT)))
            return
        }
        do {
            let st = try bridge.stat(kItem.relPath)
            reply(makeAttrs(from: st, itemID: kItem.itemID), nil)
        } catch {
            reply(nil, error)
        }
    }

    func setAttributes(_ newAttributes: FSItem.SetAttributesRequest, on item: FSItem, replyHandler reply: @escaping (FSItem.Attributes?, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(nil, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT)))
            return
        }
        do {
            if newAttributes.isValid(.size) {
                try bridge.truncate(kItem.relPath, size: Int64(newAttributes.size))
            }
            let st = try bridge.stat(kItem.relPath)
            reply(makeAttrs(from: st, itemID: kItem.itemID), nil)
        } catch {
            reply(nil, error)
        }
    }

    func enumerateDirectory(_ directory: FSItem, startingAt cookie: FSDirectoryCookie, verifier: FSDirectoryVerifier, attributes: FSItem.GetAttributesRequest?, packer: FSDirectoryEntryPacker, replyHandler reply: @escaping (FSDirectoryVerifier, Error?) -> Void) {
        guard let dir = directory as? KongFSItem else {
            reply(verifier, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOTDIR)))
            return
        }
        do {
            let entries = try bridge.readdir(dir.relPath)
            let start = Int(cookie.rawValue)
            for idx in start..<entries.count {
                let ent = entries[idx]
                let itemType: FSItem.ItemType = ent.stat.kind == "dir" ? .directory : (ent.stat.kind == "symlink" ? .symlink : .file)
                let id = allocID()
                let attrs = makeAttrs(from: ent.stat, itemID: id)
                let nextCookie = FSDirectoryCookie(rawValue: UInt64(idx + 1))
                let packed = packer.packEntry(
                    name: FSFileName(string: ent.name),
                    itemType: itemType,
                    itemID: id,
                    nextCookie: nextCookie,
                    attributes: attrs
                )
                if !packed {
                    break
                }
            }
            reply(verifier, nil)
        } catch {
            reply(verifier, error)
        }
    }

    func openItem(_ item: FSItem, modes: FSVolume.OpenModes, replyHandler reply: @escaping (Error?) -> Void) {
        reply(nil)
    }

    func closeItem(_ item: FSItem, modes: FSVolume.OpenModes, replyHandler reply: @escaping (Error?) -> Void) {
        reply(nil)
    }

    func read(from item: FSItem, at offset: off_t, length: Int, into buffer: FSMutableFileDataBuffer, replyHandler reply: @escaping (Int, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(0, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT)))
            return
        }
        do {
            let data = try bridge.read(kItem.relPath, offset: Int64(offset), length: length)
            let count = min(data.count, buffer.length)
            let _ = buffer.withUnsafeMutableBytes { dst in
                data.prefix(count).copyBytes(to: dst.bindMemory(to: UInt8.self))
            }
            reply(count, nil)
        } catch {
            reply(0, error)
        }
    }

    func write(contents: Data, to item: FSItem, at offset: off_t, replyHandler reply: @escaping (Int, Error?) -> Void) {
        guard let kItem = item as? KongFSItem else {
            reply(0, NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT)))
            return
        }
        do {
            try bridge.write(kItem.relPath, offset: Int64(offset), data: contents, create: false, truncate: false, exclusive: false, mode: nil)
            reply(contents.count, nil)
        } catch {
            reply(0, error)
        }
    }
}
