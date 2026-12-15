import ActivityKit
import SwiftUI
import WidgetKit

@main
struct KongLiveActivityBundle: WidgetBundle {
    var body: some Widget {
        KongAgentLiveActivityWidget()
        if #available(iOS 26.0, *) {
            KongTimerActivityWidget()
        }
    }
}

struct KongAgentLiveActivityWidget: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: KongAgentActivityAttributes.self) { context in
            KongLockScreenLiveActivityView(state: context.state, isStale: context.isStale)
                .widgetURL(URL(string: context.state.deepLink))
        } dynamicIsland: { context in
            let state = context.state
            let isStale = context.isStale
            let tint = isStale ? Color.secondary : phaseTint(for: state.phase)
            return DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    HStack(spacing: 6) {
                        phaseBadgeIcon(for: state.phase, isStale: isStale)
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(tint)
                        Text(isStale ? fallback(state.staleLabel, "Out of date") : fallback(state.headerTitle, "Kong"))
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                    }
                    .padding(.leading, 4)
                }
                DynamicIslandExpandedRegion(.trailing) {
                    if isStale {
                        Text(fallback(state.staleLabel, "Out of date"))
                            .font(.caption2.weight(.medium))
                            .foregroundStyle(.secondary)
                            .padding(.trailing, 4)
                    } else if state.attentionCount > 0 && !state.attentionLabel.isEmpty {
                        Text(state.attentionLabel)
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2)
                            .background(tint.opacity(0.22), in: Capsule())
                            .foregroundStyle(tint)
                            .lineLimit(1)
                    } else if state.startedAtUnix > 0 && state.phase == "running" {
                        Text(Date(timeIntervalSince1970: TimeInterval(state.startedAtUnix)), style: .timer)
                            .font(.caption.monospacedDigit().weight(.semibold))
                            .foregroundStyle(.secondary)
                            .padding(.trailing, 4)
                    } else if state.phase == "completed" {
                        Text(fallback(state.doneLabel, "Done"))
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(tint)
                            .padding(.trailing, 4)
                    }
                }
                DynamicIslandExpandedRegion(.bottom) {
                    if !state.rows.isEmpty {
                        VStack(alignment: .leading, spacing: 5) {
                            ForEach(Array(state.rows.prefix(3).enumerated()), id: \.offset) { _, row in
                                KongIslandAgentRow(row: row, isStale: isStale)
                            }
                        }
                        .padding(.horizontal, 4)
                        .padding(.top, 2)
                    } else {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(state.headline)
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.primary)
                                .lineLimit(1)
                            if !state.subtitle.isEmpty {
                                Text(state.subtitle)
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 6)
                    }
                }
            } compactLeading: {
                phaseBadgeIcon(for: state.phase, isStale: isStale)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(tint)
            } compactTrailing: {
                if isStale {
                    Image(systemName: "clock.badge.exclamationmark")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(.secondary)
                } else if state.attentionCount > 0 {
                    Text(fallback(state.compactLabel, "\(state.attentionCount)"))
                        .font(.caption2.monospacedDigit().weight(.bold))
                        .foregroundStyle(tint)
                        .lineLimit(1)
                } else if state.activeCount > 1 {
                    Text("\(state.activeCount)")
                        .font(.caption2.monospacedDigit().weight(.semibold))
                        .foregroundStyle(.primary)
                } else if state.startedAtUnix > 0 && state.phase == "running" {
                    Text(Date(timeIntervalSince1970: TimeInterval(state.startedAtUnix)), style: .timer)
                        .font(.caption2.monospacedDigit())
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: 42)
                }
            } minimal: {
                phaseBadgeIcon(for: state.phase, isStale: isStale)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(tint)
            }
            .widgetURL(URL(string: state.deepLink))
            .keylineTint(tint)
        }
    }
}

private struct KongLockScreenLiveActivityView: View {
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.isLuminanceReduced) private var isLuminanceReduced
    @Environment(\.widgetRenderingMode) private var renderingMode

    let state: KongAgentActivityAttributes.ContentState
    let isStale: Bool

    private var mutedAccents: Bool {
        isLuminanceReduced || renderingMode != .fullColor || isStale
    }

    private var headerAccent: Color {
        mutedAccents ? .secondary : phaseTint(for: state.phase)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                HStack(spacing: 6) {
                    phaseBadgeIcon(for: state.phase, isStale: isStale)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(headerAccent)
                    Text(isStale ? fallback(state.staleLabel, "Out of date") : fallback(state.headerTitle, "Kong"))
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(isLuminanceReduced ? .secondary : .primary)
                        .lineLimit(1)
                }

                Spacer(minLength: 8)

                if isStale {
                    Text(fallback(state.staleLabel, "Out of date"))
                        .font(.caption2.weight(.medium))
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                } else if state.attentionCount > 0 && !state.attentionLabel.isEmpty {
                    Text(state.attentionLabel)
                        .font(.caption2.weight(.semibold))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 2.5)
                        .background(
                            headerAccent.opacity(colorScheme == .dark ? 0.24 : 0.16),
                            in: Capsule()
                        )
                        .foregroundStyle(headerAccent)
                        .lineLimit(1)
                } else if state.startedAtUnix > 0 && state.phase == "running" {
                    Text(Date(timeIntervalSince1970: TimeInterval(state.startedAtUnix)), style: .timer)
                        .font(.caption.monospacedDigit().weight(.semibold))
                        .foregroundStyle(.secondary)
                } else if state.phase == "completed" {
                    Text(fallback(state.doneLabel, "Done"))
                        .font(.caption2.weight(.semibold))
                        .foregroundStyle(headerAccent)
                }
            }

            if !state.rows.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(Array(state.rows.prefix(5).enumerated()), id: \.offset) { _, row in
                        KongLockScreenAgentRow(
                            row: row,
                            muted: mutedAccents,
                            dimmed: isLuminanceReduced
                        )
                    }
                }
            } else {
                HStack(spacing: 10) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(state.headline)
                            .font(.subheadline.weight(.semibold))
                            .foregroundStyle(isLuminanceReduced ? .secondary : .primary)
                            .lineLimit(1)
                        if !state.subtitle.isEmpty {
                            Text(state.subtitle)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                    }
                    Spacer(minLength: 4)
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
    }
}

private struct KongLockScreenAgentRow: View {
    let row: KongAgentActivityAttributes.ActivityRow
    let muted: Bool
    let dimmed: Bool

    var body: some View {
        let content = HStack(spacing: 8) {
            Circle()
                .fill(muted ? Color.secondary.opacity(0.65) : phaseTint(for: row.phase))
                .frame(width: 6, height: 6)

            Text(row.title)
                .font(.subheadline.weight(.medium))
                .foregroundStyle(dimmed ? .secondary : .primary)
                .lineLimit(1)

            if !row.project.isEmpty {
                Text(row.project)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            if !row.statusLabel.isEmpty {
                Text(row.statusLabel)
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(muted ? .secondary : phaseTint(for: row.phase))
                    .lineLimit(1)
            }
        }

        if let url = URL(string: row.deepLink), !row.deepLink.isEmpty {
            Link(destination: url) {
                content
            }
        } else {
            content
        }
    }
}

private struct KongIslandAgentRow: View {
    let row: KongAgentActivityAttributes.ActivityRow
    let isStale: Bool

    var body: some View {
        let tint = isStale ? Color.secondary : phaseTint(for: row.phase)
        let content = HStack(spacing: 6) {
            Circle()
                .fill(tint)
                .frame(width: 5.5, height: 5.5)

            Text(row.title)
                .font(.caption.weight(.medium))
                .foregroundStyle(.primary)
                .lineLimit(1)

            if !row.project.isEmpty {
                Text(row.project)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            if !row.statusLabel.isEmpty {
                Text(row.statusLabel)
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(tint)
                    .lineLimit(1)
            }
        }

        if let url = URL(string: row.deepLink), !row.deepLink.isEmpty {
            Link(destination: url) {
                content
            }
        } else {
            content
        }
    }
}

@ViewBuilder
private func phaseBadgeIcon(for phase: String, isStale: Bool) -> some View {
    if isStale {
        Image(systemName: "clock.badge.exclamationmark")
    } else {
        switch phase {
        case "waiting_for_approval":
            Image(systemName: "hand.raised.fill")
        case "waiting_for_input":
            Image(systemName: "questionmark.bubble.fill")
        case "failed":
            Image(systemName: "exclamationmark.triangle.fill")
        case "completed":
            Image(systemName: "checkmark.circle.fill")
        default:
            Image(systemName: "sparkles")
        }
    }
}

private func phaseTint(for phase: String) -> Color {
    switch phase {
    case "waiting_for_approval", "waiting_for_input":
        return .orange
    case "failed":
        return .red
    case "completed":
        return .green
    default:
        return .blue
    }
}

private func fallback(_ value: String, _ defaultValue: String) -> String {
    value.isEmpty ? defaultValue : value
}
