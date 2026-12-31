import Foundation
import PersonaExtensionWire

/// The built-in tiles, in the order the app draws them by itself. The raw values are the Overview sections they stand for
/// (`SECTIONS` in `web/src/lib/overview-cards.ts`); the arrangement has none for the calendar.
nonisolated enum OverviewTile: String, CaseIterable, Sendable {
    case computers, tokens, knowledge, calendar
}

/// Overview as the user arranged it (docs/protocol/protocol.md "Navigation"), resolved by the manager against the cards
/// there are now: every client draws `items` as they come, so none of them orders or shows cards by rules of its own.
nonisolated struct OverviewLayout: Decodable, Equatable, Sendable {
    /// A built-in section, or an extension's card (`extension` and `id`).
    struct Item: Decodable, Equatable, Sendable {
        var section: String?
        var `extension`: String?
        var id: String?
        var hidden: Bool?
    }

    /// Whether the user chose to have phones follow the arrangement. Until then the app keeps its own Overview.
    var phone: Bool?
    var items: [Item]?

    private var shown: [Item] { (items ?? []).filter { $0.hidden != true } }

    /// The tiles in the arrangement's order without the ones hidden there; the calendar, which it does not have, stays
    /// last. No arrangement to follow: all of them.
    static func tiles(_ layout: OverviewLayout?) -> [OverviewTile] {
        guard let layout else { return OverviewTile.allCases }
        return layout.shown.compactMap { $0.section.flatMap(OverviewTile.init(rawValue:)) }.filter { $0 != .calendar } + [.calendar]
    }

    /// The cards of `places` to draw, in order.
    func cards(in places: [ExtensionUIPlace]) -> [ExtensionUIPlace] {
        let byID = Dictionary(places.map { ($0.scopedID, $0) }) { first, _ in first }
        return shown.compactMap { item in
            guard let owner = item.extension, let id = item.id else { return nil }
            return byID[owner + "/" + id]
        }
    }

    /// Whether a `navigation` event changes how Overview is arranged, or whether phones follow it.
    static func changes(in event: Data) -> Bool {
        struct Event: Decodable {
            enum CodingKeys: String, CodingKey { case overview, phone = "overview_phone" }
            let changed: Bool
            init(from decoder: Decoder) throws {
                let keys = try decoder.container(keyedBy: CodingKeys.self)
                changed = keys.contains(.overview) || keys.contains(.phone)
            }
        }
        return (try? JSONDecoder().decode(Event.self, from: event))?.changed == true
    }
}

/// The cards Overview may draw, the kept dashboards among them, and the arrangement. A hub from before it sends no
/// `overview`.
nonisolated struct OverviewCatalog: Decodable, Sendable {
    let ui: [ExtensionUIPlace]
    let overview: OverviewLayout?
}

extension APIClient {
    @concurrent func overviewCatalog() async throws -> OverviewCatalog {
        let query = ["placement": "overview_card", "pages_overview": "1", "overview": "1"]
        let data = try await request("GET", extensionPath("/-/ui"), query: query, extraHeaders: extensionUIHeaders)
        return try JSON.decoder.decode(OverviewCatalog.self, from: data)
    }
}
