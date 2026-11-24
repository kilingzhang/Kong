import ActivityKit
import Foundation

/// Shared ActivityKit attributes mirrored verbatim in internal/liveactivity/swift/Sources/Liveactivity/Liveactivity.swift.
public struct KongAgentActivityAttributes: ActivityAttributes {
    public struct ActivityRow: Codable, Hashable, Sendable {
        public var sessionID: String
        public var title: String
        public var project: String
        public var phase: String
        public var statusLabel: String
        public var deepLink: String
    }

    public struct ContentState: Codable, Hashable, Sendable {
        public var activeCount: Int
        public var attentionCount: Int
        public var phase: String
        public var headline: String
        public var subtitle: String
        public var sessionID: String
        public var deepLink: String
        public var startedAtUnix: Int64
        public var updatedAtUnix: Int64
        public var headerTitle: String
        public var attentionLabel: String
        public var compactLabel: String
        public var staleLabel: String
        public var doneLabel: String
        public var rows: [ActivityRow]
    }

    public var label: String
}
