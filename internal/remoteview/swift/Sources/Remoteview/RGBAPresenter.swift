import Accelerate
import CoreVideo
import Foundation

/// Converts packed 32-bit RGBA framebuffers into reusable IOSurface-backed
/// 32BGRA CVPixelBuffers so non-codec transports (such as Apple Screen Sharing)
/// render through the native AVSampleBufferDisplayLayer pipeline.
final class RGBAPixelBufferPresenter {
    private var pool: CVPixelBufferPool?
    private var poolWidth = 0
    private var poolHeight = 0

    func makePixelBuffer(width: Int, height: Int, rgba: Data) -> CVPixelBuffer? {
        guard width > 0, height > 0, width <= 8192, height <= 8192 else {
            return nil
        }
        let needBytes = width * height * 4
        guard rgba.count >= needBytes else {
            return nil
        }
        guard let pool = ensurePool(width: width, height: height) else {
            return nil
        }
        var pixelBuffer: CVPixelBuffer?
        let createErr = CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, pool, &pixelBuffer)
        guard createErr == kCVReturnSuccess, let pb = pixelBuffer else {
            return nil
        }
        guard CVPixelBufferLockBaseAddress(pb, []) == kCVReturnSuccess else {
            return nil
        }
        defer { CVPixelBufferUnlockBaseAddress(pb, []) }

        guard let dstBase = CVPixelBufferGetBaseAddress(pb) else {
            return nil
        }
        let dstStride = CVPixelBufferGetBytesPerRow(pb)
        let srcStride = width * 4

        let ok = rgba.withUnsafeBytes { rawBuf -> Bool in
            guard let srcBase = rawBuf.baseAddress else { return false }
            var src = vImage_Buffer(
                data: UnsafeMutableRawPointer(mutating: srcBase),
                height: vImagePixelCount(height),
                width: vImagePixelCount(width),
                rowBytes: srcStride
            )
            var dst = vImage_Buffer(
                data: dstBase,
                height: vImagePixelCount(height),
                width: vImagePixelCount(width),
                rowBytes: dstStride
            )
            var permuteMap: [UInt8] = [2, 1, 0, 3]
            return vImagePermuteChannels_ARGB8888(&src, &dst, &permuteMap, vImage_Flags(kvImageNoFlags)) == kvImageNoError
        }
        return ok ? pb : nil
    }

    func reset() {
        pool = nil
        poolWidth = 0
        poolHeight = 0
    }

    private func ensurePool(width: Int, height: Int) -> CVPixelBufferPool? {
        if let pool, poolWidth == width, poolHeight == height {
            return pool
        }
        reset()
        let poolAttrs: [CFString: Any] = [
            kCVPixelBufferPoolMinimumBufferCountKey: 4,
        ]
        let pbAttrs: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_32BGRA,
            kCVPixelBufferWidthKey: width,
            kCVPixelBufferHeightKey: height,
            kCVPixelBufferBytesPerRowAlignmentKey: 64,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as [CFString: Any],
            kCVPixelBufferMetalCompatibilityKey: true,
        ]
        var nextPool: CVPixelBufferPool?
        let status = CVPixelBufferPoolCreate(
            kCFAllocatorDefault,
            poolAttrs as CFDictionary,
            pbAttrs as CFDictionary,
            &nextPool
        )
        guard status == kCVReturnSuccess, let created = nextPool else {
            return nil
        }
        pool = created
        poolWidth = width
        poolHeight = height
        return created
    }
}
