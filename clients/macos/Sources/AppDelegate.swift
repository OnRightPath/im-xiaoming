import AppKit
import WebKit

final class AppDelegate: NSObject, NSApplicationDelegate {
    private var windows: [BrowserWindowController] = []
    private var settingsController: SettingsWindowController?
    private var presetMenuItems: [NSMenuItem] = []

    func applicationDidFinishLaunching(_ notification: Notification) {
        buildMainMenu()
        openPrimaryWindow()

        NotificationCenter.default.addObserver(
            self,
            selector: #selector(syncPresetMenuCheckmarks),
            name: AppConfig.serverChangedNotification,
            object: nil
        )
        syncPresetMenuCheckmarks()
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag {
            openPrimaryWindow()
        } else {
            NSApp.windows.first(where: { $0.isVisible })?.makeKeyAndOrderFront(nil)
        }
        return true
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    // MARK: - Window Management

    @discardableResult
    func openPrimaryWindow() -> BrowserWindowController {
        if let existing = windows.first(where: { $0.isPrimary }) {
            existing.showWindow(nil)
            existing.window?.makeKeyAndOrderFront(nil)
            return existing
        }
        let controller = BrowserWindowController(
            configuration: nil,
            initialURL: AppConfig.shared.serverURL,
            isPrimary: true
        )
        registerWindow(controller)
        controller.showWindow(nil)
        controller.window?.makeKeyAndOrderFront(nil)
        return controller
    }

    @discardableResult
    func openChildWindow(configuration: WKWebViewConfiguration, relativeTo parent: NSWindow?) -> BrowserWindowController {
        let controller = BrowserWindowController(
            configuration: configuration,
            initialURL: nil,
            isPrimary: false
        )
        registerWindow(controller)
        positionChild(controller.window, relativeTo: parent)
        controller.showWindow(nil)
        controller.window?.makeKeyAndOrderFront(nil)
        return controller
    }

    @discardableResult
    func openChildWindow(url: URL, relativeTo parent: NSWindow?) -> BrowserWindowController {
        let controller = BrowserWindowController(
            configuration: nil,
            initialURL: url,
            isPrimary: false
        )
        registerWindow(controller)
        positionChild(controller.window, relativeTo: parent)
        controller.showWindow(nil)
        controller.window?.makeKeyAndOrderFront(nil)
        return controller
    }

    private func registerWindow(_ controller: BrowserWindowController) {
        windows.append(controller)
        controller.onClose = { [weak self] closed in
            self?.windows.removeAll { $0 === closed }
        }
    }

    private func positionChild(_ child: NSWindow?, relativeTo parent: NSWindow?) {
        guard let child, let parent else { return }
        let origin = NSPoint(x: parent.frame.origin.x + 28, y: max(40, parent.frame.origin.y - 24))
        child.setFrameOrigin(origin)
    }

    private var activeBrowserController: BrowserWindowController? {
        if let key = NSApp.keyWindow?.windowController as? BrowserWindowController {
            return key
        }
        return windows.first
    }

    // MARK: - Menu Construction

    private func buildMainMenu() {
        let mainMenu = NSMenu()

        // App Menu
        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "关于 im 小明", action: #selector(showAbout), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "连接设置…", action: #selector(openSettings(_:)), keyEquivalent: ",")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "隐藏 im 小明", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let hideOthers = NSMenuItem(
            title: "隐藏其他",
            action: #selector(NSApplication.hideOtherApplications(_:)),
            keyEquivalent: "h"
        )
        hideOthers.keyEquivalentModifierMask = [.command, .option]
        appMenu.addItem(hideOthers)
        appMenu.addItem(withTitle: "全部显示", action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "退出 im 小明", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        mainMenu.addItem(appItem)

        // File Menu
        let fileItem = NSMenuItem()
        let fileMenu = NSMenu(title: "文件")
        fileMenu.addItem(withTitle: "新建窗口", action: #selector(newWindow), keyEquivalent: "n")
        fileMenu.addItem(withTitle: "关闭窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        fileItem.submenu = fileMenu
        mainMenu.addItem(fileItem)

        // Edit Menu (essential for Cmd+C/V/X/A/Z in WKWebView)
        let editItem = NSMenuItem()
        let editMenu = NSMenu(title: "编辑")
        editMenu.addItem(withTitle: "撤销", action: Selector(("undo:")), keyEquivalent: "z")
        let redo = NSMenuItem(title: "重做", action: Selector(("redo:")), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        editMenu.addItem(redo)
        editMenu.addItem(.separator())
        editMenu.addItem(withTitle: "剪切", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        editMenu.addItem(withTitle: "复制", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = editMenu
        mainMenu.addItem(editItem)

        // View Menu
        let viewItem = NSMenuItem()
        let viewMenu = NSMenu(title: "视图")
        viewMenu.addItem(withTitle: "重新加载", action: #selector(reloadActive), keyEquivalent: "r")
        let hardReload = NSMenuItem(title: "强制刷新", action: #selector(hardReloadActive), keyEquivalent: "r")
        hardReload.keyEquivalentModifierMask = [.command, .shift]
        viewMenu.addItem(hardReload)
        viewMenu.addItem(.separator())
        viewMenu.addItem(withTitle: "放大", action: #selector(zoomIn), keyEquivalent: "=")
        viewMenu.addItem(withTitle: "缩小", action: #selector(zoomOut), keyEquivalent: "-")
        viewMenu.addItem(withTitle: "实际大小", action: #selector(zoomReset), keyEquivalent: "0")
        viewMenu.addItem(.separator())
        viewMenu.addItem(withTitle: "返回", action: #selector(goBack), keyEquivalent: "[")
        viewMenu.addItem(withTitle: "前进", action: #selector(goForward), keyEquivalent: "]")
        viewMenu.addItem(.separator())
        let fullScreen = NSMenuItem(title: "切换全屏", action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        fullScreen.keyEquivalentModifierMask = [.control, .command]
        viewMenu.addItem(fullScreen)
        viewItem.submenu = viewMenu
        mainMenu.addItem(viewItem)

        // Connection Menu
        let connItem = NSMenuItem()
        let connMenu = NSMenu(title: "连接")
        presetMenuItems.removeAll()
        for (index, preset) in AppConfig.presets.enumerated() {
            let item = NSMenuItem(
                title: "\(preset.name)  ·  \(preset.url.replacingOccurrences(of: "https://", with: ""))",
                action: #selector(switchPresetFromMenu(_:)),
                keyEquivalent: ""
            )
            item.tag = index
            presetMenuItems.append(item)
            connMenu.addItem(item)
        }
        connMenu.addItem(.separator())
        connMenu.addItem(withTitle: "自定义服务器…", action: #selector(openSettings(_:)), keyEquivalent: "")
        connMenu.addItem(withTitle: "在默认浏览器中打开", action: #selector(openInBrowser), keyEquivalent: "")
        connMenu.addItem(.separator())
        connMenu.addItem(withTitle: "清除缓存并重载", action: #selector(clearCacheAndReload), keyEquivalent: "")
        connItem.submenu = connMenu
        mainMenu.addItem(connItem)

        // Window Menu
        let windowItem = NSMenuItem()
        let windowMenu = NSMenu(title: "窗口")
        windowMenu.addItem(withTitle: "最小化", action: #selector(NSWindow.miniaturize(_:)), keyEquivalent: "m")
        windowMenu.addItem(withTitle: "缩放", action: #selector(NSWindow.zoom(_:)), keyEquivalent: "")
        windowMenu.addItem(.separator())
        windowMenu.addItem(withTitle: "前置全部窗口", action: #selector(NSApplication.arrangeInFront(_:)), keyEquivalent: "")
        windowItem.submenu = windowMenu
        mainMenu.addItem(windowItem)

        NSApp.mainMenu = mainMenu
        NSApp.windowsMenu = windowMenu
    }

    // MARK: - Menu Actions

    @objc private func showAbout() {
        let version = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "1.0.0"
        let alert = NSAlert()
        alert.messageText = "im 小明"
        alert.informativeText = "版本 \(version)\n当前服务器：\(AppConfig.shared.serverURLString)"
        alert.addButton(withTitle: "好")
        alert.runModal()
    }

    @objc func openSettings(_ sender: Any?) {
        if settingsController == nil {
            settingsController = SettingsWindowController()
        }
        settingsController?.syncFromConfig()
        settingsController?.showWindow(nil)
        settingsController?.window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    @objc private func newWindow() {
        openChildWindow(url: AppConfig.shared.serverURL, relativeTo: NSApp.keyWindow)
    }

    @objc private func reloadActive() {
        activeBrowserController?.reload(ignoreCache: false)
    }

    @objc private func hardReloadActive() {
        activeBrowserController?.reload(ignoreCache: true)
    }

    @objc private func zoomIn() {
        AppConfig.shared.pageZoom += 0.1
    }

    @objc private func zoomOut() {
        AppConfig.shared.pageZoom -= 0.1
    }

    @objc private func zoomReset() {
        AppConfig.shared.pageZoom = 1.0
    }

    @objc private func goBack() {
        activeBrowserController?.webView.goBack()
    }

    @objc private func goForward() {
        activeBrowserController?.webView.goForward()
    }

    @objc private func switchPresetFromMenu(_ sender: NSMenuItem) {
        let index = sender.tag
        guard AppConfig.presets.indices.contains(index) else { return }
        AppConfig.shared.serverURLString = AppConfig.presets[index].url
    }

    @objc private func syncPresetMenuCheckmarks() {
        let current = AppConfig.shared.serverURLString
        for (index, item) in presetMenuItems.enumerated() {
            item.state = (AppConfig.presets[index].url == current) ? .on : .off
        }
        if windows.isEmpty {
            openPrimaryWindow()
        }
    }

    @objc private func openInBrowser() {
        let url = activeBrowserController?.webView.url ?? AppConfig.shared.serverURL
        NSWorkspace.shared.open(url)
    }

    @objc private func clearCacheAndReload() {
        let cacheTypes: Set<String> = [
            WKWebsiteDataTypeDiskCache,
            WKWebsiteDataTypeMemoryCache,
            WKWebsiteDataTypeFetchCache,
        ]
        WKWebsiteDataStore.default().removeData(ofTypes: cacheTypes, modifiedSince: .distantPast) { [weak self] in
            DispatchQueue.main.async {
                self?.activeBrowserController?.reload(ignoreCache: true)
            }
        }
    }
}
