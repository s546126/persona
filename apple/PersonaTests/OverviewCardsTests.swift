import Foundation
import Testing
@testable import Persona
import PersonaExtensionWire
import PersonaWire

/// Overview's cards on the phone (docs/protocol/protocol.md "Navigation"): nothing until the user has phones follow the
/// arrangement made on the web, then the manager's order without the hidden ones.
@MainActor struct OverviewCardsTests {
    private static let repo = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    private static let path = "/api/v1/extensions/-/ui"
    private static let dashboard = "g_0123456789abcdef"

    private static func catalog(phone: Bool?, items: String) -> String {
        let overview = phone.map { #","overview":{"phone":\#($0),"items":\#(items)}"# } ?? ""
        return #"""
        {"ui":[{"extension":"ats","id":"queue-card","title":"ATS","placement":"overview_card","opens":"queue"},
               {"extension":"spaces","id":"attention","title":"Spaces","placement":"overview_card"},
               {"extension":"-pages","id":"\#(dashboard)","title":"Morning run","placement":"overview_card","opens":"pg_0123456789abcdef"}]\#(overview)}
        """#
    }

    private func cards(_ hub: FakeHub, features: Set<String> = ["extension_ui_slots"]) -> OverviewCards {
        OverviewCards(deps: .init(api: { hub.client }), source: { ExtensionSlots.Source(api: hub.client, features: features) })
    }

    @Test func theArrangementIsDrawnAsTheManagerResolvesIt() throws {
        struct Fixture: Decodable {
            struct Case: Decodable { var name: String; var cards: [String]; var items: [OverviewLayout.Item] }
            var cases: [Case]
        }
        let data = try Data(contentsOf: Self.repo.appending(path: "spec/fixtures/navigation/overview-arrangement.json"))
        let cases = try JSONDecoder().decode(Fixture.self, from: data).cases
        #expect(!cases.isEmpty)
        for c in cases {
            let places = try c.cards.map { key in
                let parts = key.split(separator: "/", maxSplits: 1).map(String.init)
                let json = #"{"extension":"\#(parts[0])","id":"\#(parts[1])","title":"\#(key)","placement":"overview_card"}"#
                return try JSON.decoder.decode(ExtensionUIPlace.self, from: Data(json.utf8))
            }
            let shown = OverviewLayout(phone: true, items: c.items).cards(in: places).map(\.scopedID)
            let expected = c.items.filter { $0.hidden != true }.compactMap { item in item.extension.map { "\($0)/\(item.id ?? "")" } }
            #expect(shown == expected, "\(c.name)")
        }
    }

    @Test func theTilesFollowTheSectionsAndTheCalendarStays() {
        #expect(OverviewLayout.tiles(nil) == [.computers, .tokens, .knowledge, .calendar], "no arrangement: the app's own")
        let layout = OverviewLayout(phone: true, items: [
            .init(section: "knowledge"), .init(section: "persona"), .init(section: "tokens", hidden: true), .init(section: "computers"),
        ])
        #expect(OverviewLayout.tiles(layout) == [.knowledge, .computers, .calendar])
    }

    @Test func cardsComeOnlyOncePhonesFollow() async throws {
        let hub = FakeHub()
        let items = #"[{"extension":"spaces","id":"attention"},{"section":"tokens","hidden":true},{"section":"computers"},{"extension":"ats","id":"queue-card","hidden":true},{"extension":"-pages","id":"\#(Self.dashboard)"}]"#
        let shown = cards(hub)

        hub.on("GET", Self.path, json: Self.catalog(phone: nil, items: items))
        await shown.reload()
        #expect(shown.layout == nil && shown.cards.isEmpty, "a hub from before it")
        let query = try #require(hub.sent("GET", Self.path).first?.query)
        #expect(query == ["placement": "overview_card", "pages_overview": "1", "overview": "1"])

        hub.on("GET", Self.path, json: Self.catalog(phone: false, items: items))
        await shown.reload()
        #expect(shown.layout == nil && shown.cards.isEmpty, "off until the user turns it on")

        hub.on("GET", Self.path, json: Self.catalog(phone: true, items: items))
        await shown.reload()
        #expect(shown.cards.map(\.scopedID) == ["spaces/attention", "-pages/\(Self.dashboard)"])
        #expect(OverviewLayout.tiles(shown.layout) == [.computers, .calendar])
        let model = try #require(shown.model(for: shown.cards[0]))
        #expect(model.context.size == "compact")

        hub.on("GET", Self.path) { _ in throw URLError(.notConnectedToInternet) }
        await shown.reload()
        #expect(shown.cards.count == 2 && shown.model(for: shown.cards[0]) === model, "a failed read keeps what is there")

        hub.on("GET", Self.path, json: Self.catalog(phone: false, items: items))
        await shown.reload()
        #expect(shown.layout == nil && shown.cards.isEmpty && shown.cardPages.isEmpty)
    }

    @Test func aHubWithoutSlotsIsNotAsked() async {
        let hub = FakeHub()
        let shown = cards(hub, features: ["extensions"])
        await shown.reload()
        #expect(hub.sent("GET", Self.path).isEmpty)
    }

    @Test func onlyAnOverviewChangeReadsItAgain() {
        #expect(OverviewLayout.changes(in: Data(#"{"type":"navigation","overview":[]}"#.utf8)))
        #expect(OverviewLayout.changes(in: Data(#"{"type":"navigation","overview_phone":true}"#.utf8)))
        #expect(!OverviewLayout.changes(in: Data(#"{"type":"navigation","tabs":["kb"]}"#.utf8)))
        #expect(!OverviewLayout.changes(in: Data("not json".utf8)))
    }

    @Test func aFailedRefreshKeepsTheViewAndSaysItIsOld() async throws {
        let hub = FakeHub()
        let draw = "/api/v1/extensions/ats/-/ui/queue-card"
        hub.on("POST", draw, json: #"{"view":{"title":"2 waiting","sections":[]}}"#)
        let card = ExtensionViewModel(plugin: "ats", ui: "queue-card", context: .here(size: "compact"), deps: .init(api: { hub.client }))
        await card.load()
        let updated = try #require(card.updatedAt)
        #expect(!card.updateFailed)

        hub.on("POST", draw) { _ in throw URLError(.notConnectedToInternet) }
        await card.refresh()
        #expect(card.view?.title == "2 waiting" && card.updateFailed && card.updatedAt == updated)

        hub.on("POST", draw, json: #"{"view":{"title":"1 waiting","sections":[]}}"#)
        await card.load()
        #expect(card.view?.title == "1 waiting" && !card.updateFailed)
    }
}
