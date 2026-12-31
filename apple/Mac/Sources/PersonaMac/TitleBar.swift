import AppKit
import LoomCore
import LoomUI
import PersonaMacKit

/// Places a page in the window under the transparent title bar: below the traffic lights when they lie over it, and with
/// the title bar's strip on top, so that a press on a control there never drags the window.
@MainActor
final class PageTop {
    /// The traffic lights end 62 pt from the window's left edge and 22 pt from its top; the highest title of a page is
    /// 14 pt into it. So a page that far left has to start at least this low, the way there included.
    private static let lightsWidth: CGFloat = 62
    private static let clearInset: CGFloat = 10

    private let strip = TitleBarStrip()
    private let backdrop = PageTopFill()
    private weak var page: NSView?
    private var target: CGFloat = 0
    private var fullScreenBar: NSTitlebarAccessoryViewController?

    /// Whether a control of the page is under a point of the window.
    var isControl: (NSPoint) -> Bool {
        get { strip.isControl }
        set { strip.isControl = newValue }
    }

    init() {
        strip.onInset = { [weak self] in self?.layOut() }
    }

    /// The strip stays the same from page to page, with the button in it.
    func place(_ view: NSView, in host: NSView) {
        host.subviews.forEach { $0.removeFromSuperview() }
        page = view
        backdrop.page = view
        let height = CGFloat(WindowChrome.titleBarHeight)
        view.autoresizingMask = [.width, .height]
        for each in [backdrop, strip] {
            each.frame = NSRect(x: 0, y: host.bounds.height - height, width: host.bounds.width, height: height)
            each.autoresizingMask = [.width, .minYMargin]
        }
        for each in [backdrop, view, strip] { host.addSubview(each) }
        layOut()
        (view as? LoomView)?.onUpdate = { [weak backdrop = self.backdrop] _ in backdrop?.refresh() }
        backdrop.refresh()
    }

    /// The button lies in the strip, beside the traffic lights, and not in the title bar: an accessory there, even a hidden
    /// one, keeps the window from getting narrower than the sidebar, which then never hides by itself. Only in full screen,
    /// where the title bar slides in over the page, does the button have to come with it. It joins once the window has
    /// `entered`: added while it is still entering, an accessory ends up where the traffic lights are.
    func place(_ button: SidebarButton, for chrome: WindowChrome, entered: Bool, in window: NSWindow) {
        button.isHidden = !chrome.showsSidebarButton || (chrome.fullScreen && !entered)
        if chrome.fullScreen && !button.isHidden {
            guard fullScreenBar == nil else { return }
            let bar = NSTitlebarAccessoryViewController()
            bar.view = NSView(frame: NSRect(x: 0, y: 0, width: 44, height: WindowChrome.titleBarHeight))
            bar.layoutAttribute = .leading
            button.setFrameOrigin(NSPoint(x: 8, y: 3))
            bar.view.addSubview(button)
            window.addTitlebarAccessoryViewController(bar)
            fullScreenBar = bar
        } else {
            fullScreenBar?.removeFromParent()
            fullScreenBar = nil
            button.setFrameOrigin(NSPoint(x: 75, y: 3))
            if button.superview !== strip { strip.addSubview(button) }
        }
    }

    /// Animated together with the sidebar. `pageMoved`: the page is already at the window's edge, as when the sidebar was
    /// dragged shut, so it clears the traffic lights at once and only the rest of the way is animated.
    func setInset(_ inset: CGFloat, animated: Bool, pageMoved: Bool = false) {
        target = inset
        guard animated else {
            NSAnimationContext.runAnimationGroup { context in
                context.duration = 0 // ends an animation still under way
                strip.animator().pageInset = inset
            }
            strip.pageInset = inset
            return
        }
        if pageMoved, inset > 0 { strip.pageInset = max(strip.pageInset, Self.clearInset) }
        strip.animator().pageInset = inset
    }

    private func layOut() {
        guard let page, let host = page.superview else { return }
        var top = strip.pageInset.rounded()
        if target > 0, host.convert(NSPoint.zero, to: nil).x < Self.lightsWidth { top = max(top, Self.clearInset) }
        page.frame = NSRect(x: 0, y: 0, width: host.bounds.width, height: max(0, host.bounds.height - top))
    }
}

/// The title bar's strip over the page. The system would drag the window from anywhere in it, a page's buttons included, as
/// it cannot tell what a Loom view draws; so the strip takes that over: a press on a control goes to the page, and any
/// other drags the window or, doubled, does what the system is set to.
private final class TitleBarStrip: NSView {
    var isControl: (NSPoint) -> Bool = { _ in false }
    var onInset: () -> Void = {}

    /// How far down the page starts, here because only a view's own property can be animated.
    @objc dynamic var pageInset: CGFloat = 0 {
        didSet { onInset() }
    }

    override class func defaultAnimation(forKey key: NSAnimatablePropertyKey) -> Any? {
        key == "pageInset" ? CABasicAnimation() : super.defaultAnimation(forKey: key)
    }

    override var mouseDownCanMoveWindow: Bool { false }

    override func hitTest(_ point: NSPoint) -> NSView? {
        guard let hit = super.hitTest(point), let superview else { return nil }
        return hit === self && isControl(superview.convert(point, to: nil)) ? nil : hit // else the button in the strip
    }

    override func mouseDown(with event: NSEvent) {
        guard let window, !window.styleMask.contains(.fullScreen) else { return }
        guard event.clickCount == 2 else { return window.performDrag(with: event) }
        switch TitleBarDoubleClick(setting: UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick")) {
        case .zoom: window.performZoom(nil)
        case .minimize: window.performMiniaturize(nil)
        case .nothing: break
        }
    }
}

/// The space above a page that starts below the title bar, in the colours the page has along its top edge.
private final class PageTopFill: NSView {
    weak var page: NSView?
    private var fills: [Fill] = []

    struct Fill: Equatable {
        var x: CGFloat
        var width: CGFloat
        var color: CGColor
    }

    func refresh() {
        let next = (page as? LoomView)?.topEdge() ?? []
        guard next != fills || next.isEmpty else { return }
        fills = next
        needsDisplay = true
    }

    override func draw(_ dirtyRect: NSRect) {
        guard page is LoomView, let context = NSGraphicsContext.current?.cgContext else {
            NSColor.windowBackgroundColor.setFill() // as CompatibilityGuideView
            bounds.fill()
            return
        }
        for fill in fills {
            context.setFillColor(fill.color)
            context.fill(CGRect(x: fill.x, y: 0, width: fill.width, height: bounds.height))
        }
    }
}

private extension LoomView {
    /// The backgrounds that reach the top edge, back to front. What scrolls there is content, not the page's own colour.
    func topEdge() -> [PageTopFill.Fill] {
        var fills: [PageTopFill.Fill] = []
        func add(_ color: CGColor?, _ frame: CGRect) {
            guard let color, color.alpha > 0 else { return }
            fills.append(.init(x: frame.minX, width: frame.width, color: color))
        }
        func visit(_ element: Element) {
            guard !element.style.hidden else { return }
            if !element.kind.isTransparent {
                let frame = rect(of: element)
                guard frame.minY < 1, frame.maxY >= 1 else { return }
                add(theme.colorOrNil(element.style.background), frame)
                guard !element.kind.isScroll else { return }
            }
            for child in element.children { visit(child) }
        }
        add(theme.colorOrNil(.token(backgroundToken)), bounds)
        visit(runtime.root)
        return fills
    }
}

/// "Show sidebar" beside the traffic lights: the counterpart of the button in the sidebar's own header.
final class SidebarButton: NSButton {
    private let onPress: () -> Void

    init(label: String, onPress: @escaping () -> Void) {
        self.onPress = onPress
        super.init(frame: NSRect(x: 0, y: 0, width: 28, height: 22))
        image = NSImage(systemSymbolName: "sidebar.left", accessibilityDescription: label)
        imagePosition = .imageOnly
        isBordered = false
        contentTintColor = .secondaryLabelColor
        toolTip = label
        setAccessibilityLabel(label)
        target = self
        action = #selector(press)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    override var mouseDownCanMoveWindow: Bool { false }

    @objc private func press() { onPress() }
}
