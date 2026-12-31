import LoomCore

/// Whether a session of `GET /api/v1/sessions` has a terminal to show, the web's `canShowTerminal`
/// (web/src/lib/session-view.ts): its source lets a terminal open, and it is running or is a stopped Agent, whose
/// terminal is the shell it left. A session the list does not hold has none.
public enum SessionTerminal {
    public static func canShow(_ sessions: [Value], machineID: String?, sessionID: String?) -> Bool {
        guard let machineID, let sessionID else { return false }
        for case let .record(r) in sessions where r["machine_id"]?.asString == machineID && r["session_id"]?.asString == sessionID {
            return canShow(r)
        }
        return false
    }

    static func canShow(_ r: LoomRecord) -> Bool {
        if r["deleted"]?.isTruthy == true { return false }
        let source = r["source_kind"]?.asString ?? ""
        guard let can = record(r["capabilities"]) else {
            // a native row of an older node says nothing and may do everything
            return source.isEmpty && !offline(r)
        }
        guard can["terminal"]?.isTruthy == true else { return false }
        if !offline(r) { return true }
        // a stopped Agent (`isStoppedAgent`): read and terminal, no send
        return r["assistant"]?.isTruthy != true && ["", "codex_history"].contains(source)
            && ["offline", "interrupted"].contains(r["status"]?.asString ?? "")
            && can["read"]?.isTruthy == true && can["send"]?.isTruthy != true
    }

    /// The hub's `view` when it sends one, else the raw `state` (web `activityOf`).
    private static func offline(_ r: LoomRecord) -> Bool {
        guard let view = record(r["view"]) else { return r["state"]?.asString == "offline" }
        let phase = view["phase"]?.asString
        return phase != "working" && phase != "needs_you" && record(view["reason"])?["kind"]?.asString == "not_running"
    }

    private static func record(_ value: Value?) -> LoomRecord? {
        if case let .record(r)? = value { return r }
        return nil
    }
}
