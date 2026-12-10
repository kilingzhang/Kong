import Foundation

struct WSFSStatWire: Decodable, Sendable {
    let name: String?
    let kind: String
    let size: Int64
    let mode: UInt32
    let mod_time_unix_ms: Int64
    let read_only: Bool?
}

struct WSFSDirEntryWire: Decodable, Sendable {
    let name: String
    let stat: WSFSStatWire
}

private struct BridgeReq: Encodable {
    let op: String
    let path: String
    let new_path: String?
    let offset: Int64?
    let length: Int?
    let data_b64: String?
    let mode: UInt32?
    let create: Bool?
    let truncate: Bool?
    let exclusive: Bool?
    let recursive: Bool?
    let size: Int64?
}

private struct BridgeResp: Decodable {
    let ok: Bool
    let error: String?
    let stat: WSFSStatWire?
    let entries: [WSFSDirEntryWire]?
    let data_b64: String?
    let eof: Bool?
}

/// Persistent Unix Domain Socket NDJSON RPC client connecting KongFSKitExtension
/// to `kongd`'s in-memory `wsfsclient.Client`.
final class SocketBridgeClient: @unchecked Sendable {
    private let socketPath: String
    private let lock = NSLock()
    private var fd: Int32 = -1
    private var readBuf = Data()

    init(socketPath: String) throws {
        self.socketPath = socketPath
        try reconnectLocked()
    }

    deinit {
        lock.lock()
        if fd >= 0 {
            Darwin.close(fd)
            fd = -1
        }
        lock.unlock()
    }

    private func reconnectLocked() throws {
        if fd >= 0 {
            Darwin.close(fd)
            fd = -1
        }
        let sock = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        guard sock >= 0 else {
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(errno))
        }
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(socketPath.utf8)
        guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else {
            Darwin.close(sock)
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(ENAMETOOLONG))
        }
        withUnsafeMutablePointer(to: &addr.sun_path.0) { ptr in
            bytes.withUnsafeBytes { raw in
                ptr.initialize(from: raw.bindMemory(to: Int8.self).baseAddress!, count: bytes.count)
            }
        }
        let rc = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(sock, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard rc == 0 else {
            let err = Int(errno)
            Darwin.close(sock)
            throw NSError(domain: NSPOSIXErrorDomain, code: err)
        }
        fd = sock
        readBuf.removeAll(keepingCapacity: true)
    }

    private func call(_ req: BridgeReq) throws -> BridgeResp {
        let payload = try JSONEncoder().encode(req) + Data([0x0A])
        lock.lock()
        defer { lock.unlock() }

        if fd < 0 {
            try reconnectLocked()
        }
        try payload.withUnsafeBytes { raw in
            var sent = 0
            while sent < raw.count {
                let n = Darwin.write(fd, raw.baseAddress!.advanced(by: sent), raw.count - sent)
                if n <= 0 {
                    throw NSError(domain: NSPOSIXErrorDomain, code: Int(EIO))
                }
                sent += n
            }
        }

        var tmp = [UInt8](repeating: 0, count: 65536)
        while true {
            if let nl = readBuf.firstIndex(of: 0x0A) {
                let line = readBuf.subdata(in: 0..<nl)
                readBuf.removeSubrange(0...nl)
                let resp = try JSONDecoder().decode(BridgeResp.self, from: line)
                if !resp.ok {
                    throw mapErrorMessage(resp.error ?? "unknown error")
                }
                return resp
            }
            let n = Darwin.read(fd, &tmp, tmp.count)
            if n <= 0 {
                throw NSError(domain: NSPOSIXErrorDomain, code: Int(EIO))
            }
            readBuf.append(tmp, count: n)
        }
    }

    private func mapErrorMessage(_ msg: String) -> NSError {
        let low = msg.lowercased()
        if low.contains("not_found") || low.contains("no such file") || low.contains("not found") {
            return NSError(domain: NSPOSIXErrorDomain, code: Int(ENOENT))
        }
        if low.contains("permission") || low.contains("read-only") || low.contains("refused") {
            return NSError(domain: NSPOSIXErrorDomain, code: Int(EACCES))
        }
        if low.contains("exist") || low.contains("conflict") {
            return NSError(domain: NSPOSIXErrorDomain, code: Int(EEXIST))
        }
        return NSError(domain: NSPOSIXErrorDomain, code: Int(EIO))
    }

    func stat(_ path: String) throws -> WSFSStatWire {
        guard let st = try call(BridgeReq(op: "stat", path: path, new_path: nil, offset: nil, length: nil, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: nil)).stat else {
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(EIO))
        }
        return st
    }

    func readdir(_ path: String) throws -> [WSFSDirEntryWire] {
        try call(BridgeReq(op: "readdir", path: path, new_path: nil, offset: nil, length: nil, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: nil)).entries ?? []
    }

    func read(_ path: String, offset: Int64, length: Int) throws -> Data {
        let resp = try call(BridgeReq(op: "read", path: path, new_path: nil, offset: offset, length: length, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: nil))
        guard let b64 = resp.data_b64, let data = Data(base64Encoded: b64) else {
            return Data()
        }
        return data
    }

    func write(_ path: String, offset: Int64, data: Data, create: Bool, truncate: Bool, exclusive: Bool, mode: UInt32?) throws {
        _ = try call(BridgeReq(op: "write", path: path, new_path: nil, offset: offset, length: nil, data_b64: data.base64EncodedString(), mode: mode, create: create, truncate: truncate, exclusive: exclusive, recursive: nil, size: nil))
    }

    func truncate(_ path: String, size: Int64) throws {
        _ = try call(BridgeReq(op: "truncate", path: path, new_path: nil, offset: nil, length: nil, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: size))
    }

    func mkdir(_ path: String, mode: UInt32) throws {
        _ = try call(BridgeReq(op: "mkdir", path: path, new_path: nil, offset: nil, length: nil, data_b64: nil, mode: mode, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: nil))
    }

    func rename(_ oldPath: String, to newPath: String) throws {
        _ = try call(BridgeReq(op: "rename", path: oldPath, new_path: newPath, offset: nil, length: nil, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: nil, size: nil))
    }

    func remove(_ path: String, recursive: Bool) throws {
        _ = try call(BridgeReq(op: "remove", path: path, new_path: nil, offset: nil, length: nil, data_b64: nil, mode: nil, create: nil, truncate: nil, exclusive: nil, recursive: recursive, size: nil))
    }
}
