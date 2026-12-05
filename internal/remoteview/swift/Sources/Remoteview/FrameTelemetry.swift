import Foundation
import QuartzCore

/// Tracks frame decode latency, live bitrate, displayed FPS, stutter events
/// (>= 50ms inter-frame lateness), and a rolling 40-bucket timeline matching
/// open-screen-sharing's DebugInfoMonitor / StutterTimeline.
final class FrameTelemetry: @unchecked Sendable {
    static let bucketCount = 40
    static let bucketSeconds: CFTimeInterval = 2.0
    static let stutterThresholdMs: Double = 50.0
    static let maxTimelineMs: Double = 200.0

    private let lock = NSLock()
    private var decoded: Int64 = 0
    private var dropped: Int64 = 0
    private var stutters: Int64 = 0
    private var skippedPresents: Int64 = 0
    private var decodeMsAvg: Double = 0
    private var renderMsAvg: Double = 0

    // Rolling 1-second FPS & bitrate window
    private var windowStart: CFTimeInterval = 0
    private var windowFrames: Int = 0
    private var windowBytes: Int64 = 0
    private var shownFPS: Double = 0
    private var bitrateBps: Double = 0

    // Stutter timeline buckets (max lateness in ms per 2s bucket)
    private var lastFrameAt: CFTimeInterval = 0
    private var lastPTSMicros: Int64 = 0
    private var hasLastPTS = false
    private var bucketStart: CFTimeInterval = 0
    private var buckets: [Double] = Array(repeating: 0, count: bucketCount)

    func recordFrame(bytes: Int, decodeDurationMs: Double, ptsMicros: Int64 = 0) {
        let now = CACurrentMediaTime()
        lock.withLock {
            decoded += 1
            if decodeMsAvg == 0 {
                decodeMsAvg = decodeDurationMs
            } else {
                decodeMsAvg = decodeMsAvg * 0.85 + decodeDurationMs * 0.15
            }

            if windowStart == 0 {
                windowStart = now
                bucketStart = now
            }
            windowFrames += 1
            windowBytes += Int64(bytes)
            let winElapsed = now - windowStart
            if winElapsed >= 1.0 {
                shownFPS = Double(windowFrames) / winElapsed
                bitrateBps = Double(windowBytes * 8) / winElapsed
                windowFrames = 0
                windowBytes = 0
                windowStart = now
            }

            advanceBucketsLocked(now: now)
            if lastFrameAt > 0 {
                if hasLastPTS && ptsMicros > 0 && ptsMicros <= lastPTSMicros {
                    // Non-monotonic PTS (stream switch or 32-bit RTP timestamp wrap):
                    // realign gap baseline instead of counting a false stutter.
                } else {
                    let wallGapMs = (now - lastFrameAt) * 1000.0
                    // Compare arrival gap against source capture PTS delta so
                    // ScreenCaptureKit static-desktop pauses are never falsely
                    // counted as network/decode stutters.
                    var expectedMs = shownFPS > 10 ? (1000.0 / max(shownFPS, 24.0)) : 33.3
                    if hasLastPTS && ptsMicros > lastPTSMicros {
                        let ptsGapMs = Double(ptsMicros - lastPTSMicros) / 1000.0
                        if ptsGapMs > 0 && ptsGapMs < 5000.0 {
                            expectedMs = max(expectedMs, ptsGapMs)
                        }
                    }
                    if wallGapMs < 2000.0 {
                        let lateness = max(0, wallGapMs - expectedMs)
                        if lateness >= Self.stutterThresholdMs {
                            stutters += 1
                        }
                        let idx = buckets.count - 1
                        buckets[idx] = min(Self.maxTimelineMs, max(buckets[idx], lateness))
                    }
                }
            }
            lastFrameAt = now
            if ptsMicros > 0 {
                lastPTSMicros = ptsMicros
                hasLastPTS = true
            }
        }
    }

    func recordDrop() {
        lock.withLock { dropped += 1 }
    }

    func recordDecodeOnly(decodeDurationMs: Double) {
        lock.withLock {
            skippedPresents += 1
            if decodeMsAvg == 0 {
                decodeMsAvg = decodeDurationMs
            } else {
                decodeMsAvg = decodeMsAvg * 0.85 + decodeDurationMs * 0.15
            }
        }
    }

    func recordRender(durationMs: Double) {
        lock.withLock {
            if renderMsAvg == 0 {
                renderMsAvg = durationMs
            } else {
                renderMsAvg = renderMsAvg * 0.85 + durationMs * 0.15
            }
        }
    }

    func currentRenderMs() -> Double {
        lock.withLock { renderMsAvg }
    }

    func resetGap() {
        lock.withLock {
            lastFrameAt = 0
            lastPTSMicros = 0
            hasLastPTS = false
        }
    }

    func reset() {
        lock.withLock {
            windowStart = 0
            windowFrames = 0
            windowBytes = 0
            shownFPS = 0
            bitrateBps = 0
            lastFrameAt = 0
            lastPTSMicros = 0
            hasLastPTS = false
            bucketStart = 0
            stutters = 0
            skippedPresents = 0
            decodeMsAvg = 0
            renderMsAvg = 0
            buckets = Array(repeating: 0, count: Self.bucketCount)
        }
    }

    func snapshot() -> FrameStats {
        let now = CACurrentMediaTime()
        return lock.withLock {
            if windowStart > 0 {
                let winElapsed = now - windowStart
                if winElapsed >= 1.5 {
                    shownFPS = Double(windowFrames) / winElapsed
                    bitrateBps = Double(windowBytes * 8) / winElapsed
                    windowFrames = 0
                    windowBytes = 0
                    windowStart = now
                }
            }
            advanceBucketsLocked(now: now)
            return FrameStats(
                decoded: decoded,
                dropped: dropped,
                shownFPS: shownFPS,
                decodeMs: decodeMsAvg,
                bitrateBps: bitrateBps,
                stutters: stutters,
                timeline: buckets
            )
        }
    }

    private func advanceBucketsLocked(now: CFTimeInterval) {
        guard bucketStart > 0 else { return }
        let steps = Int((now - bucketStart) / Self.bucketSeconds)
        guard steps > 0 else { return }
        if steps >= Self.bucketCount {
            buckets = Array(repeating: 0, count: Self.bucketCount)
        } else {
            buckets.removeFirst(steps)
            buckets.append(contentsOf: repeatElement(0, count: steps))
        }
        bucketStart += Double(steps) * Self.bucketSeconds
    }
}
