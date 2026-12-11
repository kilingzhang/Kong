import Foundation
import os

struct WSFSStatWire: Decodable, Sendable {
    let name: String?
    let kind: String
    let size: Int64
    let mode: UInt32
    let mod_time_unix_ms: Int64
    let access_time_unix_ms: Int64?
    let symlink_target: String?
    let read_only: Bool?
}

struct WSFSDirEntryWire: Decodable, Sendable {
    let name: String
    let stat: WSFSStatWire
}

/// One page of a directory listing. `verifier` names the listing snapshot the
/// page belongs to and `total` is the number of entries in that snapshot, so
/// the caller can tell the end of the listing from a full page.
struct WSFSPageWire: Decodable, Sendable {
    let entries: [WSFSDirEntryWire]
    let verifier: UInt64
    let total: Int
}

private struct BridgeReq: Encodable {
    var token: String? = nil
    var op: String
    var path: String
    var new_path: String? = nil
    var target: String? = nil
    var offset: Int64? = nil
    var length: Int? = nil
    var verifier: UInt64? = nil
    var data_b64: String? = nil
    var mode: UInt32? = nil
    var create: Bool? = nil
    var truncate: Bool? = nil
    var exclusive: Bool? = nil
    var recursive: Bool? = nil
    var size: Int64? = nil
    var mtime_ms: Int64? = nil
    var atime_ms: Int64? = nil
}

private struct BridgeResp: Decodable {
    let ok: Bool
    let error: String?
    let errno: String?
    let stat: WSFSStatWire?
    let entries: [WSFSDirEntryWire]?
    let verifier: UInt64?
    let total: Int?
    let data_b64: String?
}

private let errnoByName: [String: Int32] = [
    "EPERM": EPERM,
    "ENOENT": ENOENT,
    "EIO": EIO,
    "EACCES": EACCES,
    "EEXIST": EEXIST,
    "EXDEV": EXDEV,
    "ENOTDIR": ENOTDIR,
    "EISDIR": EISDIR,
    "EINVAL": EINVAL,
    "EBUSY": EBUSY,
    "EFBIG": EFBIG,
    "ENOSPC": ENOSPC,
    "EROFS": EROFS,
    "ENAMETOOLONG": ENAMETOOLONG,
    "ENOTEMPTY": ENOTEMPTY,
    "ELOOP": ELOOP,
    "ESTALE": ESTALE,
    "ENOTSUP": ENOTSUP,
    "ETIMEDOUT": ETIMEDOUT,
]

/// One connection to the kongd bridge. A connection carries one request at a
/// time; several of them let file operations proceed while another is waiting
/// for the workspace host.
private final class BridgeConnection {
    let fd: Int32
    private var buffer = Data()
    private var closed = false

    init(fd: Int32) {
        self.fd = fd
    }

    deinit {
        close()
    }

    /// Closes the socket once. A connection that failed mid-request is never
    /// reused, because its unread reply would be taken for the next answer.
    func close() {
        guard !closed else { return }
        closed = true
        Darwin.close(fd)
    }

    func roundTrip(_ payload: Data) throws -> BridgeResp {
        try payload.withUnsafeBytes { raw in
            guard let base = raw.baseAddress else { return }
            var sent = 0
            while sent < raw.count {
                let n = Darwin.write(fd, base.advanced(by: sent), raw.count - sent)
                if n <= 0 {
                    if errno == EINTR { continue }
                    throw BridgeError(errno: EIO, message: "bridge write failed: errno \(errno)")
                }
                sent += n
            }
        }

        var chunk = [UInt8](repeating: 0, count: 1 << 16)
        while true {
            if let end = buffer.firstIndex(of: 0x0A) {
                let line = buffer.subdata(in: buffer.startIndex..<end)
                buffer.removeSubrange(buffer.startIndex...end)
                return try JSONDecoder().decode(BridgeResp.self, from: line)
            }
            let n = Darwin.read(fd, &chunk, chunk.count)
            if n <= 0 {
                let saved = errno
                if n < 0 && saved == EINTR { continue }
                let code: Int32 = (n < 0 && (saved == EAGAIN || saved == EWOULDBLOCK)) ? ETIMEDOUT : EIO
                throw BridgeError(errno: code, message: "bridge read failed: errno \(saved)")
            }
            buffer.append(chunk, count: n)
        }
    }
}

/// A failure reported by kongd, carrying the errno the workspace host's reason
/// maps to. FSKit reads the domain and code of the error it is given.
private struct BridgeError: Error {
    let errno: Int32
    let message: String

    var nsError: NSError {
        NSError(
            domain: NSPOSIXErrorDomain,
            code: Int(errno),
            userInfo: [NSLocalizedDescriptionKey: "kongws: \(message)"]
        )
    }
}

/// Loopback TCP NDJSON RPC client connecting KongFSKitExtension to kongd's
/// in-memory `wsfsclient`. Requests are spread over a small pool of
/// connections, so a slow workspace host delays one operation instead of
/// every operation of the mounted volume.
final class SocketBridgeClient: @unchecked Sendable {
    private static let maxConnections = 8
    /// Requests larger than this are sent in several pieces; kongd accepts
    /// lines up to 8 MiB and base64 grows data by a third.
    static let ioChunkBytes = 1 << 20
    static let directoryPageEntries = 512
    /// A request that gets no answer in this time fails instead of leaving a
    /// process stuck in an uninterruptible file operation.
    private static let replyTimeout: TimeInterval = 120
    private static let log = Logger(subsystem: "app.kong.fskit", category: "bridge")

    private let host: String
    private let port: UInt16
    private let token: String
    private let condition = NSCondition()
    private var idle: [BridgeConnection] = []
    private var opened = 0
    private var shutDown = false

    init(host: String, port: UInt16, token: String) throws {
        self.host = host
        self.port = port
        self.token = token
        _ = try Self.connect(host: host, port: port)
    }

    deinit {
    }

    private static func connect(host: String, port: UInt16) throws -> BridgeConnection {
        let sock = Darwin.socket(AF_INET, SOCK_STREAM, 0)
        guard sock >= 0 else {
            throw BridgeError(errno: errno, message: "socket failed")
        }
        var addr = sockaddr_in()
        addr.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        addr.sin_family = sa_family_t(AF_INET)
        addr.sin_port = port.bigEndian
        let parsed = host.withCString { cstr in
            withUnsafeMutablePointer(to: &addr.sin_addr) { ptr in
                inet_pton(AF_INET, cstr, UnsafeMutableRawPointer(ptr))
            }
        }
        guard parsed == 1 else {
            Darwin.close(sock)
            throw BridgeError(errno: EINVAL, message: "bridge address is not IPv4")
        }
        let rc = withUnsafePointer(to: &addr) { ptr in
            ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(sock, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        guard rc == 0 else {
            let code = errno
            Darwin.close(sock)
            throw BridgeError(errno: code, message: "bridge connect failed")
        }
        var timeout = timeval(tv_sec: Int(replyTimeout), tv_usec: 0)
        _ = setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, &timeout, socklen_t(MemoryLayout<timeval>.size))
        return BridgeConnection(fd: sock)
    }

    private func acquire() throws -> BridgeConnection {
        let reserved = try reserveConnection()
        if let reserved = reserved {
            return reserved
        }

        // Connecting runs outside the lock so it does not hold up other calls.
        do {
            return try Self.connect(host: host, port: port)
        } catch {
            condition.lock()
            opened -= 1
            // Let a waiting caller try its own connection, or see shutdown.
            condition.signal()
            condition.unlock()
            throw error
        }
    }

    /// Returns an idle connection, or nil after reserving a slot for a new one.
    private func reserveConnection() throws -> BridgeConnection? {
        condition.lock()
        defer { condition.unlock() }
        while true {
            if shutDown {
                throw BridgeError(errno: EIO, message: "the volume was unmounted").nsError
            }
            if let conn = idle.popLast() {
                return conn
            }
            if opened < Self.maxConnections {
                opened += 1
                return nil
            }
            // Every connection is busy. Wait until one is handed back.
            condition.wait()
        }
    }

    /// Hands a connection back. A connection that failed is dropped, because
    /// an unread reply would otherwise be mistaken for the next answer.
    private func release(_ conn: BridgeConnection, healthy: Bool) {
        condition.lock()
        if healthy && !shutDown {
            idle.append(conn)
        } else {
            opened -= 1
            conn.close()
        }
        condition.broadcast()
        condition.unlock()
    }

    /// Wakes every caller waiting for a connection; used when the volume goes
    /// away, so no thread is left waiting for a bridge that no longer serves.
    func shutdown() {
        condition.lock()
        shutDown = true
        for conn in idle {
            conn.close()
        }
        idle.removeAll()
        condition.broadcast()
        condition.unlock()
    }

    private func call(_ req: BridgeReq) throws -> BridgeResp {
        var req = req
        req.token = token
        let payload = try JSONEncoder().encode(req) + Data([0x0A])
        let conn = try acquire()
        let resp: BridgeResp
        do {
            resp = try conn.roundTrip(payload)
        } catch let error as BridgeError {
            release(conn, healthy: false)
            throw error.nsError
        } catch {
            release(conn, healthy: false)
            throw BridgeError(errno: EIO, message: "bridge reply was unreadable: \(error.localizedDescription)").nsError
        }
        release(conn, healthy: true)
        guard resp.ok else {
            throw Self.failure(message: resp.error ?? "unknown error", errno: resp.errno)
        }
        return resp
    }

    private static func failure(message: String, errno name: String?) -> NSError {
        let text = message.lowercased()
        let code: Int32
        if let name, let known = errnoByName[name] {
            code = known
        } else if text.contains("no such file") || text.contains("not_found") || text.contains("not found") {
            code = ENOENT
        } else if text.contains("not empty") {
            code = ENOTEMPTY
        } else if text.contains("exist") || text.contains("conflict") {
            code = EEXIST
        } else if text.contains("permission") || text.contains("read-only") || text.contains("refused") {
            code = EACCES
        } else {
            code = EIO
        }
        // A missing file is an ordinary outcome; everything else is worth a
        // line in the unified log when a mount misbehaves.
        if code != ENOENT {
            log.error("kongd refused \(message, privacy: .public)")
        }
        return NSError(
            domain: NSPOSIXErrorDomain,
            code: Int(code),
            userInfo: [NSLocalizedDescriptionKey: "kongws: \(message)"]
        )
    }

    func stat(_ path: String) throws -> WSFSStatWire {
        guard let st = try call(BridgeReq(op: "stat", path: path)).stat else {
            throw BridgeError(errno: EIO, message: "stat reply carried no metadata").nsError
        }
        return st
    }

    /// Returns the listing page that starts at `offset`. A new listing starts
    /// with `verifier` nil; a continued one passes the verifier of its first page.
    func readdirPage(_ path: String, offset: Int, verifier: UInt64?) throws -> WSFSPageWire {
        let resp = try call(BridgeReq(
            op: "readdir",
            path: path,
            offset: Int64(offset),
            length: Self.directoryPageEntries,
            verifier: verifier
        ))
        guard let pageVerifier = resp.verifier else {
            throw BridgeError(errno: EIO, message: "readdir reply was incomplete").nsError
        }
        // kongd leaves an empty page and a zero count out of its reply.
        return WSFSPageWire(entries: resp.entries ?? [], verifier: pageVerifier, total: resp.total ?? 0)
    }

    /// Reads at most `length` bytes. A result shorter than requested means the
    /// file ended inside the range.
    func read(_ path: String, offset: Int64, length: Int) throws -> Data {
        let resp = try call(BridgeReq(op: "read", path: path, offset: offset, length: length))
        guard let b64 = resp.data_b64 else { return Data() }
        guard let data = Data(base64Encoded: b64) else {
            throw BridgeError(errno: EIO, message: "read reply was not base64").nsError
        }
        return data
    }

    func write(_ path: String, offset: Int64, data: Data, create: Bool, truncate: Bool, exclusive: Bool, mode: UInt32?) throws {
        _ = try call(BridgeReq(
            op: "write",
            path: path,
            offset: offset,
            data_b64: data.base64EncodedString(),
            mode: mode,
            create: create ? true : nil,
            truncate: truncate ? true : nil,
            exclusive: exclusive ? true : nil
        ))
    }

    func truncate(_ path: String, size: Int64) throws {
        _ = try call(BridgeReq(op: "truncate", path: path, size: size))
    }

    func mkdir(_ path: String, mode: UInt32) throws {
        _ = try call(BridgeReq(op: "mkdir", path: path, mode: mode))
    }

    func symlink(_ path: String, target: String) throws {
        _ = try call(BridgeReq(op: "symlink", path: path, target: target))
    }

    /// Changes the permission bits and file times that were requested. A nil
    /// argument leaves that property alone.
    func setattr(_ path: String, mode: UInt32?, mtimeMs: Int64?, atimeMs: Int64?) throws {
        _ = try call(BridgeReq(op: "setattr", path: path, mode: mode, mtime_ms: mtimeMs, atime_ms: atimeMs))
    }

    func rename(_ oldPath: String, to newPath: String) throws {
        _ = try call(BridgeReq(op: "rename", path: oldPath, new_path: newPath))
    }

    func remove(_ path: String, recursive: Bool) throws {
        _ = try call(BridgeReq(op: "remove", path: path, recursive: recursive ? true : nil))
    }
}
