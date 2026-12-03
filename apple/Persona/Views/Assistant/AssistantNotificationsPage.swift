#if os(iOS)
import BeautifulUI
import SwiftUI

/// Cached timestamp formatter for notification rows so `body` never creates a formatter (P4).
private enum AssistantNotificationTime {
    private static let relative: RelativeDateTimeFormatter = {
        let f = RelativeDateTimeFormatter()
        f.unitsStyle = .abbreviated
        return f
    }()

    private static let shortDateTime: DateFormatter = {
        let f = DateFormatter()
        f.dateStyle = .short
        f.timeStyle = .short
        return f
    }()

    static func text(for date: Date?, now: Date = .now) -> String? {
        guard let date else { return nil }
        let delta = abs(now.timeIntervalSince(date))
        if delta < 24 * 60 * 60 {
            return relative.localizedString(for: date, relativeTo: now)
        }
        return shortDateTime.string(from: date)
    }
}

/// In-app Notifications list backed by `GET /api/v1/assistant/notifications`.
/// Shows silent/held notifications even when push grading is off, explains why each held item did not ring in plain
/// language, opens the source conversation on tap, and supports marking items handled or reopening them.
struct AssistantNotificationsPage: View {
    @State private var filter: AssistantNotificationsFilter = .unhandled
    private var store: AssistantNotificationsStore { .shared }

    private var filterItems: [CapsuleFilterItemData] {
        [
            CapsuleFilterItemData(id: AssistantNotificationsFilter.unhandled.rawValue,
                                  title: String(localized: "Unhandled [Notifications]"),
                                  count: store.unhandledCount,
                                  countLook: .neutral),
            CapsuleFilterItemData(id: AssistantNotificationsFilter.handled.rawValue,
                                  title: String(localized: "Handled [Notifications]"),
                                  count: store.handledCount,
                                  countLook: .neutral),
            CapsuleFilterItemData(id: AssistantNotificationsFilter.all.rawValue,
                                  title: String(localized: "All [Notifications]"),
                                  count: store.entries.count,
                                  countLook: .neutral),
        ]
    }

    var body: some View {
        let shown = store.entries(for: filter)
        List {
            Section {
                CapsuleFilterBar(
                    items: filterItems,
                    selection: filter.rawValue,
                    choose: { raw in
                        if let picked = AssistantNotificationsFilter(rawValue: raw) { filter = picked }
                    },
                    scrollID: "notifications.filters.scroll",
                    itemIDPrefix: "notifications.filter.",
                    revealsSelection: true,
                    showsTrailing: false
                ) {
                    EmptyView()
                }
                .listRowInsets(EdgeInsets(top: Theme.Space.xs, leading: Theme.Space.page,
                                          bottom: Theme.Space.xs, trailing: Theme.Space.page))
                .listRowSeparator(.hidden)
                .listRowBackground(Color.clear)
            }

            if let error = store.errorMessage, !shown.isEmpty {
                Section {
                    HStack(spacing: Theme.Space.s) {
                        ThemedIcon(Theme.Icon.error)
                            .font(Theme.Font.caption)
                            .foregroundStyle(Theme.danger)
                            .accessibilityHidden(true)
                        Text(error)
                            .font(Theme.Font.caption)
                            .foregroundStyle(Theme.danger)
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer(minLength: Theme.Space.xs)
                        Button(String(localized: "Retry")) {
                            Task { await store.load() }
                        }
                        .font(Theme.Font.labelStrong)
                        .lineLimit(1)
                        .buttonStyle(.borderless)
                    }
                    .padding(Theme.Space.m)
                    .background(Theme.Fill.well, in: .rect(cornerRadius: Theme.Radius.control, style: .continuous))
                    .listRowInsets(EdgeInsets(top: Theme.Space.xs, leading: Theme.Space.page,
                                              bottom: Theme.Space.xs, trailing: Theme.Space.page))
                    .listRowSeparator(.hidden)
                    .listRowBackground(Color.clear)
                }
            }

            if !shown.isEmpty {
                Section {
                    ForEach(shown) { entry in
                        AssistantNotificationRow(entry: entry, busy: store.busyIDs.contains(entry.id)) {
                            Task { await store.setAck(id: entry.id, handled: !entry.isHandled) }
                        }
                        .listRowInsets(EdgeInsets(top: Theme.Space.xs, leading: Theme.Space.page,
                                                  bottom: Theme.Space.xs, trailing: Theme.Space.page))
                        .listRowSeparator(.hidden)
                        .listRowBackground(Color.clear)
                    }
                }
            }
        }
        .listStyle(.plain)
        .themedPage()
        .overlay { if shown.isEmpty { emptyState } }
        .pageTitle(String(localized: "Notifications"))
        .refreshable { await store.load() }
        .task { await store.load() }
        .onChange(of: TasksStore.shared.todos.count) { _, _ in
            store.refreshDestinations()
        }
        .accessibilityIdentifier("notifications-page")
    }

    @ViewBuilder private var emptyState: some View {
        switch store.state {
        case .idle, .loading:
            ProgressView()
                .accessibilityIdentifier("notifications-loading")
        case .unsupported:
            ContentUnavailableView(
                String(localized: "Notifications Unavailable [Notifications]"),
                systemImage: Theme.Icon.notification,
                description: Text("Update the hub to view your in-app notifications list. [Notifications]")
            )
            .accessibilityIdentifier("notifications-unsupported")
        case .failed:
            ContentUnavailableView {
                Label(String(localized: "Couldn't Load Notifications [Notifications]"), systemImage: Theme.Icon.error)
            } description: {
                Text("Check the connection and try again. [Notifications]")
            } actions: {
                Button(String(localized: "Try Again")) {
                    Task { await store.load() }
                }
                .lineLimit(1)
                .themedButton()
            }
            .accessibilityIdentifier("notifications-error")
        case .ready:
            switch filter {
            case .unhandled:
                ContentUnavailableView(
                    String(localized: "All Caught Up [Notifications]"),
                    systemImage: Theme.Icon.notification,
                    description: Text("Silent and unhandled notifications will appear here. [Notifications]")
                )
            case .handled:
                ContentUnavailableView(
                    String(localized: "No Handled Notifications [Notifications]"),
                    systemImage: Theme.Icon.success,
                    description: Text("Notifications you mark as handled will appear here. [Notifications]")
                )
            case .all:
                ContentUnavailableView(
                    String(localized: "No Notifications Yet [Notifications]"),
                    systemImage: Theme.Icon.notification,
                    description: Text("Alerts and silent notifications from Persona will appear here. [Notifications]")
                )
            }
        }
    }
}

private struct AssistantNotificationRow: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openLink) private var openLink
    @Environment(\.pushInboxChat) private var pushChat
    let entry: AssistantNotificationEntry
    let busy: Bool
    let onToggleAck: () -> Void

    private var timeText: String? {
        AssistantNotificationTime.text(for: entry.date)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: Theme.Space.s) {
            if let destination = entry.destination {
                Button {
                    Haptics.tap()
                    open(destination)
                } label: {
                    cardContent(hasDestination: true)
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("notifications.row.open.\(entry.id)")
            } else {
                cardContent(hasDestination: false)
            }

            if entry.destination != nil || entry.canAck {
                HStack(spacing: Theme.Space.s) {
                    if let destination = entry.destination {
                        Button {
                            Haptics.tap()
                            open(destination)
                        } label: {
                            HStack(spacing: Theme.Space.xs) {
                                Text(openLabel(for: destination))
                                    .lineLimit(1)
                                ThemedIcon(Theme.Icon.open)
                                    .font(Theme.Font.label)
                                    .accessibilityHidden(true)
                            }
                            .font(Theme.Font.labelStrong)
                            .foregroundStyle(Color.primary)
                            .padding(.horizontal, Theme.Space.m)
                            .padding(.vertical, Theme.Space.sm)
                            .background(Theme.Fill.well, in: .capsule)
                        }
                        .buttonStyle(.plain)
                        .accessibilityIdentifier("notifications.row.source.\(entry.id)")
                    }

                    if entry.canAck {
                        Button {
                            Haptics.tap()
                            onToggleAck()
                        } label: {
                            HStack(spacing: Theme.Space.xs) {
                                if busy {
                                    ProgressView()
                                        .controlSize(.mini)
                                }
                                Text(entry.isHandled
                                     ? String(localized: "Reopen [Notifications]")
                                     : String(localized: "Mark Handled [Notifications]"))
                                    .lineLimit(1)
                            }
                            .font(Theme.Font.labelStrong)
                            .foregroundStyle(entry.isHandled ? Color.secondary : Color.primary)
                            .padding(.horizontal, Theme.Space.m)
                            .padding(.vertical, Theme.Space.sm)
                            .background(Theme.Fill.chip, in: .capsule)
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)
                        .accessibilityIdentifier("notifications.row.ack.\(entry.id)")
                    }

                    Spacer(minLength: Theme.Space.flush)
                }
            }
        }
        .padding(Theme.Space.m)
        .surface(in: .rect(cornerRadius: Theme.Radius.card, style: .continuous))
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("notifications.row.\(entry.id)")
    }

    private func cardContent(hasDestination: Bool) -> some View {
        VStack(alignment: .leading, spacing: Theme.Space.xs) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.Space.xs) {
                ThemedIcon(entry.isRoutine ? Theme.Icon.schedule : Theme.Icon.notification)
                    .font(Theme.Font.label)
                    .foregroundStyle(.secondary)
                    .accessibilityHidden(true)
                if let source = entry.sourceLabel {
                    Text(source)
                        .font(Theme.Font.captionStrong)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                Spacer(minLength: Theme.Space.xs)
                if let timeText {
                    Text(timeText)
                        .font(Theme.Font.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                        .lineLimit(1)
                }
                if hasDestination {
                    ThemedIcon(Theme.Icon.open)
                        .font(Theme.Font.label)
                        .foregroundStyle(.tertiary)
                        .accessibilityHidden(true)
                }
            }

            Text(entry.title.isEmpty ? String(localized: "Notification [Notifications]") : entry.title)
                .font(Theme.Font.bodyStrong)
                .foregroundStyle(.primary)
                .lineLimit(3)
                .fixedSize(horizontal: false, vertical: true)

            if let summary = entry.summary {
                Text(summary)
                    .font(Theme.Font.secondary)
                    .foregroundStyle(.secondary)
                    .lineLimit(3)
                    .fixedSize(horizontal: false, vertical: true)
            }

            ForEach(Array(entry.extraLines.enumerated()), id: \.offset) { _, line in
                Text(line)
                    .font(Theme.Font.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if let reason = entry.heldReason {
                HStack(alignment: .top, spacing: Theme.Space.xs) {
                    ThemedIcon(Theme.Icon.muted)
                        .font(Theme.Font.label)
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                    Text(reason.localizedResource)
                        .font(Theme.Font.caption)
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(.horizontal, Theme.Space.s)
                .padding(.vertical, Theme.Space.xs)
                .background(Theme.Fill.well, in: .rect(cornerRadius: Theme.Radius.badge, style: .continuous))
                .accessibilityIdentifier("notifications.row.held-reason.\(entry.id)")
            }
        }
        .contentShape(.rect)
    }

    private func openLabel(for destination: AssistantNotificationDestination) -> String {
        switch destination {
        case .conversation, .session: String(localized: "Open Chat [Notifications]")
        case .todo: String(localized: "Open To-do [Notifications]")
        case .url: String(localized: "Open Link [Notifications]")
        }
    }

    private func open(_ destination: AssistantNotificationDestination) {
        let defaultGroup = model.hub?.group ?? ""
        switch destination {
        case .conversation(let machineID, let sessionID):
            let key = SessionKey(group: defaultGroup, machineID: machineID, sessionID: sessionID)
            if model.session(key)?.assistant == false {
                model.openInPage(key, push: conversationAgentPush(pushChat))
            } else {
                model.openAssistantConversation(key)
            }
        case .session(let group, let machineID, let sessionID):
            let key = SessionKey(group: group.isEmpty ? defaultGroup : group, machineID: machineID, sessionID: sessionID)
            model.openInPage(key, push: conversationAgentPush(pushChat))
        case .todo(let todoID):
            TasksStore.shared.detailTask = todoID
        case .url(let url):
            openLink?(url)
        }
    }
}

/// Action bar shortcut replacing the legacy Held Pushes entry: shown in the main conversation when unhandled
/// notifications exist, using a calm static badge (no pulsing/blinking) that opens the Notifications list.
struct AssistantNotificationsActionBarEntry: View {
    private var store: AssistantNotificationsStore { .shared }

    var body: some View {
        let count = store.unhandledCount
        Group {
            if store.state != .unsupported, count > 0 {
                Button {
                    Haptics.tap()
                    AppModel.shared.showShellPage(.notifications)
                } label: {
                    HStack(spacing: Theme.Space.xs) {
                        ThemedIcon(Theme.Icon.notification).accessibilityHidden(true)
                        Text("Notifications").lineLimit(1)
                        if let text = CountBadge.text(count) { Text(text).monospacedDigit() }
                    }
                    .dockCapsule(.plain)
                    .background(Theme.pageBackground, in: .capsule)
                    .fixedSize()
                }
                .buttonStyle(.plain)
                .accessibilityLabel(String(localized: "Notifications, \(count) unhandled [Notifications]"))
                .accessibilityIdentifier("action-bar.notifications")
            }
        }
        .tabActiveTask(id: store.lowDistractionEnabled) {
            await store.pollWhileLowDistraction()
        }
    }
}

/// Narrow-observed count badge for the Notifications sidebar row (P5): only this badge redraws when unread count changes.
struct AssistantNotificationsSidebarBadge: View {
    private var store: AssistantNotificationsStore { .shared }

    var body: some View {
        if store.unhandledCount > 0 {
            CountBadge(count: store.unhandledCount, look: .neutral)
        }
    }
}
#endif
