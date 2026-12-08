import Foundation
import IrohLib

func makeEndpoint() throws -> any Endpoint {
    NativeIrohEndpoint()
}

/// Fault injection is for the in-process mesh test, which runs on computers.
func makeFaults() throws -> any Faults {
    throw NativeError.unsupported
}

private func hexToData(_ hex: String) -> Data? {
    let clean = hex.trimmingCharacters(in: .whitespacesAndNewlines)
    guard clean.count % 2 == 0 else { return nil }
    var out = Data(capacity: clean.count / 2)
    var idx = clean.startIndex
    while idx < clean.endIndex {
        let next = clean.index(idx, offsetBy: 2)
        guard let byte = UInt8(clean[idx..<next], radix: 16) else { return nil }
        out.append(byte)
        idx = next
    }
    return out
}

private func endpointInfo(from ep: IrohLib.Endpoint) -> EndpointInfo {
    let addr = ep.addr()
    let relay = addr.relayUrl() ?? ""
    return EndpointInfo(
        endpointID: ep.id().description,
        relayURL: relay,
        relayConnected: !relay.isEmpty,
        relayError: "",
        directAddrs: addr.directAddresses()
    )
}

final class NativeIrohEndpoint: Endpoint, @unchecked Sendable {
    private let lock = NSLock()
    private var ep: IrohLib.Endpoint?

    private func current() throws -> IrohLib.Endpoint {
        lock.lock()
        let cur = ep
        lock.unlock()
        guard let cur, !cur.isClosed() else { throw NativeError.closed }
        return cur
    }

    func start(cfg: EndpointConfig) async throws -> EndpointInfo {
        let prev: IrohLib.Endpoint? = lock.withLock {
            let old = ep
            ep = nil
            return old
        }
        if let prev {
            try? await prev.close()
        }

        let customRelays = cfg.relayURL
            .components(separatedBy: CharacterSet(charactersIn: ",; \t\r\n"))
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }

        let preset: IrohLib.Preset
        if cfg.disableDiscovery {
            preset = IrohLib.presetMinimal()
        } else if cfg.disableDefaultRelays && customRelays.isEmpty {
            preset = IrohLib.presetN0DisableRelay()
        } else {
            preset = IrohLib.presetN0()
        }

        let defaultGlobalRelays = [
            "https://use1-1.relay.n0.iroh.link.",
            "https://usw1-1.relay.n0.iroh.link.",
            "https://euc1-1.relay.n0.iroh.link.",
            "https://aps1-1.relay.n0.iroh.link.",
        ]

        var relayMode: IrohLib.RelayMode? = nil
        if !customRelays.isEmpty {
            if cfg.disableDefaultRelays {
                relayMode = try IrohLib.RelayMode.customFromUrls(urls: customRelays)
            } else {
                var merged: [String] = []
                var seen = Set<String>()
                for raw in customRelays + defaultGlobalRelays {
                    let key = raw.trimmingCharacters(in: CharacterSet(charactersIn: "/")).lowercased()
                    if seen.insert(key).inserted {
                        merged.append(raw)
                    }
                }
                relayMode = try IrohLib.RelayMode.customFromUrls(urls: merged)
            }
        } else if cfg.disableDefaultRelays {
            relayMode = IrohLib.RelayMode.disabled()
        }

        var secretKeyData: Data? = nil
        let keyRaw = cfg.secretKeyHex.trimmingCharacters(in: .whitespacesAndNewlines)
        if !keyRaw.isEmpty {
            guard let decoded = hexToData(keyRaw), decoded.count == 32 else {
                throw NSError(domain: "irohp2p", code: 1, userInfo: [NSLocalizedDescriptionKey: "invalid iroh secret key hex"])
            }
            secretKeyData = decoded
        }

        var alpns: [Data]? = nil
        let alpnRaw = cfg.alpn.trimmingCharacters(in: .whitespacesAndNewlines)
        if !alpnRaw.isEmpty {
            alpns = [Data(alpnRaw.utf8)]
        }

        let opts = IrohLib.EndpointOptions(
            preset: preset,
            bindAddr: nil,
            secretKey: secretKeyData,
            alpns: alpns,
            relayMode: relayMode,
            protocols: nil
        )
        let bound = try await IrohLib.Endpoint.bind(options: opts)
        lock.withLock {
            ep = bound
        }
        return endpointInfo(from: bound)
    }

    func info() throws -> EndpointInfo {
        let cur = try current()
        return endpointInfo(from: cur)
    }

    func waitOnline() async throws -> EndpointInfo {
        let cur = try current()
        await cur.online()
        return endpointInfo(from: cur)
    }

    func accept() async throws -> any Conn {
        while true {
            try Task.checkCancellation()
            let cur = try current()
            guard let incoming = await cur.acceptNext() else {
                throw NativeError.closed
            }
            do {
                let accepting = try await incoming.accept()
                let connection = try await accepting.connect()
                return NativeIrohConn(conn: connection)
            } catch {
                if Task.isCancelled {
                    throw error
                }
                if cur.isClosed() {
                    throw NativeError.closed
                }
                // A single peer's QUIC handshake failed or aborted; keep accepting subsequent peers.
                continue
            }
        }
    }

    func connect(peer: PeerAddr, alpn: String) async throws -> any Conn {
        let cur = try current()
        let peerID = try IrohLib.EndpointId.fromString(s: peer.endpointID.trimmingCharacters(in: .whitespacesAndNewlines))
        let relay = peer.relayURL.trimmingCharacters(in: .whitespacesAndNewlines)
        let addr = IrohLib.EndpointAddr(
            id: peerID,
            relayUrl: relay.isEmpty ? nil : relay,
            addresses: peer.directAddrs
        )
        let connection = try await cur.connect(addr: addr, alpn: Data(alpn.trimmingCharacters(in: .whitespacesAndNewlines).utf8))
        return NativeIrohConn(conn: connection)
    }

    func addPeerAddr(peer: PeerAddr) throws {
        // Legacy iroh-ffi 1.2 wrapper does not expose MemoryLookup; the unified
        // Rust iroh 1.5 XCFramework implements dynamic LAN/mesh address injection.
        _ = try current()
    }

    func networkChanged() throws {
        // Iroh on iOS monitors interface transitions internally via NWPathMonitor.
        _ = try current()
    }

    /// iroh-ffi has no custom transports, so the phone has no tailnet path of
    /// its own; with the Tailscale app it reaches tailnet addresses as direct
    /// ones.
    func setTailnet(cfg: TailnetConfig) async throws -> TailnetInfo {
        throw NativeError.unsupported
    }

    func close() throws {
        lock.lock()
        let prev = ep
        ep = nil
        lock.unlock()
        guard let prev else { return }
        let sem = DispatchSemaphore(value: 0)
        Task.detached {
            try? await prev.close()
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + .seconds(2))
    }
}

final class NativeIrohConn: Conn, @unchecked Sendable {
    private let conn: IrohLib.Connection

    init(conn: IrohLib.Connection) {
        self.conn = conn
    }

    func info() throws -> ConnInfo {
        let paths = conn.paths()
        var pathKind = "p2p"
        var rttMs: Int64 = Int64(conn.rtt() ?? 0)
        if let sel = paths.first(where: { $0.isSelected }) {
            if sel.isIp {
                pathKind = "direct"
            } else if sel.isRelay {
                pathKind = "relay"
            }
            rttMs = Int64(sel.rttMs)
        } else if paths.contains(where: { $0.isIp }) {
            pathKind = "direct"
        } else if paths.contains(where: { $0.isRelay }) {
            pathKind = "relay"
        }
        return ConnInfo(
            remoteID: conn.remoteId().description,
            pathKind: pathKind,
            rttMs: rttMs,
            selectedAddr: "",
            relayURL: ""
        )
    }

    func stats() throws -> ConnStats {
        let ci = try info()
        return ConnStats(
            pathKind: ci.pathKind,
            rttMs: ci.rttMs,
            selectedAddr: ci.selectedAddr,
            relayURL: ci.relayURL,
            sentPackets: 0,
            lostPackets: 0,
            sentBytes: 0,
            lostBytes: 0,
            udpBytesTx: 0,
            udpBytesRx: 0,
            currentMTU: Int64(conn.maxDatagramSize() ?? 0),
            bandwidthEstimate: 0,
            blackHolesDetected: 0
        )
    }

    func openStream() async throws -> any BiStream {
        let bi = try await conn.openBi()
        return NativeIrohStream(send: bi.send(), recv: bi.recv())
    }

    func acceptStream() async throws -> any BiStream {
        let bi = try await conn.acceptBi()
        return NativeIrohStream(send: bi.send(), recv: bi.recv())
    }

    func sendDatagram(data: Data) throws {
        try conn.sendDatagram(data: data)
    }

    func readDatagram() async throws -> Data {
        try await conn.readDatagram()
    }

    func maxDatagramSize() throws -> Int {
        Int(conn.maxDatagramSize() ?? 0)
    }

    func closeReplaced() throws {
        try? conn.close(errorCode: 1, reason: Data("replaced".utf8))
    }

    func close() throws {
        try? conn.close(errorCode: 0, reason: Data("closed".utf8))
    }
}

final class NativeIrohStream: BiStream, @unchecked Sendable {
    private static let readBufferHighWater = 512 * 1024
    private static let readBufferLowWater = 256 * 1024

    private let sendStream: IrohLib.SendStream
    private let recvStream: IrohLib.RecvStream
    private let stateLock = NSLock()
    private var isClosed = false

    // Single-pump buffered reader: never cancels recvStream.read on Go deadline
    // timeouts or WakeRead, preventing lost bytes and concurrent UniFFI reads.
    private var readPumpStarted = false
    private var readPumpTask: Task<Void, Never>?
    private var pendingReadData = Data()
    private var readEOF = false
    private var readError: Error?
    private var readWaiter: DispatchSemaphore?
    private var readSpaceWaiter: DispatchSemaphore?
    private var readWoken = false

    // Serialized writer: at most one sendStream.write in flight at a time.
    private var writeInFlight = false
    private var writeResult: Result<UInt64, Error>?
    private var writeWaiter: DispatchSemaphore?
    private var writeWoken = false

    init(send: IrohLib.SendStream, recv: IrohLib.RecvStream) {
        self.sendStream = send
        self.recvStream = recv
    }

    private func ensureReadPumpLocked() {
        if readPumpStarted || isClosed || readEOF || readError != nil {
            return
        }
        readPumpStarted = true
        let recv = recvStream
        readPumpTask = Task.detached { [weak self] in
            while let self {
                // Apply backpressure when buffered unread bytes exceed high water.
                var spaceSem: DispatchSemaphore?
                self.stateLock.lock()
                if self.isClosed {
                    self.stateLock.unlock()
                    return
                }
                if self.pendingReadData.count >= Self.readBufferHighWater {
                    let sem = DispatchSemaphore(value: 0)
                    self.readSpaceWaiter = sem
                    spaceSem = sem
                }
                self.stateLock.unlock()
                if let spaceSem {
                    spaceSem.wait()
                    self.stateLock.lock()
                    if self.readSpaceWaiter === spaceSem {
                        self.readSpaceWaiter = nil
                    }
                    let closed = self.isClosed
                    self.stateLock.unlock()
                    if closed {
                        return
                    }
                }

                do {
                    let chunk = try await recv.read(sizeLimit: 65536)
                    self.stateLock.lock()
                    if chunk.isEmpty {
                        self.readEOF = true
                    } else {
                        self.pendingReadData.append(chunk)
                    }
                    let waiter = self.readWaiter
                    self.readWaiter = nil
                    let done = self.readEOF || self.isClosed
                    self.stateLock.unlock()
                    waiter?.signal()
                    if done {
                        return
                    }
                } catch {
                    self.stateLock.lock()
                    if self.isClosed {
                        self.readEOF = true
                    } else if let irohErr = error as? IrohError, irohErr.isKind(kind: .closed) {
                        self.readEOF = true
                    } else {
                        self.readError = error
                    }
                    let waiter = self.readWaiter
                    self.readWaiter = nil
                    self.stateLock.unlock()
                    waiter?.signal()
                    return
                }
            }
        }
    }

    func read(maxBytes: Int, timeoutMs: Int64) throws -> Data {
        let limit = max(1, min(maxBytes, 65536))
        let deadline: DispatchTime? = timeoutMs >= 0
            ? .now() + .milliseconds(Int(timeoutMs))
            : nil

        while true {
            stateLock.lock()
            if !pendingReadData.isEmpty {
                let n = min(limit, pendingReadData.count)
                let out = Data(pendingReadData.prefix(n))
                pendingReadData.removeFirst(n)
                var spaceWaiter: DispatchSemaphore?
                if pendingReadData.count <= Self.readBufferLowWater {
                    spaceWaiter = readSpaceWaiter
                    readSpaceWaiter = nil
                }
                stateLock.unlock()
                spaceWaiter?.signal()
                return out
            }
            if isClosed {
                stateLock.unlock()
                throw NativeError.closed
            }
            if readEOF {
                stateLock.unlock()
                throw Irohp2pError.eof
            }
            if let err = readError {
                stateLock.unlock()
                throw err
            }
            if readWoken {
                readWoken = false
                stateLock.unlock()
                throw Irohp2pError.woken
            }
            ensureReadPumpLocked()
            let sem = DispatchSemaphore(value: 0)
            readWaiter = sem
            stateLock.unlock()

            let timedOut: Bool
            if let deadline {
                timedOut = sem.wait(timeout: deadline) == .timedOut
            } else {
                sem.wait()
                timedOut = false
            }

            stateLock.lock()
            if readWaiter === sem {
                readWaiter = nil
            }
            let hasPending = !pendingReadData.isEmpty || isClosed || readEOF || readError != nil
            let woken = readWoken
            if woken && !hasPending {
                readWoken = false
            }
            stateLock.unlock()

            if hasPending {
                continue
            }
            if woken {
                throw Irohp2pError.woken
            }
            if timedOut {
                throw Irohp2pError.timeout
            }
        }
    }

    func write(data: Data, timeoutMs: Int64) throws -> Int {
        if data.isEmpty {
            stateLock.lock()
            let closed = isClosed
            stateLock.unlock()
            if closed {
                throw NativeError.closed
            }
            return 0
        }

        let deadline: DispatchTime? = timeoutMs >= 0
            ? .now() + .milliseconds(Int(timeoutMs))
            : nil

        // Wait for any previous timed-out write to drain before issuing another
        // write on the same SendStream.
        while true {
            stateLock.lock()
            if isClosed {
                stateLock.unlock()
                throw NativeError.closed
            }
            if !writeInFlight {
                writeInFlight = true
                writeResult = nil
                writeWoken = false
                let sem = DispatchSemaphore(value: 0)
                writeWaiter = sem
                stateLock.unlock()

                let send = sendStream
                Task.detached { [weak self] in
                    let res: Result<UInt64, Error>
                    do {
                        let n = try await send.write(buf: data)
                        res = .success(n)
                    } catch {
                        res = .failure(error)
                    }
                    guard let self else { return }
                    self.stateLock.lock()
                    self.writeResult = res
                    self.writeInFlight = false
                    let waiter = self.writeWaiter
                    self.writeWaiter = nil
                    self.stateLock.unlock()
                    waiter?.signal()
                }

                let timedOut: Bool
                if let deadline {
                    timedOut = sem.wait(timeout: deadline) == .timedOut
                } else {
                    sem.wait()
                    timedOut = false
                }

                stateLock.lock()
                if writeWaiter === sem {
                    writeWaiter = nil
                }
                let res = writeResult
                if res != nil {
                    writeResult = nil
                }
                let closed = isClosed
                let woken = writeWoken
                writeWoken = false
                stateLock.unlock()

                if let res {
                    switch res {
                    case .success(let n):
                        return Int(n)
                    case .failure(let err):
                        if closed {
                            throw NativeError.closed
                        }
                        throw err
                    }
                }
                if closed {
                    throw NativeError.closed
                }
                if woken {
                    throw Irohp2pError.woken
                }
                if timedOut {
                    throw Irohp2pError.timeout
                }
                throw Irohp2pError.woken
            }

            if writeWoken {
                writeWoken = false
                stateLock.unlock()
                throw Irohp2pError.woken
            }
            let sem = DispatchSemaphore(value: 0)
            writeWaiter = sem
            stateLock.unlock()

            let timedOut: Bool
            if let deadline {
                timedOut = sem.wait(timeout: deadline) == .timedOut
            } else {
                sem.wait()
                timedOut = false
            }

            stateLock.lock()
            if writeWaiter === sem {
                writeWaiter = nil
            }
            let closed = isClosed
            let woken = writeWoken
            if woken {
                writeWoken = false
            }
            stateLock.unlock()

            if closed {
                throw NativeError.closed
            }
            if woken {
                throw Irohp2pError.woken
            }
            if timedOut {
                throw Irohp2pError.timeout
            }
        }
    }

    func wakeRead() {
        stateLock.lock()
        readWoken = true
        let w = readWaiter
        readWaiter = nil
        stateLock.unlock()
        w?.signal()
    }

    func wakeWrite() {
        stateLock.lock()
        writeWoken = true
        let w = writeWaiter
        writeWaiter = nil
        stateLock.unlock()
        w?.signal()
    }

    func setPriority(priority: Int) throws {
        // iroh-ffi 1.2 SendStream does not expose set_priority; becomes live
        // when linked with Kong's unified Rust iroh 1.5 XCFramework.
        _ = priority
    }

    func reset(code: UInt32) throws {
        let sem = DispatchSemaphore(value: 0)
        Task.detached { [sendStream] in
            try? await sendStream.reset(errorCode: UInt64(code))
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + .milliseconds(500))
    }

    func stopSending(code: UInt32) throws {
        let sem = DispatchSemaphore(value: 0)
        Task.detached { [recvStream] in
            try? await recvStream.stop(errorCode: UInt64(code))
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + .milliseconds(500))
    }

    func closeWrite() throws {
        let sem = DispatchSemaphore(value: 0)
        Task.detached { [sendStream] in
            try? await sendStream.finish()
            sem.signal()
        }
        _ = sem.wait(timeout: .now() + .milliseconds(500))
    }

    func close() throws {
        stateLock.lock()
        isClosed = true
        let rw = readWaiter
        readWaiter = nil
        let sw = readSpaceWaiter
        readSpaceWaiter = nil
        let ww = writeWaiter
        writeWaiter = nil
        let pump = readPumpTask
        readPumpTask = nil
        stateLock.unlock()
        rw?.signal()
        sw?.signal()
        ww?.signal()
        pump?.cancel()
        Task.detached { [sendStream, recvStream] in
            try? await sendStream.finish()
            try? await recvStream.stop(errorCode: 0)
        }
    }
}
