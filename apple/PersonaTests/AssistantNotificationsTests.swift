import Foundation
import Testing
@testable import Persona
import PersonaWire

@MainActor
struct AssistantNotificationsTests {
    private let listPath = "/api/v1/assistant/notifications"

    private func localized(_ resource: LocalizedStringResource, language: String) -> String {
        var copy = resource
        copy.locale = Locale(identifier: language)
        return String(localized: copy)
    }

    @Test func decodesNotificationsResponseAndIgnoresMalformedSiblings() throws {
        let json = #"""
        {
          "notifications": [
            {
              "id": "ntf_held_1",
              "kind": "notify_user",
              "source": "notify_user",
              "title": "Build completed",
              "body": "All checks finished without needing approval.",
              "at": "2026-12-03T08:15:00Z",
              "machine_id": "mac-1",
              "session_id": "conv-build",
              "conversation_title": "Release Watch",
              "held": true,
              "held_reason": "decision_gate_not_owner_action",
              "ack": { "state": "unhandled" }
            },
            {
              "id": "run:r42",
              "kind": "routine_push",
              "source": "schedule_run",
              "title": "Morning brief",
              "body": "Three updates ready.",
              "at": "2026-12-03T09:00:00Z",
              "machine_id": "mac-1",
              "session_id": "conv-brief",
              "task_id": "task-brief",
              "task_title": "Morning Brief",
              "run_id": "r42",
              "run_status": "ok",
              "held": false,
              "ack": { "state": "handled", "at": "2026-12-03T09:05:00Z" }
            },
            { "not_a_valid_record": 123 }
          ]
        }
        """#
        let decoded = try JSON.decoder.decode(AssistantNotificationsResponse.self, from: Data(json.utf8))
        #expect(decoded.notifications.count == 2)

        let entries = AssistantNotificationsLogic.entries(from: decoded.notifications, defaultMachineID: "fallback-mac")
        #expect(entries.map(\.id) == ["run:r42", "ntf_held_1"])

        let routine = entries[0]
        #expect(routine.isRoutine)
        #expect(routine.isHandled)
        #expect(routine.heldReason == nil)
        #expect(routine.sourceLabel == "Morning Brief")
        #expect(routine.destination == .conversation(machineID: "mac-1", sessionID: "conv-brief"))

        let held = entries[1]
        #expect(!held.isRoutine)
        #expect(!held.isHandled)
        #expect(held.title == "Build completed")
        #expect(held.summary == "All checks finished without needing approval.")
        #expect(held.sourceLabel == "Release Watch")
        #expect(held.heldReason == .notOwnerAction)
        #expect(held.destination == .conversation(machineID: "mac-1", sessionID: "conv-build"))
    }

    @Test func mapsAllKnownHeldReasonsUnknownFallbackAndNonHeld() {
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "decision_gate_not_owner_action") == .notOwnerAction)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "decision_gate_quote_unverified") == .quoteUnverified)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "decision_gate_quote_used") == .quoteUsed)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "ln_p1_held") == .briefing)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "ln_p2_silent") == .silent)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "ln_dedup_12h") == .dedup12h)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "attn_fragment_batch") == .fragmentBatch)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "attn_immersive_held") == .immersive)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "attn_quiet_held") == .quiet)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "attn_deep_deferred") == .deepDeferred)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "future_unknown_code") == .generic)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: "") == .generic)
        #expect(AssistantNotificationHeldReason.resolve(held: true, reason: nil) == .generic)
        #expect(AssistantNotificationHeldReason.resolve(held: false, reason: "decision_gate_not_owner_action") == nil)
    }

    @Test(arguments: ["en", "zh-Hans", "ja"])
    func heldReasonCopyIsLocalizedAndFreeOfInternalJargon(language: String) throws {
        let forbidden = try NSRegularExpression(
            pattern: #"\b(decision[_ ]?gate|held_reason|owner_quote|ln_p[0-9]|attn_|P[012])\b"#,
            options: [.caseInsensitive]
        )
        var rendered: [AssistantNotificationHeldReason: String] = [:]
        for reason in AssistantNotificationHeldReason.allCases {
            let text = localized(reason.localizedResource, language: language)
            #expect(!text.isEmpty, "\(language) \(reason) was empty")
            #expect(!text.contains("[Notifications]"), "\(language) \(reason) missed catalog translation: \(text)")
            let ns = text as NSString
            let hit = forbidden.firstMatch(in: text, range: NSRange(location: 0, length: ns.length))
            #expect(hit == nil, "\(language) \(reason) contains internal jargon: \(text)")
            rendered[reason] = text
        }
        // Generic fallback and decision gate reasons must be distinct and concise.
        #expect(rendered[.notOwnerAction] != rendered[.generic])
        #expect(rendered[.quoteUnverified] != rendered[.generic])
        #expect(rendered[.quoteUsed] != rendered[.generic])
        #expect(rendered[.quoteUnverified] != rendered[.quoteUsed])
        if language == "zh-Hans" {
            #expect(rendered[.generic] == "没响铃") // i18n-ignore: verifying zh-Hans catalog copy
        }
    }

    @Test func decodesAssistantNotificationsWebSocketEventAndRefreshesStore() async throws {
        let raw = Data(#"{"type":"assistant_notifications","manager":"mgr-a"}"#.utf8)
        let event = ServerEvent.decode(raw)
        guard case .assistantNotifications(let manager) = event else {
            Issue.record("expected .assistantNotifications, got \(String(describing: event))")
            return
        }
        #expect(manager == "mgr-a")

        let hub = FakeHub()
        var version = 0
        hub.on("GET", listPath) { _ in
            version += 1
            if version == 1 {
                return Data(#"""
                {"notifications":[{"id":"ntf_1","kind":"notify_user","title":"First","at":"2026-12-03T08:00:00Z","held":true,"held_reason":"decision_gate_not_owner_action","ack":{"state":"unhandled"}}]}
                """#.utf8)
            }
            return Data(#"""
            {"notifications":[
              {"id":"ntf_2","kind":"notify_user","title":"Second","at":"2026-12-03T09:00:00Z","held":true,"held_reason":"decision_gate_quote_unverified","ack":{"state":"unhandled"}},
              {"id":"ntf_1","kind":"notify_user","title":"First","at":"2026-12-03T08:00:00Z","held":true,"held_reason":"decision_gate_not_owner_action","ack":{"state":"unhandled"}}
            ]}
            """#.utf8)
        }
        let store = AssistantNotificationsStore(deps: .init(api: { hub.client }, report: { _ in }, toast: { _ in }, open: { _ in }))
        store.configure(group: "g1", manager: "mgr-a", defaultManager: "mgr-a")
        await store.load()
        #expect(store.unhandledCount == 1)
        #expect(store.entries.map(\.id) == ["ntf_1"])

        // Unrelated manager event must not trigger a reload.
        await store.invalidateAndWait(manager: "mgr-other")
        #expect(hub.sent("GET", listPath).count == 1)

        // Matching manager event reloads live without losing existing items mid-flight.
        await store.invalidateAndWait(manager: "mgr-a")
        #expect(hub.sent("GET", listPath).count == 2)
        #expect(store.unhandledCount == 2)
        #expect(store.entries.map(\.id) == ["ntf_2", "ntf_1"])
    }

    @Test func ackUpdatesStateEscapesRunIDAndRollsBackOnFailure() async throws {
        let hub = FakeHub()
        hub.on("GET", listPath, json: #"""
        {"notifications":[
          {"id":"run:r7","kind":"routine_push","title":"Nightly scan","at":"2026-12-03T08:00:00Z","held":true,"held_reason":"ln_p1_held","ack":{"state":"unhandled"}}
        ]}
        """#)
        hub.on("POST", "/api/v1/assistant/notifications/run%3Ar7/ack") { req in
            let body = try JSONSerialization.jsonObject(with: try #require(req.body)) as? [String: Any]
            let state = body?["state"] as? String ?? "handled"
            return Data(#"""
            {"notification":{"id":"run:r7","kind":"routine_push","title":"Nightly scan","at":"2026-12-03T08:00:00Z","held":true,"held_reason":"ln_p1_held","ack":{"state":"\#(state)"}}}
            """#.utf8)
        }

        var toasts: [Toast] = []
        let store = AssistantNotificationsStore(deps: .init(api: { hub.client }, report: { _ in }, toast: { toasts.append($0) }, open: { _ in }))
        store.configure(group: "g1")
        await store.load()
        #expect(store.unhandledCount == 1)
        #expect(store.handledCount == 0)

        await store.setAck(id: "run:r7", handled: true)
        #expect(store.unhandledCount == 0)
        #expect(store.handledCount == 1)
        #expect(hub.sent("POST", "/api/v1/assistant/notifications/run%3Ar7/ack").count == 1)

        // Failure rolls back to previous ack state and notifies with a toast.
        hub.on("POST", "/api/v1/assistant/notifications/run%3Ar7/ack") { _ in
            throw APIError(status: 500, message: "server error")
        }
        await store.setAck(id: "run:r7", handled: false)
        #expect(store.unhandledCount == 0)
        #expect(store.handledCount == 1)
        #expect(!toasts.isEmpty)
    }

    @Test func resolvingDefaultManagerRosterDoesNotFlickerUnreadCount() async throws {
        let hub = FakeHub()
        hub.on("GET", listPath, json: #"""
        {"notifications":[
          {"id":"ntf_1","kind":"notify_user","title":"Silent update","at":"2026-12-03T08:00:00Z","held":true,"held_reason":"decision_gate_not_owner_action","ack":{"state":"unhandled"}}
        ]}
        """#)
        let store = AssistantNotificationsStore(deps: .init(api: { hub.client }, report: { _ in }, toast: { _ in }, open: { _ in }))
        #expect(store.configure(group: "g1", manager: nil, defaultManager: nil))
        await store.load()
        #expect(store.unhandledCount == 1)
        #expect(store.state == .ready)

        // When the manager roster arrives naming the same default manager, keep loaded rows and badge count steady.
        let changed = store.configure(group: "g1", manager: "assistant", defaultManager: "assistant")
        #expect(!changed)
        #expect(store.unhandledCount == 1)
        #expect(store.state == .ready)
        #expect(store.entries.map(\.id) == ["ntf_1"])

        // Switching to a different assistant clears the previous assistant's rows.
        let switched = store.configure(group: "g1", manager: "work", defaultManager: "assistant")
        #expect(switched)
        #expect(store.unhandledCount == 0)
    }

    @Test func mergesHubOnlyPushInterceptsWhenLowDistractionIsOnAndResolvesDestinations() async throws {
        let now = try #require(JSON.parseDate("2026-12-03T10:00:00Z"))
        var utc = Calendar(identifier: .gregorian)
        utc.timeZone = TimeZone(secondsFromGMT: 0)!

        let hub = FakeHub()
        hub.on("GET", listPath, json: #"{"notifications":[]}"#)
        hub.on("GET", "/api/v1/push/ln-mode", json: #"{"enabled":true}"#)
        hub.on("GET", "/api/v1/push/intercepts", json: #"""
        {"intercepts":[
          {"at":"2026-12-03T09:50:00Z","level":"P1","reason":"ln_p1_held","title":"Please verify fix","body":"Investigated slow /orders query","todo_id":"todo_orders","manager":"assistant"},
          {"at":"2026-12-03T09:40:00Z","level":"P2","reason":"ln_p2_silent","title":"Agent finished","body":"Unit checks completed","machine_id":"mac-1","session_id":"agent-9","manager":"assistant"},
          {"at":"2026-12-03T09:30:00Z","level":"P0","reason":"ln_dedup_12h","title":"PR follow-up","related_key":"https://example.com/pull/42","manager":"assistant"},
          {"at":"2026-12-02T09:30:00Z","level":"P1","reason":"ln_p1_held","title":"Yesterday intercept should stay hidden"}
        ]}
        """#)

        let store = AssistantNotificationsStore(
            deps: .init(api: { hub.client }, report: { _ in }, toast: { _ in }, open: { _ in }),
            knownTodoIDs: { ["todo_orders"] },
            now: { now },
            calendar: utc
        )
        store.configure(group: "g1", manager: "assistant", defaultManager: "assistant")
        await store.load()

        #expect(store.lowDistractionEnabled)
        #expect(store.unhandledCount == 3)
        #expect(store.entries.count == 3)
        #expect(store.entries.allSatisfy { !$0.canAck })

        #expect(store.entries[0].title == "Please verify fix")
        #expect(store.entries[0].heldReason == .briefing)
        #expect(store.entries[0].destination == .todo("todo_orders"))

        #expect(store.entries[1].title == "Agent finished")
        #expect(store.entries[1].heldReason == .silent)
        #expect(store.entries[1].destination == .session(group: "", machineID: "mac-1", sessionID: "agent-9"))

        #expect(store.entries[2].title == "PR follow-up")
        #expect(store.entries[2].heldReason == .dedup12h)
        #expect(store.entries[2].destination == .url(URL(string: "https://example.com/pull/42")!))
    }

    @Test func deduplicatesSameNotificationAcrossAssistantNotificationsAndPushIntercepts() async throws {
        let now = try #require(JSON.parseDate("2026-12-03T10:00:00Z"))
        var utc = Calendar(identifier: .gregorian)
        utc.timeZone = TimeZone(secondsFromGMT: 0)!

        let hub = FakeHub()
        hub.on("GET", listPath, json: #"""
        {"notifications":[
          {"id":"ntf_ln_1","kind":"notify_user","title":"Deploy ready","body":"Release candidate passed staging.","at":"2026-12-03T09:55:02Z","machine_id":"server","session_id":"s1","held":true,"held_reason":"ln_p1_held","ack":{"state":"unhandled"}},
          {"id":"ntf_ln_done","kind":"notify_user","title":"Build retried","body":"Second run succeeded.","at":"2026-12-03T09:30:01Z","machine_id":"server","session_id":"s2","held":true,"held_reason":"ln_dedup_12h","ack":{"state":"handled","at":"2026-12-03T09:31:00Z"}}
        ]}
        """#)
        hub.on("GET", "/api/v1/push/ln-mode", json: #"{"enabled":true}"#)
        hub.on("GET", "/api/v1/push/intercepts", json: #"""
        {"intercepts":[
          {"at":"2026-12-03T09:55:00Z","level":"P1","reason":"ln_p1_held","title":"Deploy ready","body":"Release candidate passed staging.","machine_id":"server","session_id":"s1","manager":"assistant"},
          {"at":"2026-12-03T09:30:00Z","level":"P1","reason":"ln_dedup_12h","title":"Build retried","body":"Second run succeeded.","machine_id":"server","session_id":"s2","manager":"assistant"},
          {"at":"2026-12-03T09:55:10Z","level":"P1","reason":"ln_p1_held","title":"Deploy ready","also":["Verification pending"],"manager":"assistant"},
          {"at":"2026-12-03T09:50:00Z","level":"P2","reason":"ln_p2_silent","title":"Agent finished: tests","body":"All green","machine_id":"mac-1","session_id":"agent-2","manager":"assistant"}
        ]}
        """#)
        hub.on("POST", "/api/v1/assistant/notifications/ntf_ln_1/ack") { _ in
            Data(#"""
            {"notification":{"id":"ntf_ln_1","kind":"notify_user","title":"Deploy ready","body":"Release candidate passed staging.","at":"2026-12-03T09:55:02Z","machine_id":"server","session_id":"s1","held":true,"held_reason":"ln_p1_held","ack":{"state":"handled","at":"2026-12-03T09:56:00Z"}}}
            """#.utf8)
        }

        let store = AssistantNotificationsStore(
            deps: .init(api: { hub.client }, report: { _ in }, toast: { _ in }, open: { _ in }),
            knownTodoIDs: { [] },
            now: { now },
            calendar: utc
        )
        store.configure(group: "g1", manager: "assistant", defaultManager: "assistant")
        await store.load()

        // Deploy ready appears once (from assistant/notifications, ackable); Build retried stays only in Handled;
        // merged also strips Deploy ready and keeps Verification pending; hub-only Agent finished appears once.
        let deployMatches = store.entries.filter { $0.title == "Deploy ready" }
        #expect(deployMatches.count == 1)
        #expect(deployMatches.first?.id == "ntf_ln_1")
        #expect(deployMatches.first?.canAck == true)

        #expect(store.unhandledEntries.map(\.title) == ["Verification pending", "Deploy ready", "Agent finished: tests"])
        #expect(store.handledEntries.map(\.id) == ["ntf_ln_done"])
        #expect(store.unhandledCount == 3)
        #expect(store.handledCount == 1)

        // Marking ntf_ln_1 handled moves it to Handled without resurrecting its duplicate push intercept.
        await store.setAck(id: "ntf_ln_1", handled: true)
        #expect(store.unhandledEntries.map(\.title) == ["Verification pending", "Agent finished: tests"])
        #expect(store.handledEntries.map(\.id) == ["ntf_ln_1", "ntf_ln_done"])
    }

    @Test func hidesPushInterceptsWhenLowDistractionIsOffAndReactsToPushGradingEvent() async throws {
        let rawOn = Data(#"{"type":"push_grading","enabled":true}"#.utf8)
        guard case .pushGrading(let enabledOn) = ServerEvent.decode(rawOn) else {
            Issue.record("expected .pushGrading(enabled: true)")
            return
        }
        #expect(enabledOn)

        let now = try #require(JSON.parseDate("2026-12-03T10:00:00Z"))
        var utc = Calendar(identifier: .gregorian)
        utc.timeZone = TimeZone(secondsFromGMT: 0)!

        var lnEnabled = false
        let hub = FakeHub()
        hub.on("GET", listPath, json: #"{"notifications":[]}"#)
        hub.on("GET", "/api/v1/push/ln-mode") { _ in
            Data("{\"enabled\":\(lnEnabled ? "true" : "false")}".utf8)
        }
        hub.on("GET", "/api/v1/push/intercepts", json: #"""
        {"intercepts":[{"at":"2026-12-03T09:50:00Z","level":"P2","reason":"ln_p2_silent","title":"Agent finished","machine_id":"mac-1","session_id":"agent-9"}]}
        """#)

        let store = AssistantNotificationsStore(
            deps: .init(api: { hub.client }, report: { _ in }, toast: { _ in }, open: { _ in }),
            knownTodoIDs: { [] },
            now: { now },
            calendar: utc
        )
        store.configure(group: "g1")
        await store.load()
        #expect(!store.lowDistractionEnabled)
        #expect(store.entries.isEmpty)
        #expect(hub.sent("GET", "/api/v1/push/intercepts").isEmpty)

        lnEnabled = true
        await store.handlePushGradingChangedAndWait(enabled: true)
        #expect(store.lowDistractionEnabled)
        #expect(store.entries.map(\.title) == ["Agent finished"])

        lnEnabled = false
        await store.handlePushGradingChangedAndWait(enabled: false)
        #expect(!store.lowDistractionEnabled)
        #expect(store.entries.isEmpty)
    }
}
