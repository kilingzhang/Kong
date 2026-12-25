import AppKit
import CoreVideo

/// A long page of generated text, of which a screen shows a part.
struct TestPage {
    let width: Int
    let height: Int
    private let rows: [UInt8]

    init(width: Int = 1280, height: Int = 2160, seed: UInt64) {
        (self.width, self.height) = (width, height)
        var state = seed &* 0x9E37_79B9_7F4A_7C15 | 1
        func random(_ below: Int) -> Int {
            state ^= state << 13
            state ^= state >> 7
            state ^= state << 17
            return Int(state % UInt64(below))
        }
        let words = "func return let value picture road link carries bytes window second answer request computer".split(separator: " ")
        var rows = [UInt8](repeating: 255, count: width * height)
        rows.withUnsafeMutableBytes { bytes in
            let context = CGContext(data: bytes.baseAddress, width: width, height: height, bitsPerComponent: 8, bytesPerRow: width,
                                    space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)!
            NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: false)
            defer { NSGraphicsContext.current = nil }
            for y in stride(from: 0, to: height, by: 17) {
                let line = String(repeating: "    ", count: random(4)) + (0..<(3 + random(14))).map { _ in String(words[random(words.count)]) }.joined(separator: " ")
                (line as NSString).draw(at: NSPoint(x: 16, y: y), withAttributes: [.font: NSFont.monospacedSystemFont(ofSize: 12, weight: .regular)])
            }
        }
        self.rows = rows
    }

    /// The mean difference between neighbouring pixels in some rows of the page.
    func detail(_ part: Range<Int>) -> Double {
        var sum = 0
        for y in part { for x in 1..<width { sum += abs(Int(rows[y * width + x]) - Int(rows[y * width + x - 1])) } }
        return Double(sum) / Double(part.count * width)
    }

    /// How far a picture is from what a screen shows that begins at a row of the
    /// page, as the mean over its pixels.
    func differs(from picture: CVPixelBuffer, at top: Int) -> Double {
        CVPixelBufferLockBaseAddress(picture, .readOnly)
        defer { CVPixelBufferUnlockBaseAddress(picture, .readOnly) }
        let base = CVPixelBufferGetBaseAddressOfPlane(picture, 0)!, stride = CVPixelBufferGetBytesPerRowOfPlane(picture, 0)
        let height = CVPixelBufferGetHeight(picture)
        var sum = 0
        for y in 0..<height {
            for x in 0..<width { sum += abs(Int(base.load(fromByteOffset: y * stride + x, as: UInt8.self)) - Int(rows[(top + y) * width + x])) }
        }
        return Double(sum) / Double(width * height)
    }

    /// What a screen shows that begins at a row of the page.
    func picture(from top: Int, height: Int = 720, format: OSType = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange) -> CVPixelBuffer {
        var made: CVPixelBuffer?
        CVPixelBufferCreate(nil, width, height, format, [kCVPixelBufferIOSurfacePropertiesKey: [:]] as CFDictionary, &made)
        let picture = made!
        CVPixelBufferLockBaseAddress(picture, [])
        defer { CVPixelBufferUnlockBaseAddress(picture, []) }
        let planar = CVPixelBufferIsPlanar(picture)
        let base = planar ? CVPixelBufferGetBaseAddressOfPlane(picture, 0)! : CVPixelBufferGetBaseAddress(picture)!
        let stride = planar ? CVPixelBufferGetBytesPerRowOfPlane(picture, 0) : CVPixelBufferGetBytesPerRow(picture)
        for y in 0..<height {
            let row = base + y * stride
            for x in 0..<width {
                let gray = rows[(top + y) * width + x]
                switch format {
                case kCVPixelFormatType_32BGRA: row.storeBytes(of: UInt32(gray) * 0x01_01_01 | 0xFF00_0000, toByteOffset: x * 4, as: UInt32.self)
                case kCVPixelFormatType_420YpCbCr10BiPlanarVideoRange: row.storeBytes(of: UInt16(gray) << 8 | UInt16(x & 3) << 6, toByteOffset: x * 2, as: UInt16.self)
                default: row.storeBytes(of: gray, toByteOffset: x, as: UInt8.self)
                }
            }
        }
        if planar {
            memset(CVPixelBufferGetBaseAddressOfPlane(picture, 1)!, 128, CVPixelBufferGetBytesPerRowOfPlane(picture, 1) * CVPixelBufferGetHeightOfPlane(picture, 1))
        }
        return picture
    }
}
