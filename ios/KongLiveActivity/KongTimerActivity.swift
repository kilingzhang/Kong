import ActivityKit
import AlarmKit
import SwiftUI
import WidgetKit

/// The type the app sets its timers with: internal/deviceapps/swift/Sources/Deviceapps/PhoneApps.swift.
@available(iOS 26.0, *)
struct KongAlarmMetadata: AlarmMetadata {}

/// The countdown of a timer a Bot set on this phone. When it ends, the system
/// shows the alarm itself.
@available(iOS 26.0, *)
struct KongTimerActivityWidget: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: AlarmAttributes<KongAlarmMetadata>.self) { context in
            HStack(spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    TimerTitle(attributes: context.attributes)
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.secondary)
                    TimerLeft(state: context.state)
                        .font(.system(size: 34, weight: .medium, design: .rounded))
                }
                Spacer(minLength: 8)
                CancelTimer(state: context.state)
            }
            .padding(16)
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    CancelTimer(state: context.state).padding(.leading, 4)
                }
                DynamicIslandExpandedRegion(.trailing) {
                    VStack(alignment: .trailing, spacing: 0) {
                        TimerTitle(attributes: context.attributes)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                        TimerLeft(state: context.state)
                            .font(.system(size: 28, weight: .medium, design: .rounded))
                            .foregroundStyle(context.attributes.tintColor)
                    }
                    .padding(.trailing, 4)
                }
            } compactLeading: {
                Image(systemName: "timer").foregroundStyle(context.attributes.tintColor)
            } compactTrailing: {
                TimerLeft(state: context.state)
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(context.attributes.tintColor)
                    .frame(maxWidth: 48)
            } minimal: {
                Image(systemName: "timer").foregroundStyle(context.attributes.tintColor)
            }
            .keylineTint(context.attributes.tintColor)
        }
    }
}

@available(iOS 26.0, *)
private struct TimerTitle: View {
    let attributes: AlarmAttributes<KongAlarmMetadata>

    var body: some View {
        Text(attributes.presentation.countdown?.title ?? attributes.presentation.alert.title).lineLimit(1)
    }
}

@available(iOS 26.0, *)
private struct TimerLeft: View {
    let state: AlarmPresentationState

    var body: some View {
        Group {
            switch state.mode {
            case .countdown(let c):
                Text(timerInterval: min(c.startDate, c.fireDate)...c.fireDate, countsDown: true)
            case .paused(let p):
                Text(Duration.seconds(max(0, p.totalCountdownDuration - p.previouslyElapsedDuration)), format: .time(pattern: .hourMinuteSecond))
            default:
                Text(verbatim: "0:00")
            }
        }
        .monospacedDigit()
        .lineLimit(1)
        .multilineTextAlignment(.trailing)
    }
}

/// Opens Kong, which cancels the timer.
@available(iOS 26.0, *)
private struct CancelTimer: View {
    let state: AlarmPresentationState

    var body: some View {
        if let url = URL(string: "kong://alarm/cancel?id=\(state.alarmID.uuidString)") {
            Link(destination: url) {
                Image(systemName: "xmark")
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(.white)
                    .frame(width: 44, height: 44)
                    .background(.white.opacity(0.22), in: Circle())
            }
            .accessibilityLabel(Text("Cancel"))
        }
    }
}
