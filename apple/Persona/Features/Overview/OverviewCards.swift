import Observation
import PersonaExtensionWire
import PersonaWire
import SwiftUI

/// The cards Overview draws once the user has phones follow the arrangement they made on the web ("Use this layout on my
/// phones"). With it off, and on a hub from before it, there is no layout and Overview is the app's own.
@MainActor @Observable final class OverviewCards {
    static let shared = OverviewCards(deps: .active(app: .shared), source: { ExtensionSlots.source(.shared) })

    private var loadedLayout: OverviewLayout?
    private var loadedCards: [ExtensionUIPlace] = []
    private var models: [String: ExtensionViewModel] = [:]
    private var loadedSource: ExtensionSlots.Source?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private let deps: ExtensionViewModel.Deps
    @ObservationIgnored private let source: () -> ExtensionSlots.Source

    init(deps: ExtensionViewModel.Deps, source: @escaping () -> ExtensionSlots.Source) {
        self.deps = deps
        self.source = source
    }

    /// Another hub's or assistant's arrangement is out of sight as soon as the one shown changes.
    private var isCurrent: Bool { loadedSource == source() }
    var layout: OverviewLayout? { isCurrent ? loadedLayout : nil }
    var cards: [ExtensionUIPlace] { isCurrent ? loadedCards : [] }
    var cardPages: [ExtensionViewModel] { cards.compactMap { models[$0.scopedID] } }

    func model(for card: ExtensionUIPlace) -> ExtensionViewModel? { isCurrent ? models[card.scopedID] : nil }

    /// The page a card opens.
    func route(for card: ExtensionUIPlace) -> ExtensionNavRoute? {
        guard let scope = loadedSource?.scope, let (ui, title) = ExtensionSlots.shared.opened(by: card) else { return nil }
        return ExtensionNavRoute(owner: card.owner, ui: ui, title: title, scope: scope)
    }

    /// Asks the hub again. A failed read keeps the arrangement and the cards already there.
    func reload() async {
        let requested = source()
        generation += 1
        let mine = generation
        if loadedSource != requested {
            apply(nil, cards: [])
            loadedSource = requested
        }
        guard requested.slots == true, let scope = requested.scope, let api = deps.api() else { return }
        guard let catalog = try? await api.manager(scope.manager).overviewCatalog(),
              mine == generation, requested == source(), !Task.isCancelled else { return }
        guard let layout = catalog.overview, layout.phone == true else { return apply(nil, cards: []) }
        let cards = layout.cards(in: catalog.ui)
        let pinned = deps.pinned(to: api)
        for card in cards where models[card.scopedID] == nil {
            models[card.scopedID] = ExtensionViewModel(plugin: card.owner, ui: card.id, context: .here(size: "compact"),
                                                       deps: pinned, manager: scope.manager)
        }
        apply(layout, cards: cards)
    }

    /// Pull to refresh: the arrangement, then what each card shows.
    func refresh() async {
        await reload()
        let pages = cardPages
        await withTaskGroup(of: Void.self) { group in
            for page in pages { group.addTask { await page.refresh() } }
        }
    }

    private func apply(_ layout: OverviewLayout?, cards: [ExtensionUIPlace]) {
        if loadedLayout != layout { loadedLayout = layout }
        if loadedCards != cards { loadedCards = cards }
        let kept = Set(cards.map(\.scopedID))
        if models.keys.contains(where: { !kept.contains($0) }) { models = models.filter { kept.contains($0.key) } }
    }
}

/// The tiles, two a row, each row as tall as its taller tile's content (no fixed minimum, so a short tile never leaves the
/// row blank below both). A last tile on its own takes the whole row.
struct OverviewTilesGrid: View {
    var overview: OverviewModel
    var cards: OverviewCards

    var body: some View {
        let tiles = OverviewLayout.tiles(cards.layout)
        VStack(spacing: Theme.Space.m) {
            ForEach(Array(stride(from: 0, to: tiles.count, by: 2)), id: \.self) { start in
                if start + 1 < tiles.count {
                    EqualColumns(spacing: Theme.Space.m) {
                        tile(tiles[start])
                        tile(tiles[start + 1])
                    }
                } else {
                    tile(tiles[start])
                }
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("overview.tiles")
    }

    @ViewBuilder private func tile(_ tile: OverviewTile) -> some View {
        switch tile {
        case .computers:
            OverviewComputersTile(
                snapshot: overview.computers,
                onOpenComputers: { overview.open(.computers) },
                onOpenMachine: { overview.open(.machine($0)) }
            )
        case .tokens:
            OverviewTokensTile(
                snapshot: overview.tokens,
                onOpenTokens: { overview.open(.tokens) }
            )
        case .knowledge:
            OverviewKnowledgeTile(
                snapshot: overview.knowledge,
                onOpenKnowledge: { overview.open(.knowledge) }
            )
        case .calendar:
            OverviewCalendarTile(
                snapshot: overview.calendarTile,
                onOpenCalendar: { overview.open(.calendar) }
            )
        }
    }
}

/// The extensions' cards and the kept dashboards, one under the other in the arrangement's order. An extension that says
/// it has nothing here draws nothing.
struct OverviewCardsSection: View {
    var cards: OverviewCards
    /// Where the cards' links open: the page's.
    @Binding var link: LinkTarget?
    var onOpen: (OverviewDestination) -> Void

    var body: some View {
        ForEach(cards.cards, id: \.scopedID) { card in
            if let page = cards.model(for: card), !page.unsupported {
                ExtensionCard(card: card, model: page, link: $link) {
                    if let route = cards.route(for: card) { onOpen(.extensionPage(route)) }
                }
                .card()
                .accessibilityIdentifier("overview.card.\(card.owner).\(card.id)")
            }
        }
    }
}

/// Reads the arrangement when Overview is shown, after the hub connects again, and when it is changed elsewhere. A child of
/// its own, so none of that draws the page again (docs/apple/performance.md P5).
struct OverviewCardsDriver: View {
    @Environment(AppModel.self) private var model
    @Environment(\.scenePhase) private var phase
    var cards: OverviewCards

    private struct Key: Hashable, Sendable {
        var source: ExtensionSlots.Source
        var revision: Int
        var hellos: Int
        var active: Bool
    }

    var body: some View {
        Color.clear
            .frame(width: Theme.Size.nonvisualProbe, height: Theme.Size.nonvisualProbe)
            .allowsHitTesting(false)
            .accessibilityHidden(true)
            .tabActiveTask(id: Key(source: ExtensionSlots.source(model), revision: model.overviewRevision,
                                   hellos: model.hubHellos, active: phase == .active)) {
                guard phase == .active else { return }
                await cards.reload()
            }
    }
}
