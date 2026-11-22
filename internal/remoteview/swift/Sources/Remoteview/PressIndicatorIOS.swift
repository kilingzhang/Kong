#if os(iOS)
import UIKit

@MainActor
final class PressIndicatorView: UIView {
    private static let size: CGFloat = 44
    private static let lineWidth: CGFloat = 3

    private let track = CAShapeLayer()
    private let progress = CAShapeLayer()
    private let fill = CAShapeLayer()
    private var visible = false

    override init(frame: CGRect) {
        super.init(frame: CGRect(x: 0, y: 0, width: Self.size, height: Self.size))
        isUserInteractionEnabled = false
        alpha = 0

        let radius = (Self.size - Self.lineWidth) / 2
        let center = CGPoint(x: Self.size / 2, y: Self.size / 2)
        let path = UIBezierPath(arcCenter: center, radius: radius, startAngle: -.pi / 2, endAngle: .pi * 1.5, clockwise: true).cgPath

        fill.path = path
        fill.fillColor = UIColor.white.withAlphaComponent(0.18).cgColor
        fill.opacity = 0
        layer.addSublayer(fill)

        track.path = path
        track.fillColor = nil
        track.strokeColor = UIColor.white.withAlphaComponent(0.28).cgColor
        track.lineWidth = Self.lineWidth
        track.shadowColor = UIColor.black.cgColor
        track.shadowOpacity = 0.35
        track.shadowRadius = 2
        track.shadowOffset = .zero
        layer.addSublayer(track)

        progress.path = path
        progress.fillColor = nil
        progress.strokeColor = UIColor.white.cgColor
        progress.lineWidth = Self.lineWidth
        progress.lineCap = .round
        progress.strokeEnd = 0
        layer.addSublayer(progress)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    func begin(at point: CGPoint, delay: TimeInterval, duration: TimeInterval) {
        layer.removeAllAnimations()
        progress.removeAllAnimations()
        fill.removeAllAnimations()
        transform = .identity
        center = point
        visible = true

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        alpha = 0
        fill.opacity = 0
        progress.strokeEnd = 0
        CATransaction.commit()

        let fade = CABasicAnimation(keyPath: "opacity")
        fade.fromValue = 0
        fade.toValue = 1
        fade.beginTime = CACurrentMediaTime() + delay
        fade.duration = 0.08
        fade.fillMode = .backwards
        layer.opacity = 1
        layer.add(fade, forKey: "fade")

        let stroke = CABasicAnimation(keyPath: "strokeEnd")
        stroke.fromValue = 0
        stroke.toValue = 1
        stroke.beginTime = CACurrentMediaTime() + delay
        stroke.duration = max(0.05, duration - delay)
        stroke.timingFunction = CAMediaTimingFunction(name: .easeOut)
        stroke.fillMode = .backwards
        progress.strokeEnd = 1
        progress.add(stroke, forKey: "stroke")
    }

    func complete() {
        guard visible else { return }
        visible = false
        layer.removeAnimation(forKey: "fade")
        progress.removeAnimation(forKey: "stroke")

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer.opacity = 1
        progress.strokeEnd = 1
        fill.opacity = 1
        CATransaction.commit()

        UIView.animate(withDuration: 0.14, delay: 0, options: [.curveEaseOut, .beginFromCurrentState]) {
            self.transform = CGAffineTransform(scaleX: 1.24, y: 1.24)
            self.alpha = 0
        } completion: { _ in
            self.transform = .identity
        }
    }

    func cancel() {
        guard visible else { return }
        visible = false
        layer.removeAllAnimations()
        progress.removeAllAnimations()
        fill.removeAllAnimations()
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        layer.opacity = 0
        progress.strokeEnd = 0
        fill.opacity = 0
        CATransaction.commit()
    }
}
#endif
