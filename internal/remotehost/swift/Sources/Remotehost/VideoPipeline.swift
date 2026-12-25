import CoreMedia
import CoreVideo
import Foundation

/// A picture of the screen, its place in time, and when it was taken.
typealias CapturedSample = (CVPixelBuffer, CMTime, Int64)

/// A screen, which goes on changing while its pictures are encoded.
protocol PictureSource: AnyObject, Sendable {
    /// Returns the newest picture of the screen if it is newer than `sample`.
    func newest(than sample: CapturedSample) -> CapturedSample
    func checkActive() throws
}

/// What the pictures of a stream have to be.
struct VideoFormat {
    var codec: Codec
    var width: Int
    var height: Int
    var fps: Int
    var preset: String
    var hdr = false
    var chroma444 = false

    func encoder() throws -> VideoEncoder {
        try VideoEncoder(codec: codec, width: width, height: height, fps: fps, preset: preset, hdr: hdr, chroma444: chroma444)
    }
}

/// Encodes the pictures of a screen for one stream. Where the encoder lets it,
/// it chooses the quality of every picture, and sends the last one again until
/// it is fine when nothing new comes.
final class VideoPipeline: @unchecked Sendable {
    private let source: PictureSource
    private let control: EncoderControl
    private let emitter: VideoPipelineEmitter
    private let replay: @Sendable () -> Void
    private var format: VideoFormat
    private var encoder: VideoEncoder
    private var rebuilt = false
    private let look = PictureLook()
    private let quality = PictureQuality()

    private let lock = NSLock()
    private var taken = 0 // pictures so far

    /// `replay` has the source send its last picture once more.
    init(_ format: VideoFormat, source: PictureSource, control: EncoderControl,
         into continuation: AsyncThrowingStream<Frame, Error>.Continuation, replay: @escaping @Sendable () -> Void) throws {
        self.format = format
        self.source = source
        self.control = control
        self.replay = replay
        encoder = try format.encoder()
        emitter = VideoPipelineEmitter(continuation: continuation, control: control)
        control.attach(encoder)
        control.setKeyframeWake(replay)
    }

    func run(_ samples: AsyncThrowingStream<CapturedSample, Error>) async throws {
        defer {
            control.setKeyframeWake(nil)
            encoder.cancelPipeline()
        }
        var lastTime = CMTime.invalid
        var lastLoopUs: Int64 = 0
        for try await sample in samples {
            if lastTime.isNumeric, CMTimeCompare(sample.1, lastTime) <= 0 {
                continue // it was taken after the last hold
            }
            var sample = sample
            if await control.waitWhileHeld() {
                sample = source.newest(than: sample)
                quality.roadIsFree()
            }
            lastTime = sample.1
            try Task.checkCancellation()
            try source.checkActive()
            guard try emitter.checkState() else { break }
            let nowUs = diagNowUs()
            control.recordConsumed(gapUs: lastLoopUs == 0 ? 0 : max(0, nowUs - lastLoopUs))
            lastLoopUs = nowUs
            await encode(sample, captureDelayUs: sample.2 > 0 ? max(1, nowUs - sample.2) : 0)
        }
        await encoder.waitIdle()
        _ = try emitter.checkState()
    }

    private func encode(_ sample: CapturedSample, captureDelayUs: Int64) async {
        let (pixels, time, _) = sample
        await fit(to: pixels)
        let full = control.takeKeyframe(requested: emitter.consumeForceKeyframe(), urgent: rebuilt)
        rebuilt = false
        let number = lock.withLock {
            taken += 1
            return taken
        }
        guard encoder.setsQuality else {
            await encoder.submitPipelined(pixels, time: time, forceKeyframe: full, captureDelayUs: captureDelayUs, control: control) { [emitter] result in
                emitter.handleEncoded(result, wasForcedKeyframe: full)
            }
            return
        }
        await encoder.waitIdle() // what the last picture has cost counts for this one
        let chosen = quality.choose(look.change(to: pixels, full: full, reach: encoder.reach), full: full, pixels: format.width * format.height,
                                    rate: Double(encoder.wantedBitrate), now: Double(diagNowUs()) / 1e6)
        look.sent(at: chosen)
        await encoder.submitPipelined(pixels, time: time, forceKeyframe: full, quality: chosen, captureDelayUs: captureDelayUs, control: control) { [self, encoder, quality] result in
            if case .success(let frame?) = result {
                quality.made(bytes: frame.data.count)
            }
            emitter.handleEncoded(result, wasForcedKeyframe: full)
            if let wait = quality.again(rate: Double(encoder.wantedBitrate), now: Double(diagNowUs()) / 1e6) {
                sharpen(after: wait, unlessAfter: number)
            }
        }
    }

    /// Sends the last picture again if no other one has been taken by then.
    private func sharpen(after seconds: Double, unlessAfter number: Int) {
        DispatchQueue.global(qos: .userInteractive).asyncAfter(deadline: .now() + seconds) { [weak self] in
            guard let self, lock.withLock({ self.taken == number }) else { return }
            replay()
        }
    }

    /// Makes another encoder when the pictures have another size.
    private func fit(to pixels: CVPixelBuffer) async {
        let width = CVPixelBufferGetWidth(pixels) & ~1, height = CVPixelBufferGetHeight(pixels) & ~1
        guard width >= 2, height >= 2, width != format.width || height != format.height else { return }
        await encoder.waitIdle()
        var next = format
        (next.width, next.height) = (width, height)
        guard let other = try? next.encoder() else { return }
        encoder.cancelPipeline()
        format = next
        encoder = other
        control.attach(other)
        emitter.markNeedsKeyframe()
        rebuilt = true
        control.record { diag in diag.encRebuilds += 1 }
    }
}

private final class VideoPipelineEmitter: @unchecked Sendable {
    private let lock = NSLock()
    private let continuation: AsyncThrowingStream<Frame, Error>.Continuation
    private let control: EncoderControl
    private var pendingForceKeyframe = true
    private var awaitingKeyframeOutput = true
    private var terminated = false
    private var failure: Error?

    init(continuation: AsyncThrowingStream<Frame, Error>.Continuation, control: EncoderControl) {
        self.continuation = continuation
        self.control = control
    }

    func markNeedsKeyframe() {
        lock.withLock {
            pendingForceKeyframe = true
            awaitingKeyframeOutput = true
        }
    }

    func consumeForceKeyframe() -> Bool {
        lock.withLock {
            let force = pendingForceKeyframe
            pendingForceKeyframe = false
            return force
        }
    }

    func checkState() throws -> Bool {
        try lock.withLock {
            if let failure { throw failure }
            return !terminated
        }
    }

    func handleEncoded(_ result: Result<Frame?, Error>, wasForcedKeyframe: Bool) {
        lock.withLock {
            guard !terminated, failure == nil else { return }
            switch result {
            case .failure(let err):
                failure = err
            case .success(let maybeFrame):
                guard let encoded = maybeFrame else {
                    if wasForcedKeyframe {
                        pendingForceKeyframe = true
                        awaitingKeyframeOutput = true
                    }
                    return
                }
                if awaitingKeyframeOutput && !encoded.keyframe {
                    control.record { diag in diag.preIDRDropped += 1 }
                    return
                }
                let yieldResult = continuation.yield(encoded)
                switch yieldResult {
                case .terminated:
                    terminated = true
                case .dropped:
                    control.record { diag in diag.yieldDropped += 1 }
                    pendingForceKeyframe = true
                    awaitingKeyframeOutput = true
                case .enqueued:
                    if encoded.keyframe {
                        awaitingKeyframeOutput = false
                    }
                @unknown default:
                    if encoded.keyframe {
                        awaitingKeyframeOutput = false
                    }
                }
            }
        }
    }
}
