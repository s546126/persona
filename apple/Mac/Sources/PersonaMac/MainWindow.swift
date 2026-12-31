import AppKit
import LoomCore
import LoomUI
import PersonaMacKit
import PersonaMacLoom
import PersonaWire

/// The main window: the sidebar screen on the left, the current route's screen in the middle and, beside a session,
/// the side panel screen on the right (⌘B; docs/web/web.md "Side panels").
@MainActor
final class MainWindow: NSObject, NSWindowDelegate {
    private unowned let controller: AppController
    private let window: NSWindow
    private let split = NSSplitViewController()
    private let sidebarItem: NSSplitViewItem
    private let detail = NSViewController()
    private let panelItem: NSSplitViewItem
    private var panel: HostedScreen?
    private var panelSession: String?
    /// Whether the user wants the side panel beside sessions; ⌘B and × change it, other pages keep it.
    private var panelWanted = false
    private var sidebar: HostedScreen?
    private var conversationFingerprint: Int?
    private var sidebarClock: Task<Void, Never>?
    private let pageTop = PageTop()
    private var sidebarButton: SidebarButton?
    private var sidebarHiddenObservation: NSKeyValueObservation?
    private var chrome: WindowChrome?
    private var fullScreen = false // from the start of the way in to the start of the way out
    private var enteredFullScreen = false
    private var current: HostedScreen?
    private var web: WebPane?
    private var compatibilityGuideView: CompatibilityGuideView?
    private var activeCompatibilityGuide: HubCompatibilityGuide?
    private(set) var currentRoute: AppRoute = .persona
    private var appearanceObservation: NSKeyValueObservation?
    private var overlayMonitor: Any?
    private var promptTarget: PromptTarget?
    private var promptTargetRevision = 0

    private struct PromptTarget: Equatable {
        let machine: String
        let session: String
        let manager: String?
    }

    static func makeWindow() -> NSWindow {
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1280, height: 800),
                              styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                              backing: .buffered, defer: false)
        window.title = "Persona"
        // Every screen draws its own header up to the window's top edge: the system's bar would cover it.
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.setFrameAutosaveName("PersonaMain")
        window.isReleasedWhenClosed = false
        window.center()
        return window
    }

    init(controller: AppController, window: NSWindow) {
        self.controller = controller
        self.window = window
        let side = NSViewController()
        // The web sidebar is 284 pt wide (web/src/views/Sidebar.tsx); the window may narrow or widen it a little.
        side.view = NSView(frame: NSRect(x: 0, y: 0, width: 284, height: 720))
        sidebarItem = NSSplitViewItem(sidebarWithViewController: side)
        sidebarItem.minimumThickness = 240
        sidebarItem.maximumThickness = 320
        let screenHost = ScreenHostView(frame: NSRect(x: 0, y: 0, width: 996, height: 800))
        detail.view = screenHost
        // The web panel is a 544 pt column beside the page, which keeps at least 440 pt (web/src/views/SidePanel.tsx).
        let side2 = NSViewController()
        side2.view = NSView(frame: NSRect(x: 0, y: 0, width: 550, height: 800))
        panelItem = NSSplitViewItem(viewController: side2)
        panelItem.minimumThickness = 320
        panelItem.canCollapse = true
        panelItem.isCollapsed = true
        super.init()
        screenHost.onSubmitKey = { [weak self] in self?.current?.view.handleTaking("submitKey") ?? false }
        split.addSplitViewItem(sidebarItem)
        let page = NSSplitViewItem(viewController: detail)
        page.minimumThickness = 440
        split.addSplitViewItem(page)
        split.addSplitViewItem(panelItem)
        window.contentViewController = split
        window.delegate = self
        if let screen = HostedScreen.make("sidebar", controller: controller) {
            sidebar = screen
            screen.set("directionMarkVisible", .bool(controller.directionMarkVisible))
            embed(screen.view, in: side.view)
            screen.view.onEmit = { [weak self] name, args in
                if name == "showCompatibility" {
                    self?.controller.openCompatibilityGuide()
                    return
                }
                if name == "toggleSidebar" { self?.toggleSidebar(); return }
                guard let target = args.first?.asString else { return }
                if name == "navigate" { self?.controller.navigate(routeName: target) }
                if name == "openPath" { self?.controller.open(path: target) }
            }
        }
        pageTop.isControl = { [weak self] in self?.isControl(at: $0) ?? false }
        sidebarButton = SidebarButton(label: controller.l10n("Sidebar.Show")) { [weak self] in self?.toggleSidebar() }
        // Hidden or shown by none of the calls below, which tell the chrome first: the user dragged the divider, or the window.
        sidebarHiddenObservation = sidebarItem.observe(\.isCollapsed) { [weak self] _, _ in
            MainActor.assumeIsolated { self?.sidebarMoved() }
        }
        updateChrome()
        watchSidebarOverlay()
        appearanceObservation = NSApp.observe(\.effectiveAppearance) { [weak self] _, _ in
            Task { @MainActor in
                self?.sidebar?.followAppearance()
                self?.current?.followAppearance()
                self?.panel?.followAppearance()
                self?.compatibilityGuideView?.needsDisplay = true
            }
        }
    }

    /// Closes the sidebar's usage popover on a click anywhere else in the window.
    private func watchSidebarOverlay() {
        overlayMonitor = NSEvent.addLocalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] event in
            MainActor.assumeIsolated {
                guard let self, let view = self.sidebar?.view, event.window === self.window else { return }
                let inSidebar = view.bounds.contains(view.convert(event.locationInWindow, from: nil))
                if SidebarOverlay.closes(open: view.runtime.value(of: "usageOpen")?.isTruthy == true, clickInSidebar: inSidebar) {
                    self.sidebar?.set("usageOpen", .bool(false))
                }
            }
            return event
        }
    }

    private func embed(_ view: NSView, in host: NSView) {
        host.subviews.forEach { $0.removeFromSuperview() }
        view.frame = host.bounds
        view.autoresizingMask = [.width, .height]
        host.addSubview(view)
    }

    var isVisible: Bool { window.isVisible }

    func show() {
        if controller.account == nil || currentRoute.name == "setup" {
            if current == nil { showSetup() }
        } else if let issue = controller.incompatibility, currentRoute.name != "settings" {
            showCompatibilityGuide(controller.compatibilityGuide(for: issue), checking: controller.isCheckingCompatibility, force: true)
        } else if current == nil && web == nil {
            show(route: currentRoute)
        }
        Self.show(window)
    }

    func releaseHiddenScreen() {
        guard current != nil || web != nil || compatibilityGuideView != nil else { return }
        controller.unwatchSession()
        dropWeb()
        current = nil
        compatibilityGuideView = nil
        promptTarget = nil
        detail.view.subviews.forEach { $0.removeFromSuperview() }
    }

    static func show(_ window: NSWindow) {
        NSApp.setActivationPolicy(.regular)
        window.makeKeyAndOrderFront(nil)
        NSApp.activate()
    }

    func showSetup(link: String = "") {
        updateChrome(sidebarHidden: true)
        sidebarItem.isCollapsed = true
        panelItem.isCollapsed = true
        dropWeb()
        activeCompatibilityGuide = nil
        compatibilityGuideView = nil
        updateSidebarVisibility()
        guard let screen = HostedScreen.make("setup", controller: controller, state: link.isEmpty ? [:] : ["link": .string(link)]) else { return }
        replace(with: screen)
        currentRoute = AppRoute(name: "setup", path: "/")
        updateChrome()
    }

    func showCompatibilityGuide(_ guide: HubCompatibilityGuide, checking: Bool, force: Bool = false) {
        activeCompatibilityGuide = guide
        if !force && (currentRoute.name == "setup" || currentRoute.name == "settings") {
            return
        }
        updateChrome(sidebarHidden: false)
        sidebarItem.isCollapsed = false
        updateSidebarVisibility()
        controller.unwatchSession()
        dropWeb()
        current = nil
        promptTarget = nil
        let view = compatibilityGuideView ?? makeCompatibilityGuideView()
        view.update(guide: guide, checking: checking) { [weak self] key, args in
            self?.controller.l10n(key, args: args) ?? key
        }
        if view.superview !== detail.view {
            pageTop.place(view, in: detail.view)
        }
        compatibilityGuideView = view
    }

    func hideCompatibilityGuide() {
        let wasShowing = compatibilityGuideView != nil
        activeCompatibilityGuide = nil
        compatibilityGuideView = nil
        if wasShowing, controller.account != nil, currentRoute.name != "setup" {
            show(route: currentRoute)
        }
    }

    private func makeCompatibilityGuideView() -> CompatibilityGuideView {
        let view = CompatibilityGuideView(frame: detail.view.bounds)
        view.onPrimaryAction = { [weak self] in self?.controller.openCompatibilityPrimaryAction() }
        view.onCheckAgain = { [weak self] in self?.controller.retryConnection() }
        view.onSignOut = { [weak self] in self?.confirmCompatibilitySignOut() }
        return view
    }

    private func confirmCompatibilitySignOut() {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = controller.l10n("Settings.SignOutTitle")
        alert.informativeText = controller.l10n("Settings.SignOutBody")
        alert.addButton(withTitle: controller.l10n("Settings.SignOut"))
        alert.addButton(withTitle: controller.l10n("Common.Cancel"))
        alert.beginSheetModal(for: window) { [weak self] response in
            guard response == .alertFirstButtonReturn else { return }
            Task { @MainActor in await self?.controller.signOut() }
        }
    }

    func show(route: AppRoute) {
        updateChrome(sidebarHidden: false)
        sidebarItem.isCollapsed = false
        if let issue = controller.incompatibility, route.name != "settings" {
            currentRoute = route
            let sidebarName = AppController.paths.keys.contains(route.name) ? route.name : (route.name == "session" ? "agent-list" : route.name)
            sidebar?.set("current", .string(sidebarName))
            showCompatibilityGuide(controller.compatibilityGuide(for: issue), checking: controller.isCheckingCompatibility, force: true)
            return
        }
        compatibilityGuideView = nil
        var state = ["params": HostedScreen.params(route.params)]
        if route.name == "persona", let id = route.params["sid"], let chat = controller.sidebarConversation(id) {
            state["requestedChat"] = chat
        }
        if route.name == "session" { state["terminalPlacement"] = .string(controller.sessionTerminalPlacement.rawValue) }
        if route.name == "inbox" { state["layout"] = controller.secondaryPlacementValue(in: .inboxList) }
        if route.name == "agent-list" { state["layout"] = controller.secondaryPlacementValue(in: .agentDirectory) }
        if route.name == "routines" || route.name == "home" { state["timeZone"] = .string(TimeZone.current.identifier) }
        if route.name == "settings" {
            state["placements"] = controller.placementEditorValue()
            state["secondaryLayout"] = controller.secondaryEditorValue()
            state["savedPromptLayout"] = controller.savedPromptEditorValue()
            state["recommendation"] = controller.recommendationEditorValue()
            state["timelineLayout"] = controller.timelineEditorValue()
        }
        guard let screen = HostedScreen.make(route.name, controller: controller, state: state) else {
            controller.openWebPage(path: route.path)
            return
        }
        replace(with: screen)
        currentRoute = route
        let sidebarName = AppController.paths.keys.contains(route.name) ? route.name : (route.name == "session" ? "agent-list" : route.name)
        sidebar?.set("current", .string(sidebarName))
        sidebar?.set("currentChat", .string(route.name == "persona" ? route.params["sid"] ?? "" : ""))
        controller.updateConversationSidebar()
        updateSidebarVisibility()
        updatePanel()
        screen.view.onEmit = { [weak self] name, args in
            if name == "open", args.count >= 2, let mid = args[0].asString, let sid = args[1].asString {
                self?.controller.open(path: AppRoute.sessionPath(machineID: mid, sessionID: sid))
            }
        }
    }

    /// Show a hub web page in the detail area, in place of the native screen. False when it cannot be shown here (no
    /// pairing, a hub the app is too old for, an unusable path): the caller opens the browser instead.
    func showWeb(route: AppRoute, path: String) -> Bool {
        guard let account = controller.account, controller.incompatibility == nil else { return false }
        let pane = web ?? WebPane(account: account, controller: controller)
        guard pane.load(path: path) else {
            if web == nil { pane.shutdown() }
            return false
        }
        controller.unwatchSession()
        current = nil
        promptTarget = nil
        compatibilityGuideView = nil
        updateChrome(sidebarHidden: false)
        sidebarItem.isCollapsed = false
        if pane.superview !== detail.view { pageTop.place(pane, in: detail.view) }
        web = pane
        currentRoute = route
        sidebar?.set("current", .string(route.name))
        sidebar?.set("currentChat", .string(""))
        controller.updateConversationSidebar()
        updateSidebarVisibility()
        updatePanel()
        Self.show(window)
        return true
    }

    /// The hub path the web pane shows now, nil when a native screen is showing.
    var currentWebPath: String? { web?.currentPath ?? (web == nil ? nil : currentRoute.path) }

    private func dropWeb() {
        web?.shutdown()
        web = nil
    }

    private func replace(with screen: HostedScreen) {
        controller.unwatchSession() // the screen that watched a session is going; the new one watches its own
        dropWeb()
        promptTarget = nil
        current = screen
        pageTop.place(screen.view, in: detail.view)
        screen.appear()
    }

    func deliver(type: String, event: Value) { current?.deliver(type: type, event: event) }

    func sessionTerminalChanged(_ placement: String) {
        guard current?.name == "session" else { return }
        current?.set("terminalPlacement", .string(placement))
    }

    func placementEditorChanged(_ editor: Value) {
        guard current?.name == "settings" else { return }
        current?.set("placements", editor)
    }

    func recommendationChanged() {
        guard current?.name == "settings" else { return }
        current?.set("recommendation", controller.recommendationEditorValue())
    }

    func timelineLayoutChanged() {
        guard current?.name == "settings" else { return }
        current?.set("timelineLayout", controller.timelineEditorValue())
    }

    func secondaryLayoutChanged() {
        let mark = Value.bool(controller.directionMarkVisible)
        if sidebar?.view.runtime.value(of: "directionMarkVisible") != mark {
            sidebar?.set("directionMarkVisible", mark)
        }
        guard let current else { return }
        switch current.name {
        case "inbox": current.set("layout", controller.secondaryPlacementValue(in: .inboxList))
        case "agent-list": current.set("layout", controller.secondaryPlacementValue(in: .agentDirectory))
        case "settings": current.set("secondaryLayout", controller.secondaryEditorValue())
        default: break
        }
    }

    func selectPromptConversation(machine: String, session: String, manager: String?, from libraries: HostLibraries) {
        guard let current, current.uses(libraries), current.name == "persona" || current.name == "session" else { return }
        let target = PromptTarget(machine: machine, session: session, manager: manager)
        guard !machine.isEmpty, !session.isEmpty, target != promptTarget else { return }
        promptTarget = target
        promptTargetRevision += 1
        if current.name == "persona" { controller.selectPromptAssistant(manager) }
        savedPromptLayoutChanged()
    }

    func savedPromptLayoutChanged() {
        guard let current else { return }
        if current.name == "settings" {
            current.set("savedPromptLayout", controller.savedPromptEditorValue())
        } else if current.name == "persona" || current.name == "session" {
            current.set("savedPromptChoices", .list(savedPromptChoices()))
        }
    }

    private func savedPromptChoices() -> [Value] {
        let layout = controller.savedPrompts
        guard let target = promptTarget, let manager = layout.manager,
              manager == controller.promptManager(for: target.manager) else { return [] }
        let projection = layout.placements.projection
        let pinned = SavedPromptPlacement.pinned(in: projection, library: layout.prompts)
        let more = layout.prompts.filter { SavedPromptPlacement.visibility($0.id, in: projection) == .more }
        return (pinned + more).map { prompt in
            .record([
                "id": .string(prompt.id), "name": .string(prompt.name),
                "machine": .string(target.machine), "session": .string(target.session),
                "generation": .int(layout.generation), "targetRevision": .int(promptTargetRevision),
                "pinned": .bool(SavedPromptPlacement.visibility(prompt.id, in: projection) == .pinned)
            ])
        }
    }

    func savedPromptDraft(_ choice: Value, from libraries: HostLibraries) -> Value {
        let layout = controller.savedPrompts
        guard current?.uses(libraries) == true, let target = promptTarget, let manager = layout.manager,
              manager == controller.promptManager(for: target.manager), case .record(let row) = choice,
              row["machine"]?.asString == target.machine, row["session"]?.asString == target.session,
              row["targetRevision"]?.asInt == promptTargetRevision,
              let id = row["id"]?.asString, let generation = row["generation"]?.asInt,
              let text = layout.draftText(id, generation: generation, pinned: row["pinned"]?.isTruthy == true) else { return .null }
        return .string(text)
    }

    func openTerminalMenu(path: String) {
        guard controller.shellPlacements.allowsMacTerminalMoreMenu,
              let view = current?.view, let button = view.element(id: "session-more") else { return }
        let menu = NSMenu()
        let item = menu.addItem(withTitle: controller.l10n("Session.Terminal"), action: #selector(openTerminal(_:)), keyEquivalent: "")
        item.target = self
        item.representedObject = path
        let anchor = view.rect(of: button)
        menu.popUp(positioning: nil, at: NSPoint(x: anchor.minX, y: anchor.maxY), in: view)
    }

    @objc private func openTerminal(_ item: NSMenuItem) {
        if controller.shellPlacements.allowsMacTerminalMoreMenu, let path = item.representedObject as? String { controller.open(path: path) }
    }

    func linkChanged(_ name: String) { sidebar?.set("link", .string(name)) }

    func needsYouChanged(_ n: Int) { sidebar?.set("needsYou", .int(n)) }

    func sidebarCountsChanged(_ counts: SidebarCounts) {
        sidebar?.set("inboxCount", .int(counts.inbox))
        sidebar?.set("todosCount", .int(counts.todos))
        sidebar?.set("machinesHint", .string(counts.machinesHint))
        sidebar?.set("quotaName", .string(counts.quotaName))
        sidebar?.set("quotaLeft", .int(counts.quotaLeft))
        sidebar?.set("quotaProvider", .string(counts.quotaProvider))
    }

    func sidebarVisibilityChanged(omitted: [String], enabled: [String]) {
        sidebar?.set("sidebarOmitted", .list(omitted.map(Value.string)))
        sidebar?.set("sidebarEnabled", .list(enabled.map(Value.string)))
    }

    func conversationsChanged(_ projection: ConversationSidebar.Projection) {
        guard projection.fingerprint != conversationFingerprint else { return }
        conversationFingerprint = projection.fingerprint
        updateSidebarNow()
        sidebar?.set("conversations", projection.value)
    }

    private func updateSidebarNow() { sidebar?.set("now", .int(Int(Date().timeIntervalSince1970))) }

    /// The sidebar's relative times age even while no conversation changes, so its clock ticks once a minute, only while shown.
    private func setSidebarVisible(_ visible: Bool) {
        sidebar?.set("sidebarVisible", .bool(visible))
        guard visible else {
            sidebarClock?.cancel()
            sidebarClock = nil
            return
        }
        guard sidebarClock == nil else { return }
        sidebarClock = Task { [weak self] in
            while !Task.isCancelled, self != nil {
                self?.updateSidebarNow()
                try? await Task.sleep(for: .seconds(60), tolerance: .seconds(10))
            }
        }
    }

    func resetConversationSidebar() { sidebar?.set("openWork", .list([])) }

    func reload() {
        if let web { web.reload() } else { current?.appear() }
    }

    func focusSearch() { _ = current?.view.handle("search") }

    func toggleSidebar() {
        let collapsed = !sidebarItem.isCollapsed
        NSAnimationContext.runAnimationGroup { _ in
            updateChrome(sidebarHidden: collapsed, animated: true)
            sidebarItem.animator().isCollapsed = collapsed
        }
        setSidebarVisible(window.occlusionState.contains(.visible) && !collapsed)
    }

    /// ⌘B: show or hide the side panel beside a session; elsewhere there is no panel to show.
    func togglePanel() {
        guard currentRoute.panelSession != nil else { NSSound.beep(); return }
        panelWanted.toggle()
        updatePanel()
    }

    /// The panel follows the session page: shown beside it when wanted, rebuilt for another session, hidden elsewhere.
    private func updatePanel() {
        guard panelWanted, let target = currentRoute.panelSession else {
            panelItem.isCollapsed = true
            return
        }
        let key = target.machine + "\u{0}" + target.session
        if panel == nil || panelSession != key,
           let screen = HostedScreen.make("panel", controller: controller,
                                          state: ["params": HostedScreen.params(["mid": target.machine, "sid": target.session])]) {
            panel = screen
            panelSession = key
            embed(screen.view, in: panelItem.viewController.view)
            screen.view.onEmit = { [weak self] name, _ in
                if name == "closePanel" { self?.panelWanted = false; self?.updatePanel() }
            }
            screen.appear()
        }
        panelItem.isCollapsed = false
    }

    func windowDidChangeOcclusionState(_ notification: Notification) { updateSidebarVisibility() }

    private func updateSidebarVisibility() {
        updateChrome()
        setSidebarVisible(window.occlusionState.contains(.visible) && !sidebarItem.isCollapsed)
    }

    // Closing keeps Persona in the menu bar when the user asked for it, releasing the hidden screen to reclaim memory.
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if controller.settings.closeToMenuBar {
            releaseHiddenScreen()
            window.orderOut(nil)
            NSApp.setActivationPolicy(.accessory)
            return false
        }
        return true
    }

    /// While a window too narrow for the sidebar is resized, the system shows the sidebar and hides it again at every step.
    /// So a hidden one counts at once, for the page to clear the traffic lights, and a shown one only if it still is on the
    /// main thread's next turn, which comes during a drag as well.
    private func sidebarMoved() {
        guard !sidebarItem.isCollapsed else { return updateChrome(animated: true, pageMoved: true) }
        RunLoop.main.perform(inModes: [.common]) { [weak self] in
            MainActor.assumeIsolated {
                guard let self, !self.sidebarItem.isCollapsed else { return }
                self.updateChrome(animated: true)
            }
        }
    }

    private func updateChrome(sidebarHidden: Bool? = nil, animated: Bool = false, pageMoved: Bool = false) {
        let next = WindowChrome(sidebarHidden: sidebarHidden ?? sidebarItem.isCollapsed, fullScreen: fullScreen,
                                pairing: currentRoute.name == "setup")
        guard next != chrome else { return }
        chrome = next
        pageTop.setInset(CGFloat(next.pageInset), animated: animated, pageMoved: pageMoved)
        placeSidebarButton()
        sidebar?.set("chromeInset", .int(next.sidebarInset))
    }

    private func placeSidebarButton() {
        guard let sidebarButton, let chrome else { return }
        pageTop.place(sidebarButton, for: chrome, entered: enteredFullScreen, in: window)
    }

    /// Whether the page has a control at a point of the window: one Loom draws, or a native field it holds.
    private func isControl(at point: NSPoint) -> Bool {
        guard let view = current?.view, let superview = view.superview, view.window != nil else { return false }
        if view.interactiveElement(at: view.convert(point, from: nil)) != nil { return true }
        let hit = view.hitTest(superview.convert(point, from: nil))
        return hit is NSControl || hit is NSTextView
    }

    func windowWillEnterFullScreen(_ notification: Notification) { setFullScreen(true) }
    func windowDidEnterFullScreen(_ notification: Notification) { setFullScreen(true, entered: true) }
    func windowDidFailToEnterFullScreen(_ window: NSWindow) { setFullScreen(false) }
    func windowWillExitFullScreen(_ notification: Notification) { setFullScreen(false) }
    func windowDidFailToExitFullScreen(_ window: NSWindow) { setFullScreen(true, entered: true) }

    private func setFullScreen(_ on: Bool, entered: Bool = false) {
        fullScreen = on
        enteredFullScreen = entered
        updateChrome()
        placeSidebarButton() // `entered` alone changes nothing else
    }
}
