import AVFoundation
import Foundation
import VideoToolbox

func makeVideoMaker() throws -> any VideoMaker { FileVideoMaker() }

/// Makes light pieces of a video file: AVFoundation decodes the piece, turns
/// and shrinks its pictures, and VideoToolbox encodes them.
final class FileVideoMaker: VideoMaker, @unchecked Sendable {
    func look(path: String) async throws -> VideoLook {
        let asset = AVURLAsset(url: URL(fileURLWithPath: path))
        guard let track = try await asset.loadTracks(withMediaType: .video).first else {
            throw VideoMakerError("the file has no video that this Mac can read")
        }
        guard try await track.load(.isDecodable) else {
            throw VideoMakerError("this Mac has no decoder for the video")
        }
        let shown = try await shownSize(track)
        let duration = try await asset.load(.duration)
        let fps = try await track.load(.nominalFrameRate)
        let audio = try await !asset.loadTracks(withMediaType: .audio).isEmpty
        return VideoLook(
            durationUs: duration.isNumeric ? duration.convertScale(1_000_000, method: .default).value : 0,
            width: Int(shown.width.rounded()), height: Int(shown.height.rounded()),
            fps: Double(fps), audio: audio)
    }

    func make(path: String, piece: VideoPiece) async throws -> VideoMade {
        let asset = AVURLAsset(url: URL(fileURLWithPath: path))
        guard let track = try await asset.loadTracks(withMediaType: .video).first else {
            throw VideoMakerError("the file has no video that this Mac can read")
        }
        let out = FileManager.default.temporaryDirectory
            .appendingPathComponent("kong-video-\(UUID().uuidString).mp4")
        defer { try? FileManager.default.removeItem(at: out) }
        let writer = try AVAssetWriter(outputURL: out, fileType: .mp4)

        let pictures = try await pictureReader(asset, track, piece)
        let pictureInput = AVAssetWriterInput(mediaType: .video, outputSettings: [
            AVVideoCodecKey: AVVideoCodecType.h264,
            AVVideoWidthKey: piece.width,
            AVVideoHeightKey: piece.height,
            AVVideoColorPropertiesKey: hdColors,
            AVVideoCompressionPropertiesKey: [
                AVVideoAverageBitRateKey: piece.videoBps,
                // Twice the average in any second at most (in bytes), so that no piece
                // is much larger than the line was judged to carry.
                kVTCompressionPropertyKey_DataRateLimits as String: [piece.videoBps / 4, 1],
                AVVideoProfileLevelKey: AVVideoProfileLevelH264HighAutoLevel,
                AVVideoAllowFrameReorderingKey: false,
                AVVideoMaxKeyFrameIntervalKey: 100_000,
                AVVideoExpectedSourceFrameRateKey: piece.fps,
            ] as [String: Any],
        ])
        writer.add(pictureInput)
        var feeds = [Feed(reader: pictures.reader, output: pictures.output, input: pictureInput)]

        if piece.audioTo > piece.audioFrom,
           let sound = try await asset.loadTracks(withMediaType: .audio).first {
            let reader = try AVAssetReader(asset: asset)
            reader.timeRange = CMTimeRange(
                start: CMTime(value: piece.audioFrom, timescale: 48000),
                end: CMTime(value: piece.audioTo, timescale: 48000))
            let output = AVAssetReaderTrackOutput(track: sound, outputSettings: [
                AVFormatIDKey: kAudioFormatLinearPCM, AVSampleRateKey: 48000, AVNumberOfChannelsKey: 2,
                AVLinearPCMBitDepthKey: 16, AVLinearPCMIsFloatKey: false,
                AVLinearPCMIsBigEndianKey: false, AVLinearPCMIsNonInterleaved: false,
            ])
            output.alwaysCopiesSampleData = false
            reader.add(output)
            let input = AVAssetWriterInput(mediaType: .audio, outputSettings: [
                AVFormatIDKey: kAudioFormatMPEG4AAC, AVSampleRateKey: 48000, AVNumberOfChannelsKey: 2,
                AVEncoderBitRateKey: piece.audioBps,
            ])
            writer.add(input)
            feeds.append(Feed(reader: reader, output: output, input: input))
        }

        guard writer.startWriting() else { throw writer.error ?? VideoMakerError("the encoder did not start") }
        writer.startSession(atSourceTime: .zero)
        for feed in feeds where !feed.reader.startReading() {
            writer.cancelWriting()
            throw feed.reader.error ?? VideoMakerError("the file cannot be read")
        }
        await withTaskGroup(of: Void.self) { group in
            for feed in feeds { group.addTask { await feed.run() } }
        }
        for feed in feeds where feed.reader.status == .failed {
            writer.cancelWriting()
            throw feed.reader.error ?? VideoMakerError("the file cannot be read")
        }
        await writer.finishWriting()
        guard writer.status == .completed else {
            throw writer.error ?? VideoMakerError("the piece could not be encoded")
        }
        let first = feeds[0].first
        return VideoMade(
            mp4: try Data(contentsOf: out),
            firstUs: first.isNumeric ? first.convertScale(1_000_000, method: .default).value : piece.fromUs,
            // What Apple's AAC encoder puts before the sound, always.
            audioDelay: 2112)
    }

    private func shownSize(_ track: AVAssetTrack) async throws -> CGSize {
        let (size, turn) = try await track.load(.naturalSize, .preferredTransform)
        let shown = CGRect(origin: .zero, size: size).applying(turn)
        return CGSize(width: abs(shown.width), height: abs(shown.height))
    }

    /// Reads the pictures of a piece upright, at its size and pace.
    private func pictureReader(
        _ asset: AVAsset, _ track: AVAssetTrack, _ piece: VideoPiece
    ) async throws -> (reader: AVAssetReader, output: AVAssetReaderOutput) {
        let (size, turn) = try await track.load(.naturalSize, .preferredTransform)
        let shown = CGRect(origin: .zero, size: size).applying(turn)
        let fit = turn
            .concatenating(CGAffineTransform(translationX: -shown.minX, y: -shown.minY))
            .concatenating(CGAffineTransform(
                scaleX: CGFloat(piece.width) / shown.width, y: CGFloat(piece.height) / shown.height))
        let layer = AVMutableVideoCompositionLayerInstruction(assetTrack: track)
        layer.setTransform(fit, at: .zero)
        let whole = AVMutableVideoCompositionInstruction()
        whole.timeRange = CMTimeRange(start: .zero, duration: .positiveInfinity)
        whole.layerInstructions = [layer]
        let composition = AVMutableVideoComposition()
        composition.renderSize = CGSize(width: piece.width, height: piece.height)
        composition.frameDuration = CMTime(value: 1, timescale: CMTimeScale(piece.fps))
        composition.instructions = [whole]
        composition.colorPrimaries = AVVideoColorPrimaries_ITU_R_709_2
        composition.colorTransferFunction = AVVideoTransferFunction_ITU_R_709_2
        composition.colorYCbCrMatrix = AVVideoYCbCrMatrix_ITU_R_709_2

        let reader = try AVAssetReader(asset: asset)
        reader.timeRange = CMTimeRange(
            start: CMTime(value: piece.fromUs, timescale: 1_000_000),
            end: CMTime(value: piece.toUs, timescale: 1_000_000))
        let output = AVAssetReaderVideoCompositionOutput(videoTracks: [track], videoSettings: [
            kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
        ])
        output.videoComposition = composition
        output.alwaysCopiesSampleData = false
        reader.add(output)
        return (reader, output)
    }
}

private let hdColors: [String: Any] = [
    AVVideoColorPrimariesKey: AVVideoColorPrimaries_ITU_R_709_2,
    AVVideoTransferFunctionKey: AVVideoTransferFunction_ITU_R_709_2,
    AVVideoYCbCrMatrixKey: AVVideoYCbCrMatrix_ITU_R_709_2,
]

/// Carries what a reader decodes to an input of the writer, counted from the
/// first sample on.
private final class Feed: @unchecked Sendable {
    let reader: AVAssetReader
    private let output: AVAssetReaderOutput
    private let input: AVAssetWriterInput
    private let queue = DispatchQueue(label: "kong.video.feed")
    private(set) var first = CMTime.invalid

    init(reader: AVAssetReader, output: AVAssetReaderOutput, input: AVAssetWriterInput) {
        (self.reader, self.output, self.input) = (reader, output, input)
        input.expectsMediaDataInRealTime = false
    }

    func run() async {
        await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in
            var ended = false
            input.requestMediaDataWhenReady(on: queue) { [self] in
                while !ended, input.isReadyForMoreMediaData {
                    if let sample = output.copyNextSampleBuffer(), append(sample) { continue }
                    ended = true
                    input.markAsFinished()
                    done.resume()
                }
            }
        }
    }

    private func append(_ sample: CMSampleBuffer) -> Bool {
        guard CMSampleBufferGetNumSamples(sample) > 0 else { return true }
        let at = CMSampleBufferGetPresentationTimeStamp(sample)
        if !first.isValid { first = at }
        var count: CMItemCount = 0
        CMSampleBufferGetSampleTimingInfoArray(sample, entryCount: 0, arrayToFill: nil, entriesNeededOut: &count)
        var timing = [CMSampleTimingInfo](repeating: CMSampleTimingInfo(), count: count)
        CMSampleBufferGetSampleTimingInfoArray(sample, entryCount: count, arrayToFill: &timing, entriesNeededOut: nil)
        for i in timing.indices {
            timing[i].presentationTimeStamp = timing[i].presentationTimeStamp - first
            timing[i].decodeTimeStamp = .invalid
        }
        var moved: CMSampleBuffer?
        CMSampleBufferCreateCopyWithNewTiming(
            allocator: nil, sampleBuffer: sample, sampleTimingEntryCount: count,
            sampleTimingArray: &timing, sampleBufferOut: &moved)
        guard let moved else { return false }
        return input.append(moved)
    }
}

private struct VideoMakerError: LocalizedError {
    let errorDescription: String?
    init(_ message: String) { errorDescription = message }
}
