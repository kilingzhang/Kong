import Foundation
import Darwin.Mach

/// Stage timings of one synthetic input batch, in microseconds, so a slow
/// click can be attributed to the lock, display wake, focus lookup, window
/// hit test, or the CGEvent post itself.
///
/// The cumulative counter types themselves are generated from the Go contract
/// in Remotehost.mygo.swift.
struct InputTiming: Sendable {
    var lockUs: Int64 = 0
    var wakeUs: Int64 = 0
    var focusUs: Int64 = 0
    var hitUs: Int64 = 0
    var postUs: Int64 = 0
    var totalUs: Int64 = 0
    var events: Int = 0
    /// Events skipped because validation rejected them (inactive display,
    /// protected Kong Server surface, unknown key, ...).
    var rejected: Int = 0
    var rejectReason: String = ""
}

extension CaptureDiagnostics {
    /// Zero counters, for an encoder that has not produced a frame yet.
    static var empty: CaptureDiagnostics {
        CaptureDiagnostics(
            sckFrames: 0, sckStatic: 0, sckIncomplete: 0, sckDropped: 0,
            sckReconfigs: 0, sckErrors: 0, encSubmitted: 0, encOutputs: 0,
            vtDropped: 0, preIDRDropped: 0, yieldDropped: 0, encRebuilds: 0,
            gateWaitUsLast: 0, gateWaitUsMax: 0, sampleGapUsLast: 0, sampleGapUsMax: 0,
            hardware: false, lowLatencyRateControl: false, codec: "", lastError: ""
        )
    }
}

extension InputDiagnostics {
    /// Zero counters, before the helper injected any input.
    static var empty: InputDiagnostics {
        InputDiagnostics(
            batches: 0, events: 0, rejected: 0,
            lockUsMax: 0, wakeUsMax: 0, focusUsMax: 0, hitUsMax: 0, postUsMax: 0,
            totalUsMax: 0, lastRejectReason: ""
        )
    }
}

/// Host memory and scheduling pressure. Capture and input stalls on a machine
/// that is swapping are caused by the kernel, not by this helper, and the
/// capture counters alone cannot show that.
enum HostMetrics {
    struct Snapshot {
        var swapUsedBytes: Int64 = 0
        var compressorBytes: Int64 = 0
        var freeBytes: Int64 = 0
        var load1: Double = 0
        var load5: Double = 0
        var load15: Double = 0
    }

    /// xsw_usage from <sys/sysctl.h>.
    private struct SwapUsage {
        var total: UInt64 = 0
        var available: UInt64 = 0
        var used: UInt64 = 0
        var pageIns: UInt64 = 0
        var pageOuts: UInt64 = 0
        var swapFiles: UInt32 = 0
        var encrypted: UInt32 = 0
    }

    static func snapshot() -> Snapshot {
        var out = Snapshot()
        var swap = SwapUsage()
        var size = MemoryLayout<SwapUsage>.size
        let swapResult = withUnsafeMutablePointer(to: &swap) { pointer in
            sysctlbyname("vm.swapusage", pointer, &size, nil, 0)
        }
        if swapResult == 0 {
            out.swapUsedBytes = Int64(swap.used)
        }

        var stats = vm_statistics64()
        var count = mach_msg_type_number_t(MemoryLayout<vm_statistics64_data_t>.size / MemoryLayout<integer_t>.size)
        let vmResult = withUnsafeMutablePointer(to: &stats) { pointer in
            pointer.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                host_statistics64(mach_host_self(), HOST_VM_INFO64, $0, &count)
            }
        }
        if vmResult == KERN_SUCCESS {
            let page = Int64(vm_kernel_page_size)
            out.compressorBytes = Int64(stats.compressor_page_count) * page
            out.freeBytes = (Int64(stats.free_count) + Int64(stats.speculative_count)) * page
        }

        var loads = [Double](repeating: 0, count: 3)
        if getloadavg(&loads, 3) == 3 {
            out.load1 = (loads[0] * 10).rounded() / 10
            out.load5 = (loads[1] * 10).rounded() / 10
            out.load15 = (loads[2] * 10).rounded() / 10
        }
        return out
    }
}

func diagNowUs() -> Int64 {
    Int64(DispatchTime.now().uptimeNanoseconds / 1000)
}
