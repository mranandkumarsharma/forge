// ForgeBar: a menu bar companion for Forge.
//
// It reads the state the background agent (`forge agent install`) writes
// every minute, so it adds no collection of its own. It shows the number of
// open problems, lists them, and opens the dashboard.
import AppKit
import Foundation

// MARK: - Agent state

struct AgentState: Decodable {
    var last_run: String?
    var notified: [String: String]?
    var last_error: String?
}

struct Summary {
    var problems: [String]      // finding titles, sorted
    var lastRun: Date?
    var error: String?
    var agentMissing: Bool

    var title: String { problems.isEmpty ? "" : " \(problems.count)" }
}

func summarize(stateData: Data?, now: Date = Date()) -> Summary {
    guard let data = stateData else {
        return Summary(problems: [], lastRun: nil, error: nil, agentMissing: true)
    }
    guard let st = try? JSONDecoder().decode(AgentState.self, from: data) else {
        return Summary(problems: [], lastRun: nil, error: "Unreadable agent state", agentMissing: false)
    }
    let iso = ISO8601DateFormatter()
    iso.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    var last = st.last_run.flatMap { iso.date(from: $0) }
    if last == nil, let s = st.last_run {
        iso.formatOptions = [.withInternetDateTime]
        last = iso.date(from: s)
    }
    // The agent runs every minute; older state means it is not running.
    let stale = last.map { now.timeIntervalSince($0) > 5 * 60 } ?? true
    return Summary(problems: (st.notified ?? [:]).values.sorted(), lastRun: last,
                   error: st.last_error.flatMap { $0.isEmpty ? nil : $0 }, agentMissing: stale)
}

let home = FileManager.default.homeDirectoryForCurrentUser
let statePath = home.appendingPathComponent("Library/Application Support/Forge/agent.json")

/// forgeBinary finds the forge executable.
func forgeBinary() -> String? {
    var candidates = [home.appendingPathComponent("bin/forge").path, "/opt/homebrew/bin/forge", "/usr/local/bin/forge"]
    if let env = ProcessInfo.processInfo.environment["FORGE_BIN"] { candidates.insert(env, at: 0) }
    return candidates.first { FileManager.default.isExecutableFile(atPath: $0) }
}

// MARK: - App

final class AppDelegate: NSObject, NSApplicationDelegate {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    var timer: Timer?
    var dashboard: Process?
    var dashboardURL: URL?

    func applicationDidFinishLaunching(_ note: Notification) {
        if let button = item.button {
            button.image = NSImage(systemSymbolName: "hammer", accessibilityDescription: "Forge")
            button.imagePosition = .imageLeading
        }
        refresh()
        timer = Timer.scheduledTimer(withTimeInterval: 30, repeats: true) { [weak self] _ in self?.refresh() }
    }

    func applicationWillTerminate(_ note: Notification) {
        dashboard?.interrupt() // Ctrl-C equivalent: clean shutdown
    }

    @objc func refresh() {
        let s = summarize(stateData: try? Data(contentsOf: statePath))
        item.button?.title = s.title
        item.button?.toolTip = s.problems.isEmpty ? "Forge: no problems" : "Forge: \(s.problems.count) problem(s)"
        item.menu = buildMenu(s)
    }

    func buildMenu(_ s: Summary) -> NSMenu {
        let menu = NSMenu()
        let header = s.problems.isEmpty ? "No problems" : "\(s.problems.count) problem\(s.problems.count == 1 ? "" : "s")"
        menu.addItem(withTitle: header, action: nil, keyEquivalent: "").isEnabled = false
        for p in s.problems {
            let mi = NSMenuItem(title: "  " + p, action: #selector(openDashboard), keyEquivalent: "")
            mi.target = self
            menu.addItem(mi)
        }
        if s.agentMissing {
            menu.addItem(.separator())
            menu.addItem(withTitle: "Background checks are off", action: nil, keyEquivalent: "").isEnabled = false
            let mi = NSMenuItem(title: "Turn on (forge agent install)…", action: #selector(installAgent), keyEquivalent: "")
            mi.target = self
            menu.addItem(mi)
        } else if let last = s.lastRun {
            let f = RelativeDateTimeFormatter()
            menu.addItem(withTitle: "Checked " + f.localizedString(for: last, relativeTo: Date()), action: nil, keyEquivalent: "").isEnabled = false
        }
        if let e = s.error {
            menu.addItem(withTitle: "Last error: " + e, action: nil, keyEquivalent: "").isEnabled = false
        }
        menu.addItem(.separator())
        let open = NSMenuItem(title: "Open dashboard", action: #selector(openDashboard), keyEquivalent: "d")
        open.target = self
        menu.addItem(open)
        let now = NSMenuItem(title: "Check now", action: #selector(checkNow), keyEquivalent: "r")
        now.target = self
        menu.addItem(now)
        menu.addItem(.separator())
        menu.addItem(withTitle: "Quit ForgeBar", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        return menu
    }

    func alert(_ text: String) {
        let a = NSAlert()
        a.messageText = "Forge"
        a.informativeText = text
        a.runModal()
    }

    /// openDashboard starts `forge dashboard` once and reopens its URL after.
    @objc func openDashboard() {
        if dashboard?.isRunning == true {
            // Without a URL it is still starting, and opens the browser itself.
            if let url = dashboardURL { NSWorkspace.shared.open(url) }
            return
        }
        dashboardURL = nil // of a dashboard that has ended
        guard let bin = forgeBinary() else {
            alert("forge was not found. Copy it to ~/bin/forge (see the README).")
            return
        }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: bin)
        p.arguments = ["dashboard"]
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        pipe.fileHandleForReading.readabilityHandler = { [weak self] h in
            let data = h.availableData
            if data.isEmpty { // the dashboard ended; the handler would be called for ever
                h.readabilityHandler = nil
                return
            }
            guard let line = String(data: data, encoding: .utf8),
                  let r = line.range(of: #"http://127\.0\.0\.1:\d+/#token=[0-9a-f]+"#, options: .regularExpression),
                  let url = URL(string: String(line[r])) else { return }
            DispatchQueue.main.async { self?.dashboardURL = url }
        }
        do { try p.run(); dashboard = p } catch { alert("Could not start the dashboard: \(error.localizedDescription)") }
    }

    @objc func checkNow() {
        guard let bin = forgeBinary() else { return }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: bin)
        p.arguments = ["agent", "run"]
        p.terminationHandler = { [weak self] _ in DispatchQueue.main.async { self?.refresh() } }
        try? p.run()
    }

    @objc func installAgent() {
        guard let bin = forgeBinary() else {
            alert("forge was not found. Copy it to ~/bin/forge (see the README).")
            return
        }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: bin)
        p.arguments = ["agent", "install"]
        p.terminationHandler = { [weak self] proc in
            DispatchQueue.main.async {
                if proc.terminationStatus != 0 { self?.alert("forge agent install failed; run it in Terminal to see why.") }
                self?.refresh()
            }
        }
        try? p.run()
    }
}

// `ForgeBar --summary FILE` prints the summary of an agent state file and
// exits; used by tests and CI.
let args = CommandLine.arguments
if args.count == 3 && args[1] == "--summary" {
    let s = summarize(stateData: FileManager.default.contents(atPath: args[2]))
    print("problems=\(s.problems.count) agentMissing=\(s.agentMissing) title=\"\(s.title)\" first=\(s.problems.first ?? "")")
    exit(0)
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory) // menu bar only, no Dock icon
app.run()
