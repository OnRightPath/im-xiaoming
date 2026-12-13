import AppKit

final class SettingsWindowController: NSWindowController {
    private let urlField = NSTextField()
    private let errorLabel = NSTextField(labelWithString: "")
    private var presetButtons: [NSButton] = []

    init() {
        let window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 470, height: 270),
            styleMask: [.titled, .closable],
            backing: .buffered,
            defer: false
        )
        window.title = "连接设置"
        window.isReleasedWhenClosed = false
        window.center()

        super.init(window: window)
        setupUI()
        syncFromConfig()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    private func setupUI() {
        guard let contentView = window?.contentView else { return }

        let heading = NSTextField(labelWithString: "远程服务器地址")
        heading.font = .systemFont(ofSize: 13, weight: .semibold)

        let presetRow = NSStackView()
        presetRow.orientation = .horizontal
        presetRow.spacing = 8
        presetRow.distribution = .fillEqually

        for (index, preset) in AppConfig.presets.enumerated() {
            let btn = NSButton(title: preset.name, target: self, action: #selector(selectPreset(_:)))
            btn.bezelStyle = .rounded
            btn.tag = index
            btn.toolTip = "\(preset.url) · \(preset.note)"
            presetButtons.append(btn)
            presetRow.addArrangedSubview(btn)
        }

        urlField.placeholderString = "https://im-xiaoming.example.com"
        urlField.font = .monospacedSystemFont(ofSize: 12.5, weight: .regular)
        urlField.target = self
        urlField.action = #selector(saveAndConnect)

        let hint = NSTextField(wrappingLabelWithString: "默认连接本地服务 http://127.0.0.1:20204，可改为你的自建服务器地址；切换域名时需按新域重新登录。")
        hint.font = .systemFont(ofSize: 11.5)
        hint.textColor = .secondaryLabelColor

        errorLabel.font = .systemFont(ofSize: 12)
        errorLabel.textColor = .systemRed
        errorLabel.isHidden = true

        let cancelBtn = NSButton(title: "取消", target: self, action: #selector(closeSheet))
        cancelBtn.bezelStyle = .rounded
        cancelBtn.keyEquivalent = "\u{1b}"

        let saveBtn = NSButton(title: "保存并连接", target: self, action: #selector(saveAndConnect))
        saveBtn.bezelStyle = .rounded
        saveBtn.keyEquivalent = "\r"

        let actionRow = NSStackView(views: [NSView(), cancelBtn, saveBtn])
        actionRow.orientation = .horizontal
        actionRow.spacing = 10

        let stack = NSStackView(views: [heading, presetRow, urlField, hint, errorLabel, actionRow])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 12
        stack.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(stack)

        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: contentView.leadingAnchor, constant: 24),
            stack.trailingAnchor.constraint(equalTo: contentView.trailingAnchor, constant: -24),
            stack.topAnchor.constraint(equalTo: contentView.topAnchor, constant: 22),
            stack.bottomAnchor.constraint(lessThanOrEqualTo: contentView.bottomAnchor, constant: -20),
            presetRow.widthAnchor.constraint(equalTo: stack.widthAnchor),
            urlField.widthAnchor.constraint(equalTo: stack.widthAnchor),
            hint.widthAnchor.constraint(equalTo: stack.widthAnchor),
            actionRow.widthAnchor.constraint(equalTo: stack.widthAnchor),
        ])
    }

    func syncFromConfig() {
        let current = AppConfig.shared.serverURLString
        urlField.stringValue = current
        errorLabel.isHidden = true
        highlightMatchingPreset(current)
    }

    private func highlightMatchingPreset(_ url: String) {
        let normalized = AppConfig.normalizeURL(url) ?? url
        for (index, btn) in presetButtons.enumerated() {
            let matches = AppConfig.presets[index].url == normalized
            btn.contentTintColor = matches ? .controlAccentColor : nil
        }
    }

    @objc private func selectPreset(_ sender: NSButton) {
        let index = sender.tag
        guard AppConfig.presets.indices.contains(index) else { return }
        let url = AppConfig.presets[index].url
        urlField.stringValue = url
        errorLabel.isHidden = true
        highlightMatchingPreset(url)
    }

    @objc private func saveAndConnect() {
        let raw = urlField.stringValue
        guard let normalized = AppConfig.normalizeURL(raw) else {
            errorLabel.stringValue = "请输入有效的 http 或 https 地址"
            errorLabel.isHidden = false
            return
        }
        AppConfig.shared.serverURLString = normalized
        window?.close()
    }

    @objc private func closeSheet() {
        window?.close()
    }
}
