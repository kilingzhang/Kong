import CoreGraphics
import Foundation
import QuartzCore

/// Hardware-composited 120Hz local cursor overlay layer (used on iOS Trackpad
/// mode and macOS Pointer Lock so the pointer moves with zero network latency
/// and zero double-cursor ghosting).
@MainActor
final class CursorOverlayLayer: CALayer {
    private static let scale: CGFloat = 3.0
    private static var spriteCache: [String: (image: CGImage, size: CGSize, hotspot: CGPoint)] = [:]

    private var currentShape = ""
    private var currentHotspot = CGPoint(x: 4, y: 4)
    private var currentBaseSize = CGSize(width: 24, height: 24)
    private var currentScale: CGFloat = 1.0

    override init() {
        super.init()
        zPosition = 50
        contentsScale = Self.scale
        shadowColor = CGColor(gray: 0, alpha: 1)
        shadowOpacity = 0.45
        shadowRadius = 2.0
        shadowOffset = CGSize(width: 0, height: 1.5)
        isHidden = true
        applyShape("default")
    }

    override init(layer: Any) {
        super.init(layer: layer)
    }

    required init?(coder: NSCoder) { return nil }

    func update(viewPoint: CGPoint, shape: String, visible: Bool, flipped: Bool, cursorScale: CGFloat = 1.0) {
        let normalizedShape = shape.isEmpty ? "default" : shape
        if normalizedShape != currentShape {
            applyShape(normalizedShape)
        }
        let clampedScale = min(max(cursorScale.isFinite && cursorScale > 0 ? cursorScale : 1.0, 0.75), 2.5)
        currentScale = clampedScale
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        isHidden = !visible
        if visible {
            let sz = CGSize(width: currentBaseSize.width * clampedScale, height: currentBaseSize.height * clampedScale)
            let hotspot = CGPoint(x: currentHotspot.x * clampedScale, y: currentHotspot.y * clampedScale)
            // Anchor hotspot exactly on viewPoint.
            if flipped {
                // UIKit (top-down y)
                frame = CGRect(
                    x: viewPoint.x - hotspot.x,
                    y: viewPoint.y - hotspot.y,
                    width: sz.width,
                    height: sz.height
                )
            } else {
                // AppKit (bottom-up y)
                frame = CGRect(
                    x: viewPoint.x - hotspot.x,
                    y: viewPoint.y - (sz.height - hotspot.y),
                    width: sz.width,
                    height: sz.height
                )
            }
        }
        CATransaction.commit()
    }

    private func applyShape(_ shape: String) {
        currentShape = shape
        let sprite = Self.sprite(for: shape)
        currentHotspot = sprite.hotspot
        currentBaseSize = sprite.size
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        contents = sprite.image
        bounds = CGRect(origin: .zero, size: CGSize(width: sprite.size.width * currentScale, height: sprite.size.height * currentScale))
        CATransaction.commit()
    }

    private static func sprite(for shape: String) -> (image: CGImage, size: CGSize, hotspot: CGPoint) {
        if let cached = spriteCache[shape] { return cached }
        let built = renderSprite(for: shape)
        spriteCache[shape] = built
        return built
    }

    private static func renderSprite(for shape: String) -> (image: CGImage, size: CGSize, hotspot: CGPoint) {
        let size = CGSize(width: 24, height: 24)
        let pxW = Int(size.width * scale)
        let pxH = Int(size.height * scale)
        let colorSpace = CGColorSpaceCreateDeviceRGB()
        let ctx = CGContext(
            data: nil, width: pxW, height: pxH, bitsPerComponent: 8, bytesPerRow: 0,
            space: colorSpace, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
        )!
        // Flip drawing coordinates to top-down for clean vector path coordinates.
        ctx.translateBy(x: 0, y: CGFloat(pxH))
        ctx.scaleBy(x: scale, y: -scale)
        ctx.setLineCap(.round)
        ctx.setLineJoin(.round)

        let black = CGColor(red: 0.06, green: 0.07, blue: 0.09, alpha: 1)
        let white = CGColor(red: 1, green: 1, blue: 1, alpha: 1)
        var hotspot = CGPoint(x: 4, y: 3)

        switch shape {
        case "text":
            hotspot = CGPoint(x: 12, y: 12)
            let drawIBeam: () -> Void = {
                ctx.move(to: CGPoint(x: 9, y: 4)); ctx.addLine(to: CGPoint(x: 15, y: 4))
                ctx.move(to: CGPoint(x: 12, y: 4)); ctx.addLine(to: CGPoint(x: 12, y: 20))
                ctx.move(to: CGPoint(x: 9, y: 20)); ctx.addLine(to: CGPoint(x: 15, y: 20))
            }
            ctx.setStrokeColor(white); ctx.setLineWidth(3.2); drawIBeam(); ctx.strokePath()
            ctx.setStrokeColor(black); ctx.setLineWidth(1.4); drawIBeam(); ctx.strokePath()

        case "crosshair":
            hotspot = CGPoint(x: 12, y: 12)
            let drawCross: () -> Void = {
                ctx.move(to: CGPoint(x: 12, y: 4)); ctx.addLine(to: CGPoint(x: 12, y: 20))
                ctx.move(to: CGPoint(x: 4, y: 12)); ctx.addLine(to: CGPoint(x: 20, y: 12))
            }
            ctx.setStrokeColor(white); ctx.setLineWidth(3.2); drawCross(); ctx.strokePath()
            ctx.setStrokeColor(black); ctx.setLineWidth(1.4); drawCross(); ctx.strokePath()

        case "resize_ew":
            hotspot = CGPoint(x: 12, y: 12)
            let drawEW: () -> Void = {
                ctx.move(to: CGPoint(x: 4, y: 12)); ctx.addLine(to: CGPoint(x: 20, y: 12))
                ctx.move(to: CGPoint(x: 7.5, y: 8.5)); ctx.addLine(to: CGPoint(x: 4, y: 12)); ctx.addLine(to: CGPoint(x: 7.5, y: 15.5))
                ctx.move(to: CGPoint(x: 16.5, y: 8.5)); ctx.addLine(to: CGPoint(x: 20, y: 12)); ctx.addLine(to: CGPoint(x: 16.5, y: 15.5))
            }
            ctx.setStrokeColor(white); ctx.setLineWidth(3.2); drawEW(); ctx.strokePath()
            ctx.setStrokeColor(black); ctx.setLineWidth(1.5); drawEW(); ctx.strokePath()

        case "resize_ns":
            hotspot = CGPoint(x: 12, y: 12)
            let drawNS: () -> Void = {
                ctx.move(to: CGPoint(x: 12, y: 4)); ctx.addLine(to: CGPoint(x: 12, y: 20))
                ctx.move(to: CGPoint(x: 8.5, y: 7.5)); ctx.addLine(to: CGPoint(x: 12, y: 4)); ctx.addLine(to: CGPoint(x: 15.5, y: 7.5))
                ctx.move(to: CGPoint(x: 8.5, y: 16.5)); ctx.addLine(to: CGPoint(x: 12, y: 20)); ctx.addLine(to: CGPoint(x: 15.5, y: 16.5))
            }
            ctx.setStrokeColor(white); ctx.setLineWidth(3.2); drawNS(); ctx.strokePath()
            ctx.setStrokeColor(black); ctx.setLineWidth(1.5); drawNS(); ctx.strokePath()

        case "pointer":
            hotspot = CGPoint(x: 9, y: 3)
            let path = CGMutablePath()
            path.move(to: CGPoint(x: 9, y: 3))
            path.addLine(to: CGPoint(x: 9, y: 11))
            path.addLine(to: CGPoint(x: 6.5, y: 9.5))
            path.addLine(to: CGPoint(x: 5, y: 11))
            path.addLine(to: CGPoint(x: 9.5, y: 19))
            path.addLine(to: CGPoint(x: 17, y: 19))
            path.addLine(to: CGPoint(x: 18.5, y: 12))
            path.addLine(to: CGPoint(x: 16, y: 9.5))
            path.addLine(to: CGPoint(x: 11.5, y: 9.5))
            path.addLine(to: CGPoint(x: 11.5, y: 3))
            path.closeSubpath()
            ctx.addPath(path); ctx.setStrokeColor(black); ctx.setLineWidth(2.4); ctx.strokePath()
            ctx.addPath(path); ctx.setFillColor(white); ctx.fillPath()

        default:
            // Classic macOS black pointer arrow with crisp white outline.
            hotspot = CGPoint(x: 4, y: 3)
            let path = CGMutablePath()
            path.move(to: CGPoint(x: 4, y: 3))
            path.addLine(to: CGPoint(x: 4, y: 19.5))
            path.addLine(to: CGPoint(x: 8.2, y: 15.6))
            path.addLine(to: CGPoint(x: 11.1, y: 21.2))
            path.addLine(to: CGPoint(x: 13.5, y: 20.0))
            path.addLine(to: CGPoint(x: 10.7, y: 14.4))
            path.addLine(to: CGPoint(x: 16.0, y: 14.4))
            path.closeSubpath()
            ctx.addPath(path); ctx.setStrokeColor(white); ctx.setLineWidth(2.4); ctx.strokePath()
            ctx.addPath(path); ctx.setFillColor(black); ctx.fillPath()
        }

        let img = ctx.makeImage()!
        return (img, size, hotspot)
    }
}
