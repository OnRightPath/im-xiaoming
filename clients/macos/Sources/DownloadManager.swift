import AppKit
import WebKit

final class DownloadManager: NSObject, WKDownloadDelegate {
    static let shared = DownloadManager()

    private struct ActiveDownload {
        let destination: URL
        weak var owner: BrowserWindowController?
    }

    private var active: [ObjectIdentifier: ActiveDownload] = [:]

    private override init() {
        super.init()
    }

    func attach(_ download: WKDownload, owner: BrowserWindowController?) {
        download.delegate = self
        active[ObjectIdentifier(download)] = ActiveDownload(
            destination: downloadsDirectory(),
            owner: owner
        )
    }

    private func downloadsDirectory() -> URL {
        FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
            ?? URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent("Downloads")
    }

    private func available(_ url: URL) -> Bool {
        !FileManager.default.fileExists(atPath: url.path) &&
            !active.values.contains { $0.destination == url }
    }

    private func uniqueDestination(for suggestedFilename: String) -> URL {
        let cleaned = suggestedFilename
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: ":", with: "_")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        let baseName = ["", ".", ".."].contains(cleaned) ? "download" : cleaned

        let dir = downloadsDirectory()
        let initial = dir.appendingPathComponent(baseName)
        if available(initial) {
            return initial
        }

        let ext = initial.pathExtension
        let stem = ext.isEmpty ? baseName : initial.deletingPathExtension().lastPathComponent
        for index in 1...999 {
            let candidateName = ext.isEmpty ? "\(stem) (\(index))" : "\(stem) (\(index)).\(ext)"
            let candidate = dir.appendingPathComponent(candidateName)
            if available(candidate) {
                return candidate
            }
        }
        return dir.appendingPathComponent("\(UUID().uuidString)-\(baseName)")
    }

    func download(
        _ download: WKDownload,
        decideDestinationUsing response: URLResponse,
        suggestedFilename: String,
        completionHandler: @escaping (URL?) -> Void
    ) {
        let dest = uniqueDestination(for: suggestedFilename)
        let id = ObjectIdentifier(download)
        let owner = active[id]?.owner
        active[id] = ActiveDownload(destination: dest, owner: owner)
        owner?.showToast(message: "正在下载 \(dest.lastPathComponent)…", revealURL: nil, autoDismiss: false)
        completionHandler(dest)
    }

    func downloadDidFinish(_ download: WKDownload) {
        let id = ObjectIdentifier(download)
        guard let item = active.removeValue(forKey: id) else { return }
        DispatchQueue.main.async {
            item.owner?.showToast(
                message: "已保存 \(item.destination.lastPathComponent)",
                revealURL: item.destination,
                autoDismiss: true
            )
        }
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        let id = ObjectIdentifier(download)
        let item = active.removeValue(forKey: id)
        DispatchQueue.main.async {
            item?.owner?.showToast(
                message: "下载失败：\(error.localizedDescription)",
                revealURL: nil,
                autoDismiss: true
            )
        }
    }
}
