import AppKit
import Foundation

// Native Apple menu-bar shell. The streaming engine remains a self-contained
// Go executable included inside the .app Resources directory.
final class JeyvoMenu: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem!
    private var startedServer: Process?
    private var statusMenuItem: NSMenuItem!
    private var refreshTimer: Timer?
    private let address = "http://127.0.0.1:8765"

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory) // No Dock window, menu-bar only.
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = statusItem.button {
            if let path = Bundle.main.resourceURL?.appendingPathComponent("jeyvo-tray.png").path,
               let logo = NSImage(contentsOfFile: path) {
                logo.size = NSSize(width: 19, height: 19)
                button.image = logo
                button.image?.isTemplate = false
            } else {
                button.image = NSImage(systemSymbolName: "record.circle", accessibilityDescription: "Jeyvo")
                button.image?.isTemplate = true
            }
            button.toolTip = "Jeyvo — запись прямых эфиров"
        }
        let menu = NSMenu()
        statusMenuItem = NSMenuItem(title: "Подключение…", action: nil, keyEquivalent: "")
        statusMenuItem.isEnabled = false
        menu.addItem(statusMenuItem)
        menu.addItem(.separator())
        let open = NSMenuItem(title: "Открыть панель", action: #selector(openDashboard), keyEquivalent: "o")
        open.target = self
        menu.addItem(open)
        let folder = NSMenuItem(title: "Открыть записи", action: #selector(openRecordings), keyEquivalent: "r")
        folder.target = self
        menu.addItem(folder)
        menu.addItem(.separator())
        let quit = NSMenuItem(title: "Выход", action: #selector(quitApplication), keyEquivalent: "q")
        quit.target = self
        menu.addItem(quit)
        statusItem.menu = menu
        checkAndStart()
        refreshTimer = Timer.scheduledTimer(timeInterval: 6, target: self, selector: #selector(refreshStatus), userInfo: nil, repeats: true)
    }

    private func binaryURL() -> URL? {
        let arch: String
        #if arch(arm64)
        arch = "arm64"
        #else
        arch = "amd64"
        #endif
        return Bundle.main.resourceURL?.appendingPathComponent("jeyvo-darwin-\(arch)")
    }

    private func launchServer() {
        guard startedServer?.isRunning != true, let exe = binaryURL(), FileManager.default.fileExists(atPath: exe.path) else { return }
        let proc = Process()
        proc.executableURL = exe
        proc.arguments = ["--port", "8765"]
        proc.standardOutput = FileHandle.nullDevice // Go server writes rotating logs to ~/...
        proc.standardError = FileHandle.nullDevice
        do { try proc.run(); startedServer = proc }
        catch { statusMenuItem.title = "Ошибка запуска: \(error.localizedDescription)" }
    }

    private func checkAndStart() {
        guard let url = URL(string: address + "/api/health") else { return }
        var request = URLRequest(url: url)
        request.timeoutInterval = 2
        URLSession.shared.dataTask(with: request) { [weak self] data, response, error in
            let ok = ((response as? HTTPURLResponse)?.statusCode == 200)
            DispatchQueue.main.async {
                guard let self = self else { return }
                if ok { self.statusMenuItem.title = "Мониторинг работает" }
                else { self.statusMenuItem.title = "Запуск…"; self.launchServer() }
            }
        }.resume()
    }

    @objc private func refreshStatus() {
        guard let url = URL(string: address + "/api/health") else { return }
        URLSession.shared.dataTask(with: url) { [weak self] data, response, _ in
            DispatchQueue.main.async {
                guard let self = self else { return }
                if let data = data,
                   let response = try? JSONSerialization.jsonObject(with: data) as? [String:Any],
                   let count = response["recording"] as? Int {
                    self.statusMenuItem.title = count > 0 ? "Записывается: \(count)" : "Мониторинг работает"
                } else {
                    self.statusMenuItem.title = "Нет соединения"
                    // If another process owns 8765 this is not ours to stop.
                    if self.startedServer == nil || self.startedServer?.isRunning == false { self.checkAndStart() }
                }
            }
        }.resume()
    }

    @objc private func openDashboard() {
        if let url = URL(string: address) { NSWorkspace.shared.open(url) }
    }
    @objc private func openRecordings() {
        // The server state has the configured path; no fragile assumption that
        // a user still uses the default recordings folder.
        guard let url = URL(string: address + "/api/state") else { return }
        URLSession.shared.dataTask(with: url) { data, _, _ in
            guard let data = data,
                  let decoded = try? JSONSerialization.jsonObject(with: data) as? [String:Any],
                  let settings = decoded["settings"] as? [String:Any],
                  let dir = settings["recordings_dir"] as? String else { return }
            DispatchQueue.main.async { NSWorkspace.shared.open(URL(fileURLWithPath: dir, isDirectory: true)) }
        }.resume()
    }
    @objc private func quitApplication() {
        refreshTimer?.invalidate()
        // Only stop the process this menu app launched itself. If the server
        // came from LaunchAgent, it must be managed by launchctl instead.
        if let process = startedServer, process.isRunning { process.terminate() }
        NSApp.terminate(nil)
    }
}

let app = NSApplication.shared
let delegate = JeyvoMenu()
app.delegate = delegate
app.run()
