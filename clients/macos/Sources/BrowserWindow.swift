import AppKit
import WebKit

final class BrowserWindowController: NSWindowController, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    let webView: WKWebView
    let isPrimary: Bool

    private var progressObservation: NSKeyValueObservation?
    private var titleObservation: NSKeyValueObservation?
    private var currentTheme: String = AppConfig.shared.lastTheme
    private var isShowingError = false

    private let progressBar = NSView()
    private var progressWidthConstraint: NSLayoutConstraint?

    private let errorBackdrop = NSView()
    private let errorTitleLabel = NSTextField(labelWithString: "无法连接到 im 小明")
    private let errorDetailLabel = NSTextField(wrappingLabelWithString: "")

    private let toastContainer = NSVisualEffectView()
    private let toastLabel = NSTextField(labelWithString: "")
    private let toastActionButton = NSButton(title: "在访达中显示", target: nil, action: nil)
    private var toastRevealURL: URL?
    private var toastHideWorkItem: DispatchWorkItem?

    var onClose: ((BrowserWindowController) -> Void)?

    init(configuration: WKWebViewConfiguration? = nil, initialURL: URL? = nil, isPrimary: Bool = true) {
        self.isPrimary = isPrimary
        let config = configuration ?? WebBridge.shared.makeConfiguration()
        self.webView = WKWebView(frame: .zero, configuration: config)

        let defaultRect = NSRect(x: 0, y: 0, width: 1280, height: 840)
        let styleMask: NSWindow.StyleMask = [
            .titled,
            .closable,
            .miniaturizable,
            .resizable,
            .fullSizeContentView,
        ]
        let window = NSWindow(
            contentRect: defaultRect,
            styleMask: styleMask,
            backing: .buffered,
            defer: false
        )
        window.title = "im 小明"
        window.titleVisibility = .hidden
        window.titlebarAppearsTransparent = true
        window.isMovableByWindowBackground = false
        window.isReleasedWhenClosed = false
        window.minSize = NSSize(width: 780, height: 540)
        window.collectionBehavior = [.fullScreenPrimary]
        window.tabbingMode = .disallowed

        super.init(window: window)
        window.delegate = self

        applyTheme(currentTheme)
        configureWebView()
        setupLayout()

        if isPrimary {
            let restored = window.setFrameAutosaveName("IMXiaomingMainWindow")
            if !restored {
                window.center()
            }
        } else {
            window.setContentSize(NSSize(width: 1120, height: 780))
            window.center()
        }

        WebBridge.shared.register(webView: webView, owner: self)

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleServerChanged),
            name: AppConfig.serverChangedNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleZoomChanged),
            name: AppConfig.zoomChangedNotification,
            object: nil
        )
        NSWorkspace.shared.notificationCenter.addObserver(
            self,
            selector: #selector(handleSystemWake),
            name: NSWorkspace.didWakeNotification,
            object: nil
        )

        if let url = initialURL {
            load(url: url)
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    deinit {
        progressObservation?.invalidate()
        titleObservation?.invalidate()
        WebBridge.shared.unregister(webView: webView)
        NotificationCenter.default.removeObserver(self)
        NSWorkspace.shared.notificationCenter.removeObserver(self)
    }

    private func configureWebView() {
        webView.navigationDelegate = self
        webView.uiDelegate = self
        webView.allowsBackForwardNavigationGestures = false
        webView.allowsMagnification = false
        webView.pageZoom = AppConfig.shared.pageZoom
        if webView.responds(to: Selector(("setDrawsBackground:"))) {
            webView.setValue(false, forKey: "drawsBackground")
        }
        if #available(macOS 13.3, *) {
            webView.isInspectable = true
        }

        progressObservation = webView.observe(\.estimatedProgress, options: [.new]) { [weak self] webView, _ in
            DispatchQueue.main.async {
                self?.updateProgress(webView.estimatedProgress)
            }
        }
        titleObservation = webView.observe(\.title, options: [.new]) { [weak self] webView, _ in
            DispatchQueue.main.async {
                let title = webView.title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                self?.window?.title = title.isEmpty ? "im 小明" : title
            }
        }
    }

    private func setupLayout() {
        guard let contentView = window?.contentView else { return }
        contentView.wantsLayer = true

        webView.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(webView)
        NSLayoutConstraint.activate([
            webView.leadingAnchor.constraint(equalTo: contentView.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: contentView.trailingAnchor),
            webView.topAnchor.constraint(equalTo: contentView.topAnchor),
            webView.bottomAnchor.constraint(equalTo: contentView.bottomAnchor),
        ])

        setupProgressBar(in: contentView)
        setupErrorOverlay(in: contentView)
        setupToast(in: contentView)
    }

    private func setupProgressBar(in container: NSView) {
        progressBar.wantsLayer = true
        progressBar.layer?.backgroundColor = NSColor(srgbRed: 0x4a / 255.0, green: 0x90 / 255.0, blue: 0xd9 / 255.0, alpha: 0.92).cgColor
        progressBar.alphaValue = 0
        progressBar.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(progressBar)

        let widthConstraint = progressBar.widthAnchor.constraint(equalToConstant: 0)
        progressWidthConstraint = widthConstraint
        NSLayoutConstraint.activate([
            progressBar.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            progressBar.topAnchor.constraint(equalTo: container.topAnchor),
            progressBar.heightAnchor.constraint(equalToConstant: 2),
            widthConstraint,
        ])
    }

    private func setupErrorOverlay(in container: NSView) {
        errorBackdrop.isHidden = true
        errorBackdrop.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(errorBackdrop)
        NSLayoutConstraint.activate([
            errorBackdrop.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            errorBackdrop.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            errorBackdrop.topAnchor.constraint(equalTo: container.topAnchor),
            errorBackdrop.bottomAnchor.constraint(equalTo: container.bottomAnchor),
        ])

        let card = NSVisualEffectView()
        card.material = .hudWindow
        card.blendingMode = .withinWindow
        card.state = .active
        card.wantsLayer = true
        card.layer?.cornerRadius = 18
        card.layer?.borderWidth = 1
        card.layer?.borderColor = NSColor.white.withAlphaComponent(0.28).cgColor
        card.translatesAutoresizingMaskIntoConstraints = false
        errorBackdrop.addSubview(card)

        let iconView = NSImageView()
        if let symbol = NSImage(systemSymbolName: "wifi.exclamationmark", accessibilityDescription: nil) {
            let cfg = NSImage.SymbolConfiguration(pointSize: 30, weight: .regular)
            iconView.image = symbol.withSymbolConfiguration(cfg)
            iconView.contentTintColor = .secondaryLabelColor
        }
        iconView.translatesAutoresizingMaskIntoConstraints = false

        errorTitleLabel.font = .systemFont(ofSize: 17, weight: .semibold)
        errorTitleLabel.alignment = .center
        errorTitleLabel.translatesAutoresizingMaskIntoConstraints = false

        errorDetailLabel.font = .systemFont(ofSize: 12.5)
        errorDetailLabel.textColor = .secondaryLabelColor
        errorDetailLabel.alignment = .center
        errorDetailLabel.maximumNumberOfLines = 4
        errorDetailLabel.translatesAutoresizingMaskIntoConstraints = false

        let retryBtn = NSButton(title: "重试连接", target: self, action: #selector(retryConnection))
        retryBtn.bezelStyle = .rounded
        retryBtn.keyEquivalent = "\r"

        let switchBtn = NSButton(title: "切换服务器", target: self, action: #selector(openServerSettings))
        switchBtn.bezelStyle = .rounded

        let buttons = NSStackView(views: [switchBtn, retryBtn])
        buttons.orientation = .horizontal
        buttons.spacing = 10
        buttons.translatesAutoresizingMaskIntoConstraints = false

        let stack = NSStackView(views: [iconView, errorTitleLabel, errorDetailLabel, buttons])
        stack.orientation = .vertical
        stack.alignment = .centerX
        stack.spacing = 12
        stack.setCustomSpacing(18, after: errorDetailLabel)
        stack.translatesAutoresizingMaskIntoConstraints = false
        card.addSubview(stack)

        NSLayoutConstraint.activate([
            card.centerXAnchor.constraint(equalTo: errorBackdrop.centerXAnchor),
            card.centerYAnchor.constraint(equalTo: errorBackdrop.centerYAnchor),
            card.widthAnchor.constraint(equalToConstant: 380),
            stack.leadingAnchor.constraint(equalTo: card.leadingAnchor, constant: 28),
            stack.trailingAnchor.constraint(equalTo: card.trailingAnchor, constant: -28),
            stack.topAnchor.constraint(equalTo: card.topAnchor, constant: 28),
            stack.bottomAnchor.constraint(equalTo: card.bottomAnchor, constant: -26),
        ])
    }

    private func setupToast(in container: NSView) {
        toastContainer.material = .hudWindow
        toastContainer.blendingMode = .withinWindow
        toastContainer.state = .active
        toastContainer.wantsLayer = true
        toastContainer.layer?.cornerRadius = 11
        toastContainer.layer?.borderWidth = 1
        toastContainer.layer?.borderColor = NSColor.white.withAlphaComponent(0.24).cgColor
        toastContainer.alphaValue = 0
        toastContainer.isHidden = true
        toastContainer.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(toastContainer)

        toastLabel.font = .systemFont(ofSize: 12.5, weight: .medium)
        toastLabel.lineBreakMode = .byTruncatingMiddle
        toastLabel.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)

        toastActionButton.bezelStyle = .rounded
        toastActionButton.controlSize = .small
        toastActionButton.target = self
        toastActionButton.action = #selector(revealToastFile)

        let stack = NSStackView(views: [toastLabel, toastActionButton])
        stack.orientation = .horizontal
        stack.alignment = .centerY
        stack.spacing = 10
        stack.translatesAutoresizingMaskIntoConstraints = false
        toastContainer.addSubview(stack)

        NSLayoutConstraint.activate([
            toastContainer.trailingAnchor.constraint(equalTo: container.trailingAnchor, constant: -16),
            toastContainer.bottomAnchor.constraint(equalTo: container.bottomAnchor, constant: -16),
            toastContainer.widthAnchor.constraint(lessThanOrEqualToConstant: 420),
            stack.leadingAnchor.constraint(equalTo: toastContainer.leadingAnchor, constant: 14),
            stack.trailingAnchor.constraint(equalTo: toastContainer.trailingAnchor, constant: -12),
            stack.topAnchor.constraint(equalTo: toastContainer.topAnchor, constant: 8),
            stack.bottomAnchor.constraint(equalTo: toastContainer.bottomAnchor, constant: -8),
        ])
    }

    // MARK: - Public Controls

    func load(url: URL) {
        hideErrorOverlay()
        var request = URLRequest(url: url, cachePolicy: .useProtocolCachePolicy, timeoutInterval: 25)
        request.httpShouldHandleCookies = true
        webView.load(request)
    }

    func reload(ignoreCache: Bool = false) {
        hideErrorOverlay()
        if webView.url == nil {
            load(url: AppConfig.shared.serverURL)
            return
        }
        if ignoreCache {
            webView.reloadFromOrigin()
        } else {
            webView.reload()
        }
    }

    func applyTheme(_ theme: String) {
        let normalized = theme == "dark" ? "dark" : "light"
        currentTheme = normalized
        AppConfig.shared.lastTheme = normalized
        window?.appearance = AppConfig.appearance(for: normalized)
        window?.backgroundColor = AppConfig.canvasBackgroundColor(for: normalized)
    }

    func pushLayoutMetrics() {
        guard let window else { return }
        let isFullScreen = window.styleMask.contains(.fullScreen)
        let titlebarHeight = isFullScreen ? 0.0 : max(28.0, window.frame.height - window.contentLayoutRect.height)
        let js = "window.__cbMacUpdateLayout && window.__cbMacUpdateLayout(\(Int(round(titlebarHeight))), \(isFullScreen ? "true" : "false"));"
        webView.evaluateJavaScript(js, completionHandler: nil)
    }

    func performHeaderDrag() {
        guard let window,
              let event = NSApp.currentEvent,
              (NSEvent.pressedMouseButtons & 1) != 0,
              (event.type == .leftMouseDown || event.type == .leftMouseDragged) else {
            return
        }
        window.performDrag(with: event)
    }

    func performHeaderDoubleClick() {
        guard let window else { return }
        let action = UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick") ?? "Maximize"
        if action == "Minimize" {
            window.miniaturize(nil)
        } else if action != "None" {
            window.zoom(nil)
        }
    }

    func showToast(message: String, revealURL: URL?, autoDismiss: Bool) {
        toastHideWorkItem?.cancel()
        toastLabel.stringValue = message
        toastRevealURL = revealURL
        toastActionButton.isHidden = (revealURL == nil)

        toastContainer.isHidden = false
        NSAnimationContext.runAnimationGroup { ctx in
            ctx.duration = 0.18
            toastContainer.animator().alphaValue = 1
        }

        if autoDismiss {
            let item = DispatchWorkItem { [weak self] in
                self?.hideToast()
            }
            toastHideWorkItem = item
            DispatchQueue.main.asyncAfter(deadline: .now() + 4.5, execute: item)
        }
    }

    private func hideToast() {
        NSAnimationContext.runAnimationGroup({ ctx in
            ctx.duration = 0.25
            toastContainer.animator().alphaValue = 0
        }, completionHandler: { [weak self] in
            if self?.toastContainer.alphaValue == 0 {
                self?.toastContainer.isHidden = true
            }
        })
    }

    private func updateProgress(_ progress: Double) {
        guard let container = window?.contentView else { return }
        let clamped = max(0.0, min(1.0, progress))
        progressWidthConstraint?.constant = container.bounds.width * CGFloat(clamped)
        if clamped > 0.01 && clamped < 0.995 {
            progressBar.alphaValue = 1
        } else {
            NSAnimationContext.runAnimationGroup { ctx in
                ctx.duration = 0.22
                progressBar.animator().alphaValue = 0
            }
        }
    }

    private func showErrorOverlay(_ error: Error) {
        isShowingError = true
        let target = AppConfig.shared.serverURLString
        errorTitleLabel.stringValue = "无法连接到 im 小明"
        errorDetailLabel.stringValue = "\(target)\n\(error.localizedDescription)"
        errorBackdrop.isHidden = false
    }

    private func hideErrorOverlay() {
        isShowingError = false
        errorBackdrop.isHidden = true
    }

    // MARK: - Actions & Notifications

    @objc private func retryConnection() {
        load(url: AppConfig.shared.serverURL)
    }

    @objc private func openServerSettings() {
        (NSApp.delegate as? AppDelegate)?.openSettings(nil)
    }

    @objc private func revealToastFile() {
        guard let url = toastRevealURL else { return }
        NSWorkspace.shared.activateFileViewerSelecting([url])
        hideToast()
    }

    @objc private func handleServerChanged() {
        if isPrimary {
            load(url: AppConfig.shared.serverURL)
        }
    }

    @objc private func handleZoomChanged() {
        webView.pageZoom = AppConfig.shared.pageZoom
    }

    @objc private func handleSystemWake() {
        if isShowingError {
            load(url: AppConfig.shared.serverURL)
        }
    }

    // MARK: - NSWindowDelegate

    func windowDidResize(_ notification: Notification) {
        pushLayoutMetrics()
    }

    func windowDidEnterFullScreen(_ notification: Notification) {
        pushLayoutMetrics()
    }

    func windowDidExitFullScreen(_ notification: Notification) {
        pushLayoutMetrics()
    }

    func windowWillClose(_ notification: Notification) {
        onClose?(self)
    }

    // MARK: - WKNavigationDelegate

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        hideErrorOverlay()
        pushLayoutMetrics()
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        hideErrorOverlay()
        pushLayoutMetrics()
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        handleNavigationError(error)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        handleNavigationError(error)
    }

    private func handleNavigationError(_ error: Error) {
        let nsError = error as NSError
        if nsError.domain == NSURLErrorDomain && nsError.code == NSURLErrorCancelled {
            return
        }
        // WebKitErrorFrameLoadInterruptedByPolicyChange (102) fires when a navigation becomes a file download.
        if nsError.domain == "WebKitErrorDomain" && nsError.code == 102 {
            return
        }
        showErrorOverlay(error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        reload(ignoreCache: false)
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
    ) {
        if navigationAction.shouldPerformDownload {
            decisionHandler(.download)
            return
        }

        guard let url = navigationAction.request.url else {
            decisionHandler(.allow)
            return
        }

        let scheme = url.scheme?.lowercased() ?? ""
        if scheme == "mailto" || scheme == "tel" {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }

        // Always allow subframes (e.g. whiteboard-sandbox.html, PDF iframe) and internal schemes.
        if let targetFrame = navigationAction.targetFrame, !targetFrame.isMainFrame {
            decisionHandler(.allow)
            return
        }

        let isSameOrigin = AppConfig.shared.matchesServer(url)
        if navigationAction.targetFrame == nil {
            if isSameOrigin {
                (NSApp.delegate as? AppDelegate)?.openChildWindow(url: url, relativeTo: window)
            } else if scheme == "http" || scheme == "https" {
                NSWorkspace.shared.open(url)
            }
            decisionHandler(.cancel)
            return
        }

        if navigationAction.navigationType == .linkActivated && !isSameOrigin && (scheme == "http" || scheme == "https") {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }

        decisionHandler(.allow)
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationResponse: WKNavigationResponse,
        decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void
    ) {
        if let httpResponse = navigationResponse.response as? HTTPURLResponse,
           let disposition = httpResponse.value(forHTTPHeaderField: "Content-Disposition")?.lowercased(),
           disposition.contains("attachment") {
            decisionHandler(.download)
            return
        }
        if !navigationResponse.canShowMIMEType {
            decisionHandler(.download)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        DownloadManager.shared.attach(download, owner: self)
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        DownloadManager.shared.attach(download, owner: self)
    }

    // MARK: - WKUIDelegate

    func webView(
        _ webView: WKWebView,
        createWebViewWith configuration: WKWebViewConfiguration,
        for navigationAction: WKNavigationAction,
        windowFeatures: WKWindowFeatures
    ) -> WKWebView? {
        if let url = navigationAction.request.url,
           let scheme = url.scheme?.lowercased(),
           (scheme == "http" || scheme == "https"),
           !AppConfig.shared.matchesServer(url) {
            NSWorkspace.shared.open(url)
            return nil
        }

        guard let delegate = NSApp.delegate as? AppDelegate else { return nil }
        return delegate.openChildWindow(configuration: configuration, relativeTo: window).webView
    }

    func webViewDidClose(_ webView: WKWebView) {
        window?.close()
    }

    func webView(
        _ webView: WKWebView,
        runOpenPanelWith parameters: WKOpenPanelParameters,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping ([URL]?) -> Void
    ) {
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.resolvesAliases = true

        if let window {
            panel.beginSheetModal(for: window) { response in
                completionHandler(response == .OK ? panel.urls : nil)
            }
        } else {
            let response = panel.runModal()
            completionHandler(response == .OK ? panel.urls : nil)
        }
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptAlertPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping () -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = "im 小明"
        alert.informativeText = message
        alert.addButton(withTitle: "好")
        if let window {
            alert.beginSheetModal(for: window) { _ in completionHandler() }
        } else {
            alert.runModal()
            completionHandler()
        }
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptConfirmPanelWithMessage message: String,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping (Bool) -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = "确认操作"
        alert.informativeText = message
        alert.addButton(withTitle: "确定")
        alert.addButton(withTitle: "取消")
        if let window {
            alert.beginSheetModal(for: window) { response in
                completionHandler(response == .alertFirstButtonReturn)
            }
        } else {
            completionHandler(alert.runModal() == .alertFirstButtonReturn)
        }
    }

    func webView(
        _ webView: WKWebView,
        runJavaScriptTextInputPanelWithPrompt prompt: String,
        defaultText: String?,
        initiatedByFrame frame: WKFrameInfo,
        completionHandler: @escaping (String?) -> Void
    ) {
        let alert = NSAlert()
        alert.messageText = prompt
        alert.addButton(withTitle: "确定")
        alert.addButton(withTitle: "取消")
        let input = NSTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        input.stringValue = defaultText ?? ""
        alert.accessoryView = input
        if let window {
            alert.beginSheetModal(for: window) { response in
                completionHandler(response == .alertFirstButtonReturn ? input.stringValue : nil)
            }
        } else {
            let response = alert.runModal()
            completionHandler(response == .alertFirstButtonReturn ? input.stringValue : nil)
        }
    }

    @available(macOS 12.0, *)
    func webView(
        _ webView: WKWebView,
        requestMediaCapturePermissionFor origin: WKSecurityOrigin,
        initiatedByFrame frame: WKFrameInfo,
        type: WKMediaCaptureType,
        decisionHandler: @escaping (WKPermissionDecision) -> Void
    ) {
        if frame.isMainFrame && AppConfig.shared.matchesServer(
            scheme: origin.protocol, host: origin.host, port: origin.port == 0 ? nil : origin.port
        ) {
            decisionHandler(.grant)
        } else {
            decisionHandler(.prompt)
        }
    }
}
