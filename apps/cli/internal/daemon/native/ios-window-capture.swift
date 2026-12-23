/*
 * Native macOS Simulator / Device Hub window capture helper.
 *
 * Captures a complete macOS Simulator or Device Hub window (not just the
 * simulated device framebuffer) using ScreenCaptureKit's single-window
 * screenshot API. This includes window-composited UI such as the iOS Dynamic
 * Island expanded overlay that `xcrun simctl io screenshot` misses, and it
 * captures at native Retina pixel resolution without focusing or raising the
 * target window.
 *
 * Usage:
 *   ios-window-capture --list [--title <substring>]
 *   ios-window-capture --title <substring> --out <path.png> \
 *     [--long-press <nx> <ny> <ms>] [--settle <ms>]
 *
 * `--long-press` posts a synthetic left mouse down/up via CGEvent at the
 * window's normalized coordinates (0.0-1.0) held for <ms>, then waits
 * `--settle` ms (default 350) before capturing. Useful for forcing transient
 * window-composited UI (e.g. Dynamic Island: `--long-press 0.5 0.05 750`).
 *
 * `--list` writes a JSON object on stdout:
 *   {"ok":true,"windows":[{"title":"...","windowID":123,"bounds":{...},...}]}
 *
 * Capture writes the PNG to `--out` and a JSON summary to stdout:
 *   {"ok":true,"windowID":123,"title":"...","out":"...","width":...,"height":...}
 *
 * Errors are written as one JSON object to stderr and exit non-zero:
 *   2  usage error
 *   3  Screen Recording permission missing/denied
 *   4  matching window not found
 *   5  ScreenCaptureKit or output failure
 *
 * Requires macOS 14.0+ (SCScreenshotManager).
 *
 * Compile:
 *   swiftc -O -framework ScreenCaptureKit -framework CoreGraphics \
 *     -framework ImageIO -framework Foundation \
 *     -o /tmp/ios-window-capture \
 *     apps/cli/internal/daemon/native/ios-window-capture.swift
 */

import Foundation
import ScreenCaptureKit
import CoreGraphics
import ImageIO

// MARK: - Exit codes

private enum ExitCode: Int32 {
    case success = 0
    case usage = 2
    case permission = 3
    case windowNotFound = 4
    case failure = 5
}

// MARK: - JSON payloads

private struct BoundsJSON: Encodable {
    let x: Double
    let y: Double
    let width: Double
    let height: Double

    init(_ rect: CGRect) {
        self.x = Double(rect.origin.x)
        self.y = Double(rect.origin.y)
        self.width = Double(rect.size.width)
        self.height = Double(rect.size.height)
    }
}

private struct WindowInfoJSON: Encodable {
    let title: String
    let windowID: UInt32
    let bounds: BoundsJSON
    let owner: String
    let bundleId: String
    let layer: Int
    let onScreen: Bool
}

private struct ListResponseJSON: Encodable {
    let ok: Bool
    let windows: [WindowInfoJSON]
}

private struct CaptureResponseJSON: Encodable {
    let ok: Bool
    let title: String
    let windowID: UInt32
    let owner: String
    let bundleId: String
    let bounds: BoundsJSON
    let out: String
    let width: Int
    let height: Int
    let scale: Double
    let bytes: Int
    let elapsedMs: Double
}

private struct ErrorResponseJSON: Encodable {
    let ok: Bool
    let code: String
    let error: String
    let exitCode: Int32
    let title: String?
    let windows: [WindowInfoJSON]?
    let hint: String?
    let details: String?
}

// MARK: - Output helpers

private let jsonEncoder: JSONEncoder = {
    let encoder = JSONEncoder()
    encoder.outputFormatting = [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]
    return encoder
}()

private func writeJSON<T: Encodable>(_ value: T, to handle: FileHandle) {
    do {
        var data = try jsonEncoder.encode(value)
        data.append(0x0A)
        handle.write(data)
    } catch {
        let fallback = "{\"ok\":false,\"code\":\"json_encode_failed\",\"error\":\"Failed to encode JSON response\"}\n"
        handle.write(Data(fallback.utf8))
    }
}

private func emitError(
    _ code: ExitCode,
    codeName: String,
    message: String,
    title: String? = nil,
    windows: [WindowInfoJSON]? = nil,
    hint: String? = nil,
    details: String? = nil
) -> Never {
    let payload = ErrorResponseJSON(
        ok: false,
        code: codeName,
        error: message,
        exitCode: code.rawValue,
        title: title,
        windows: windows,
        hint: hint,
        details: details
    )
    writeJSON(payload, to: FileHandle.standardError)
    exit(code.rawValue)
}

private func emitUsageError(_ message: String) -> Never {
    emitError(
        .usage,
        codeName: "usage",
        message: message,
        hint: "Usage: ios-window-capture --list [--title <substring>] | --title <substring> --out <path.png> [--long-press <nx> <ny> <ms>] [--settle <ms>]"
    )
}

private func emitPermissionError(details: String? = nil) -> Never {
    emitError(
        .permission,
        codeName: "permission_denied",
        message: "Screen Recording permission is required to inspect and capture Simulator / Device Hub windows.",
        hint: "Grant Screen Recording access to this app/terminal in System Settings > Privacy & Security > Screen Recording, then retry.",
        details: details
    )
}

private func elapsedMs(since start: UInt64) -> Double {
    let now = DispatchTime.now().uptimeNanoseconds
    let elapsed = now >= start ? now - start : 0
    let ms = Double(elapsed) / 1_000_000.0
    return (ms * 100.0).rounded() / 100.0
}

// MARK: - CLI parsing

private struct LongPressOptions {
    let nx: Double
    let ny: Double
    let durationMs: Int
}

private struct CLIOptions {
    var list = false
    var title: String?
    var out: String?
    var longPress: LongPressOptions?
    var settleMs: Int = 350

    static func parse(_ arguments: [String]) -> CLIOptions {
        var options = CLIOptions()
        var index = 0
        while index < arguments.count {
            let arg = arguments[index]
            switch arg {
            case "--list":
                options.list = true
                index += 1
            case "--title":
                guard index + 1 < arguments.count else {
                    emitUsageError("--title requires a substring argument")
                }
                options.title = arguments[index + 1]
                index += 2
            case "--out":
                guard index + 1 < arguments.count else {
                    emitUsageError("--out requires a file path argument")
                }
                options.out = arguments[index + 1]
                index += 2
            case "--long-press":
                guard index + 3 < arguments.count else {
                    emitUsageError("--long-press requires <nx> <ny> <ms>")
                }
                guard let nx = Double(arguments[index + 1]), let ny = Double(arguments[index + 2]) else {
                    emitUsageError("--long-press <nx> <ny> must be decimal normalized coordinates (0.0-1.0)")
                }
                guard nx.isFinite, ny.isFinite, nx >= 0.0, nx <= 1.0, ny >= 0.0, ny <= 1.0 else {
                    emitUsageError("--long-press <nx> <ny> must be within 0.0-1.0")
                }
                guard let ms = Int(arguments[index + 3]), ms > 0 else {
                    emitUsageError("--long-press <ms> must be a positive integer duration")
                }
                options.longPress = LongPressOptions(nx: nx, ny: ny, durationMs: ms)
                index += 4
            case "--settle":
                guard index + 1 < arguments.count else {
                    emitUsageError("--settle requires a duration in milliseconds")
                }
                guard let ms = Int(arguments[index + 1]), ms >= 0 else {
                    emitUsageError("--settle <ms> must be a non-negative integer duration")
                }
                options.settleMs = ms
                index += 2
            case "-h", "--help":
                print("Usage:")
                print("  ios-window-capture --list [--title <substring>]")
                print("  ios-window-capture --title <substring> --out <path.png> [--long-press <nx> <ny> <ms>] [--settle <ms>]")
                print("")
                print("Lists or captures a macOS Simulator / Device Hub window with ScreenCaptureKit.")
                print("--long-press posts a synthetic left mouse down/up held for <ms> before capture.")
                print("--settle waits <ms> after --long-press before capture (default 350).")
                print("Exit codes: 0 ok, 2 usage, 3 permission denied, 4 window not found, 5 capture/write failure.")
                exit(ExitCode.success.rawValue)
            default:
                if arg.hasPrefix("-") {
                    emitUsageError("Unknown option: \(arg)")
                }
                emitUsageError("Unexpected positional argument: \(arg)")
            }
        }

        if let title = options.title, title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            emitUsageError("--title must not be empty")
        }
        if let out = options.out, out.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            emitUsageError("--out must not be empty")
        }

        if options.list {
            if options.out != nil {
                emitUsageError("--out cannot be combined with --list")
            }
            if options.longPress != nil {
                emitUsageError("--long-press cannot be combined with --list")
            }
            return options
        }

        guard let title = options.title else {
            emitUsageError("Missing required --title <substring> (or use --list)")
        }
        guard let out = options.out else {
            emitUsageError("Missing required --out <path.png>")
        }
        options.title = title
        options.out = out
        return options
    }
}

// MARK: - Window filtering

private func normalizedText(_ value: String?) -> String {
    return (value ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
}

private func isSimulatorOrDeviceHubWindow(_ window: SCWindow) -> Bool {
    let appName = normalizedText(window.owningApplication?.applicationName).lowercased()
    let bundleId = normalizedText(window.owningApplication?.bundleIdentifier).lowercased()

    if bundleId == "com.apple.iphonesimulator" || bundleId == "com.apple.dt.devices" {
        return true
    }
    if bundleId.contains("simulator") || bundleId.contains("devicehub") || bundleId.contains("device.hub") {
        return true
    }
    if appName.contains("simulator") || appName.contains("devicehub") || appName.contains("device hub") {
        return true
    }
    return false
}

private func isCapturableWindow(_ window: SCWindow) -> Bool {
    // Simulator / DeviceHub main windows are normal-layer windows. Skip tiny
    // helper/panel/menu windows unless the caller explicitly matched one.
    guard window.windowLayer == 0 else { return false }
    let frame = window.frame
    guard frame.width.isFinite, frame.height.isFinite else { return false }
    guard frame.width >= 40, frame.height >= 40 else { return false }
    return true
}

private func windowInfo(_ window: SCWindow) -> WindowInfoJSON {
    let app = window.owningApplication
    return WindowInfoJSON(
        title: normalizedText(window.title),
        windowID: window.windowID,
        bounds: BoundsJSON(window.frame),
        owner: normalizedText(app?.applicationName),
        bundleId: normalizedText(app?.bundleIdentifier),
        layer: window.windowLayer,
        onScreen: window.isOnScreen
    )
}

private func matchingWindows(_ windows: [SCWindow], titleSubstring: String?) -> [SCWindow] {
    let needle = normalizedText(titleSubstring).lowercased()
    let filtered = windows.filter { window in
        guard isSimulatorOrDeviceHubWindow(window), isCapturableWindow(window) else { return false }
        if !needle.isEmpty {
            let haystack = normalizedText(window.title).lowercased()
            if !haystack.contains(needle) { return false }
        }
        return true
    }

    // Prefer exact case-insensitive title matches, then larger windows, then
    // stable window ID ordering. A main device window is normally the largest
    // matching window if multiple Simulator/Device Hub windows contain the
    // same substring.
    let exact = filtered.filter { normalizedText($0.title).lowercased() == needle }
    let pool = (needle.isEmpty || exact.isEmpty) ? filtered : exact
    return pool.sorted { lhs, rhs in
        let lhsArea = Double(lhs.frame.width) * Double(lhs.frame.height)
        let rhsArea = Double(rhs.frame.width) * Double(rhs.frame.height)
        if lhsArea != rhsArea { return lhsArea > rhsArea }
        if lhs.windowID != rhs.windowID { return lhs.windowID < rhs.windowID }
        return normalizedText(lhs.title) < normalizedText(rhs.title)
    }
}

// MARK: - ScreenCaptureKit

private func isPermissionError(_ error: Error) -> Bool {
    let nsError = error as NSError
    // SCStreamErrorUserDeclined (-3801) / SCStreamErrorMissingEntitlements (-3803)
    if nsError.code == -3801 || nsError.code == -3803 {
        return true
    }
    let lowerDomain = nsError.domain.lowercased()
    return lowerDomain.contains("screencapture") || lowerDomain.contains("scstream")
}

private func shareableContent() async -> SCShareableContent {
    do {
        return try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
    } catch {
        if isPermissionError(error) {
            let ns = error as NSError
            emitPermissionError(details: "\(ns.domain) \(ns.code): \(ns.localizedDescription)")
        }
        let ns = error as NSError
        emitError(
            .failure,
            codeName: "shareable_content_failed",
            message: "Failed to enumerate shareable windows via ScreenCaptureKit.",
            details: "\(ns.domain) \(ns.code): \(ns.localizedDescription)"
        )
    }
}

private func imageScale(for filter: SCContentFilter, window: SCWindow) -> CGFloat {
    let filterScale = CGFloat(filter.pointPixelScale)
    if filterScale.isFinite && filterScale > 0 {
        return filterScale
    }
    // Fallback for unusual display configurations: compare pixel size to point
    // bounds for the display containing the window center.
    let center = CGPoint(x: window.frame.midX, y: window.frame.midY)
    var displayCount: UInt32 = 0
    var displays = [CGDirectDisplayID](repeating: 0, count: 16)
    let maxDisplays = UInt32(displays.count)
    let status = displays.withUnsafeMutableBufferPointer { buffer -> CGError in
        CGGetDisplaysWithPoint(center, maxDisplays, buffer.baseAddress, &displayCount)
    }
    if status == .success && displayCount > 0 {
        let displayID = displays[0]
        let pointWidth = CGDisplayBounds(displayID).width
        if pointWidth > 0 {
            let scale = CGFloat(CGDisplayPixelsWide(displayID)) / pointWidth
            if scale.isFinite && scale > 0 { return scale }
        }
    }
    return 1.0
}

private func writePNG(_ image: CGImage, to url: URL) -> Result<Int, Error> {
    guard let destination = CGImageDestinationCreateWithURL(
        url as CFURL,
        "public.png" as CFString,
        1,
        nil
    ) else {
        return .failure(NSError(
            domain: "ios-window-capture",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "Could not create PNG image destination at \(url.path). Verify the parent directory exists and is writable."]
        ))
    }
    CGImageDestinationAddImage(destination, image, nil)
    guard CGImageDestinationFinalize(destination) else {
        return .failure(NSError(
            domain: "ios-window-capture",
            code: 2,
            userInfo: [NSLocalizedDescriptionKey: "Failed to finalize PNG image at \(url.path)."]
        ))
    }
    do {
        let attrs = try FileManager.default.attributesOfItem(atPath: url.path)
        let bytes = (attrs[.size] as? NSNumber)?.intValue ?? 0
        return .success(bytes)
    } catch {
        return .failure(error)
    }
}

private func sleepMilliseconds(_ milliseconds: Int) {
    guard milliseconds > 0 else { return }
    Thread.sleep(forTimeInterval: Double(milliseconds) / 1000.0)
}

private func postLongPress(_ press: LongPressOptions, in window: SCWindow) -> String? {
    let frame = window.frame
    guard frame.width > 0, frame.height > 0 else {
        return "Matched window has an invalid frame."
    }
    let point = CGPoint(
        x: frame.origin.x + CGFloat(press.nx) * frame.width,
        y: frame.origin.y + CGFloat(press.ny) * frame.height
    )
    guard let source = CGEventSource(stateID: .hidSystemState),
          let move = CGEvent(mouseEventSource: source, mouseType: .mouseMoved, mouseCursorPosition: point, mouseButton: .left),
          let down = CGEvent(mouseEventSource: source, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left),
          let up = CGEvent(mouseEventSource: source, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) else {
        return "Failed to create CGEvent for --long-press."
    }
    move.post(tap: .cghidEventTap)
    sleepMilliseconds(30)
    down.post(tap: .cghidEventTap)
    sleepMilliseconds(press.durationMs)
    up.post(tap: .cghidEventTap)
    return nil
}

// MARK: - Commands

private func runList(options: CLIOptions) async -> Never {
    let content = await shareableContent()
    let matches = matchingWindows(content.windows, titleSubstring: options.title)
    let response = ListResponseJSON(ok: true, windows: matches.map(windowInfo))
    writeJSON(response, to: FileHandle.standardOutput)
    exit(ExitCode.success.rawValue)
}

private func runCapture(options: CLIOptions) async -> Never {
    let start = DispatchTime.now().uptimeNanoseconds
    guard let titleSubstring = options.title, let outPath = options.out else {
        emitUsageError("Missing --title or --out")
    }

    let content = await shareableContent()
    let matches = matchingWindows(content.windows, titleSubstring: titleSubstring)
    guard let window = matches.first else {
        let available = matchingWindows(content.windows, titleSubstring: nil).map(windowInfo)
        emitError(
            .windowNotFound,
            codeName: "window_not_found",
            message: "No Simulator or Device Hub window matching title \"\(titleSubstring)\" was found.",
            title: titleSubstring,
            windows: available,
            hint: "Run `ios-window-capture --list` to see available Simulator / Device Hub windows."
        )
    }

    if let press = options.longPress {
        if let inputError = postLongPress(press, in: window) {
            emitError(
                .failure,
                codeName: "input_failed",
                message: inputError,
                title: titleSubstring
            )
        }
        if options.settleMs > 0 {
            sleepMilliseconds(options.settleMs)
        }
    }

    let filter = SCContentFilter(desktopIndependentWindow: window)
    let scale = imageScale(for: filter, window: window)
    let contentRect = filter.contentRect.width > 0 && filter.contentRect.height > 0
        ? filter.contentRect
        : window.frame
    let pixelWidth = max(1, Int((contentRect.width * scale).rounded()))
    let pixelHeight = max(1, Int((contentRect.height * scale).rounded()))

    let configuration = SCStreamConfiguration()
    configuration.width = pixelWidth
    configuration.height = pixelHeight
    configuration.scalesToFit = true
    configuration.preservesAspectRatio = true
    configuration.showsCursor = false
    configuration.capturesAudio = false
    configuration.ignoreShadowsSingleWindow = true
    configuration.ignoreGlobalClipSingleWindow = true
    configuration.captureResolution = .best

    let image: CGImage
    do {
        image = try await SCScreenshotManager.captureImage(
            contentFilter: filter,
            configuration: configuration
        )
    } catch {
        if isPermissionError(error) {
            let ns = error as NSError
            emitPermissionError(details: "\(ns.domain) \(ns.code): \(ns.localizedDescription)")
        }
        let ns = error as NSError
        emitError(
            .failure,
            codeName: "capture_failed",
            message: "ScreenCaptureKit failed to capture the matching window.",
            title: titleSubstring,
            details: "\(ns.domain) \(ns.code): \(ns.localizedDescription)"
        )
    }

    let outputURL = URL(fileURLWithPath: outPath)
    let bytesResult = writePNG(image, to: outputURL)
    let bytes: Int
    switch bytesResult {
    case .success(let count):
        bytes = count
    case .failure(let error):
        emitError(
            .failure,
            codeName: "write_failed",
            message: "Failed to write PNG to \(outPath).",
            title: titleSubstring,
            details: (error as NSError).localizedDescription
        )
    }

    let app = window.owningApplication
    let response = CaptureResponseJSON(
        ok: true,
        title: normalizedText(window.title),
        windowID: window.windowID,
        owner: normalizedText(app?.applicationName),
        bundleId: normalizedText(app?.bundleIdentifier),
        bounds: BoundsJSON(window.frame),
        out: outPath,
        width: image.width,
        height: image.height,
        scale: Double(scale),
        bytes: bytes,
        elapsedMs: elapsedMs(since: start)
    )
    writeJSON(response, to: FileHandle.standardOutput)
    exit(ExitCode.success.rawValue)
}

// MARK: - Entry point
// Top-level await keeps this single-file executable compatible with the plain
// `swiftc ... ios-window-capture.swift` invocation (no -parse-as-library).

private let cliOptions = CLIOptions.parse(Array(CommandLine.arguments.dropFirst()))

if #available(macOS 14.0, *) {
    // Force the lazy CoreGraphics/WindowServer connection before any
    // ScreenCaptureKit filter work. Without this, SCContentFilter's display
    // lookup aborts with CGS_REQUIRE_INIT on macOS 26/27 command-line tools.
    _ = CGMainDisplayID()

    if !CGPreflightScreenCaptureAccess() {
        emitPermissionError(details: "CGPreflightScreenCaptureAccess() returned false.")
    }

    if cliOptions.list {
        await runList(options: cliOptions)
    } else {
        await runCapture(options: cliOptions)
    }
} else {
    emitError(
        .failure,
        codeName: "unsupported_os",
        message: "ScreenCaptureKit window capture requires macOS 14.0 or newer.",
        details: "Current OS: \(ProcessInfo.processInfo.operatingSystemVersionString)"
    )
}
