import CoreVideo
import Foundation

/// What a picture shows that the one before it did not, and what it shows still.
struct PictureChange: Equatable {
    /// The part of the picture that shows what was not there.
    var new = 0.0
    /// The part that stood somewhere else, near enough for the encoder to find it.
    var moved = 0.0
    /// How much the new part shows: the differences between its neighbouring
    /// pixels, as a mean over the whole picture. The bytes grow with that, by the
    /// same amount for letters and pictures of every size.
    var detail = 0.0
    /// How much the rest shows, by the quality in which the viewer has it.
    var rest = [Double](repeating: 0, count: 52)
}

/// Compares every picture with the one before it, before the encoder does. A new
/// page costs fifty times what the same page costs when it has only moved, and
/// an encoder tells after the picture has been made.
///
/// The picture is cut into strips from top to bottom, and each row of a strip
/// becomes one number. Rows that have moved up or down keep theirs, and so it is
/// known how fine the viewer has each of them. Only rows that are new are looked
/// at more closely.
final class PictureLook {
    private static let strips = 16

    /// A row of a strip.
    private struct Row {
        /// One number for all its pixels.
        var pixels: UInt64 = 0
        /// The differences between its neighbouring pixels, once it was looked at.
        var detail: Int?
        /// How fine the viewer has it, nil when it was not there.
        var quality: Int?
    }

    private var width = 0
    private var height = 0
    private var before: [Row] = []
    private var now: [Row] = []

    /// How the pixels of a format lie in memory.
    private struct Layout {
        var bytesPerPixel = 1
        /// The bytes that count for the detail, and how many each pixel has of them.
        var counted = SIMD16<UInt8>(repeating: 0xFF)
        var perPixel = 1.0

        init(_ format: OSType) {
            switch format {
            case kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange:
                bytesPerPixel = 2
                counted = unsafeBitCast(SIMD8<UInt16>(repeating: 0xFF00), to: SIMD16<UInt8>.self)
            case kCVPixelFormatType_32BGRA:
                bytesPerPixel = 4
                perPixel = 3 // the fourth is the same everywhere
            default: break
            }
        }
    }

    /// Returns what has changed since the last picture. In a full picture, which
    /// is encoded without the last one, everything is new that is not blank.
    ///
    /// `reach` is how many pixels up or down the encoder finds what has moved.
    func change(to picture: CVPixelBuffer, full: Bool, reach: Int) -> PictureChange {
        // Text everywhere, for a picture that cannot be read.
        let unknown = PictureChange(new: 1, detail: 4)
        guard CVPixelBufferLockBaseAddress(picture, .readOnly) == kCVReturnSuccess else { return unknown }
        defer { CVPixelBufferUnlockBaseAddress(picture, .readOnly) }
        let planar = CVPixelBufferIsPlanar(picture)
        let base = planar ? CVPixelBufferGetBaseAddressOfPlane(picture, 0) : CVPixelBufferGetBaseAddress(picture)
        let stride = planar ? CVPixelBufferGetBytesPerRowOfPlane(picture, 0) : CVPixelBufferGetBytesPerRow(picture)
        guard let base else { return unknown }
        let layout = Layout(CVPixelBufferGetPixelFormatType(picture))
        let w = min(stride, CVPixelBufferGetWidth(picture) * layout.bytesPerPixel), h = CVPixelBufferGetHeight(picture)
        if w != width || h != height {
            (width, height) = (w, h)
            before = [Row](repeating: Row(), count: h * Self.strips)
            now = before
        }
        swap(&before, &now)
        let pixels = UnsafeRawPointer(base), strip = width / Self.strips
        read(pixels, stride: stride)
        let moved = full ? 0 : compare(reach)

        // The last pixels of a strip have no neighbour in it.
        let steps = max(0, (strip - layout.bytesPerPixel) / 16)
        var new = 0, detail = 0, rest = [Int](repeating: 0, count: 52)
        now.withUnsafeMutableBufferPointer { now in
            for s in 0..<Self.strips {
                for y in 0..<height {
                    let i = s * height + y
                    let differences = now[i].detail ?? Self.differences(pixels + y * stride + s * strip, steps: steps, layout)
                    now[i].detail = differences
                    if let quality = now[i].quality {
                        rest[quality] += differences
                    } else {
                        new += full && differences == 0 ? 0 : 1
                        detail += differences
                    }
                }
            }
        }
        let all = Double(height * Self.strips), compared = all * Double(max(steps, 1) * 16 / layout.bytesPerPixel) * layout.perPixel
        return PictureChange(new: Double(new) / all, moved: Double(moved) / all, detail: Double(detail) / compared, rest: rest.map { Double($0) / compared })
    }

    /// Notes that the viewer has the last picture, in this quality. What was finer
    /// before stays so.
    func sent(at quality: Int) {
        now.withUnsafeMutableBufferPointer { now in
            for i in now.indices { now[i].quality = min(now[i].quality ?? quality, quality) }
        }
    }

    /// The differences between neighbouring pixels in `steps` times 16 bytes.
    private static func differences(_ bytes: UnsafeRawPointer, steps: Int, _ layout: Layout) -> Int {
        var sum = SIMD8<UInt16>()
        for x in Swift.stride(from: 0, to: steps * 16, by: 16) {
            let here = bytes.loadUnaligned(fromByteOffset: x, as: SIMD16<UInt8>.self) & layout.counted
            let next = bytes.loadUnaligned(fromByteOffset: x + layout.bytesPerPixel, as: SIMD16<UInt8>.self) & layout.counted
            let differ = pointwiseMax(here, next) &- pointwiseMin(here, next)
            sum &+= SIMD8<UInt16>(truncatingIfNeeded: differ.lowHalf) &+ SIMD8<UInt16>(truncatingIfNeeded: differ.highHalf)
        }
        return Int((SIMD4<UInt32>(truncatingIfNeeded: sum.lowHalf) &+ SIMD4<UInt32>(truncatingIfNeeded: sum.highHalf)).wrappedSum())
    }

    private func read(_ base: UnsafeRawPointer, stride: Int) {
        let strip = width / Self.strips
        now.withUnsafeMutableBufferPointer { now in
            for y in 0..<height {
                let row = base + y * stride
                for s in 0..<Self.strips {
                    var sum: UInt64 = 0
                    var x = s * strip
                    let end = x + strip - 8
                    while x <= end {
                        sum = (sum ^ row.loadUnaligned(fromByteOffset: x, as: UInt64.self)) &* 0x9E37_79B9_7F4A_7C15
                        sum ^= sum >> 29
                        x += 16
                    }
                    now[s * height + y] = Row(pixels: sum)
                }
            }
        }
    }

    /// Finds the rows that were there before, and returns how many have moved.
    private func compare(_ reach: Int) -> Int {
        var moved = 0
        var changed: [Int] = []
        changed.reserveCapacity(height)
        var votes = [Int](repeating: 0, count: 2 * reach + 1)
        before.withUnsafeBufferPointer { before in
            now.withUnsafeMutableBufferPointer { now in
                for s in 0..<Self.strips {
                    let old = UnsafeBufferPointer(rebasing: before[s * height..<(s + 1) * height])
                    let rows = UnsafeMutableBufferPointer(rebasing: now[s * height..<(s + 1) * height])
                    changed.removeAll(keepingCapacity: true)
                    for y in 0..<height {
                        if old[y].pixels == rows[y].pixels { rows[y] = old[y] } else { changed.append(y) }
                    }
                    let by = way(changed, old, rows, &votes)
                    guard by != 0 else { continue }
                    for y in changed {
                        let from = y + by
                        guard from >= 0, from < height, old[from].pixels == rows[y].pixels else { continue }
                        rows[y] = old[from]
                        moved += 1
                    }
                }
            }
        }
        return moved
    }

    /// Returns how many rows further down the changed rows of a strip stood
    /// before, zero when they stood nowhere near.
    private func way(_ changed: [Int], _ old: UnsafeBufferPointer<Row>, _ rows: UnsafeMutableBufferPointer<Row>, _ votes: inout [Int]) -> Int {
        guard changed.count >= 8 else { return 0 }
        let reach = votes.count / 2
        for i in votes.indices { votes[i] = 0 }
        var asked = 0
        for i in Swift.stride(from: 0, to: changed.count, by: max(1, changed.count / 48)) {
            let y = changed[i]
            // Empty rows look like many others.
            guard y > 0, rows[y].pixels != rows[y - 1].pixels else { continue }
            asked += 1
            for from in max(0, y - reach)...min(height - 1, y + reach) where old[from].pixels == rows[y].pixels {
                votes[from - y + reach] += 1
            }
        }
        votes[reach] = 0
        guard let most = votes.max(), most >= 3, most * 4 >= asked else { return 0 }
        return votes.firstIndex(of: most)! - reach
    }
}
