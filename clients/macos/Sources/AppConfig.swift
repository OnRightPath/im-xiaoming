import AppKit

final class AppConfig {
    static let shared = AppConfig()

    struct ServerPreset: Equatable {
        let name: String
        let url: String
        let note: String
    }

    static let defaultServerURL = "http://127.0.0.1:20204"

    static let presets: [ServerPreset] = [
        ServerPreset(name: "本机服务", url: "http://127.0.0.1:20204", note: "本地默认监听端口"),
        ServerPreset(name: "自建公网", url: "https://im-xiaoming.example.com", note: "替换为你的 HTTPS 服务端域名"),
    ]

    static let serverChangedNotification = Notification.Name("IMXiaomingServerChanged")
    static let zoomChangedNotification = Notification.Name("IMXiaomingZoomChanged")

    private let defaults = UserDefaults.standard
    private let serverURLKey = "im_xiaoming.server_url"
    private let themeKey = "im_xiaoming.last_theme"
    private let pageZoomKey = "im_xiaoming.page_zoom"

    private init() {}

    var serverURLString: String {
        get {
            let stored = defaults.string(forKey: serverURLKey)?.trimmingCharacters(in: .whitespacesAndNewlines)
            if let stored, !stored.isEmpty, Self.normalizeURL(stored) != nil {
                return stored
            }
            return Self.defaultServerURL
        }
        set {
            guard let normalized = Self.normalizeURL(newValue) else { return }
            let previous = serverURLString
            defaults.set(normalized, forKey: serverURLKey)
            if previous != normalized {
                NotificationCenter.default.post(name: Self.serverChangedNotification, object: normalized)
            }
        }
    }

    var serverURL: URL {
        URL(string: serverURLString) ?? URL(string: Self.defaultServerURL)!
    }

    func matchesServer(scheme: String?, host: String?, port: Int?) -> Bool {
        let server = serverURL
        guard let scheme = scheme?.lowercased(), scheme == server.scheme?.lowercased(),
              let host = host?.lowercased(), host == server.host?.lowercased() else { return false }
        let defaultPort = scheme == "https" ? 443 : 80
        return (port ?? defaultPort) == (server.port ?? defaultPort)
    }

    func matchesServer(_ url: URL) -> Bool {
        matchesServer(scheme: url.scheme, host: url.host, port: url.port)
    }

    var lastTheme: String {
        get { defaults.string(forKey: themeKey) ?? "light" }
        set { defaults.set(newValue == "dark" ? "dark" : "light", forKey: themeKey) }
    }

    var pageZoom: CGFloat {
        get {
            let v = defaults.double(forKey: pageZoomKey)
            return v >= 0.7 && v <= 1.6 ? CGFloat(v) : 1.0
        }
        set {
            let clamped = min(max(newValue, 0.7), 1.6)
            defaults.set(Double(clamped), forKey: pageZoomKey)
            NotificationCenter.default.post(name: Self.zoomChangedNotification, object: clamped)
        }
    }

    static func normalizeURL(_ raw: String) -> String? {
        var text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return nil }
        if !text.contains("://") {
            text = "https://" + text
        }
        guard var components = URLComponents(string: text),
              let scheme = components.scheme?.lowercased(),
              scheme == "https" || scheme == "http",
              let host = components.host, !host.isEmpty else {
            return nil
        }
        components.scheme = scheme
        if components.path == "/" {
            components.path = ""
        }
        return components.url?.absoluteString
    }

    static func canvasBackgroundColor(for theme: String) -> NSColor {
        if theme == "dark" {
            return NSColor(srgbRed: 0x14 / 255.0, green: 0x1b / 255.0, blue: 0x25 / 255.0, alpha: 1.0)
        }
        return NSColor(srgbRed: 0xda / 255.0, green: 0xe2 / 255.0, blue: 0xed / 255.0, alpha: 1.0)
    }

    static func appearance(for theme: String) -> NSAppearance? {
        NSAppearance(named: theme == "dark" ? .darkAqua : .aqua)
    }
}
