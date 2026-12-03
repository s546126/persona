package persona.core.domain.tasks

import persona.core.contracts.Todo
import persona.core.contracts.TodoAsk
import persona.core.contracts.TodoDecision
import persona.core.contracts.TodoDecisionBatchItem
import persona.core.contracts.TodoDecisionBatchResponse
import persona.core.contracts.generated.TodoDecisionCauseKind
import persona.core.contracts.generated.TodoDecisionGroup
import persona.core.contracts.generated.TodoDecisionGroupsResponse
import persona.core.contracts.generated.TodoDecisionOption

/**
 * Where a to-do's decisions are read from and recorded to (#1618, docs/assistant/todos.md "Decision records"),
 * plus batch decision queue endpoints (`POST /api/v1/todos/decisions/batch`, `GET /api/v1/todos/decisions/groups`):
 * [TasksStore] on the paired hub, a fake in tests.
 */
interface TodoDecisionsSource {
    /** Every decision of [todoId], oldest first, the revised ones included; null when the hub has no decisions route (an older hub). */
    suspend fun decisions(todoId: String): List<TodoDecision>?

    /** Records one by hand; with [supersedesId], one that revises that earlier decision. */
    suspend fun addDecision(todoId: String, question: String, choice: String, reason: String, supersedesId: String): TodoDecision

    /** Submits explicit per-item options or custom replies in a single round-checked batch (`POST /api/v1/todos/decisions/batch`). */
    suspend fun submitDecisionBatch(items: List<TodoDecisionBatchItem>): TodoDecisionBatchResponse =
        error("submitDecisionBatch not implemented")

    /** Fetches server-computed same-cause decision groups (`GET /api/v1/todos/decisions/groups`); null when unavailable. */
    suspend fun decisionGroups(): TodoDecisionGroupsResponse? = null

    /** Refreshes the to-do list after a batch decision submission or stale-round conflict. */
    fun refreshTodos() = Unit
}

/**
 * A batch-answerable pending decision item for the Decision Queue, bound to its exact ask round
 * ([askId] + [askedAt]), mirroring Web `DecisionQueueItem` and server `pendingBoardDecisions`.
 */
data class PendingDecisionItem(
    val todoId: String,
    val title: String,
    val askId: String,
    val askedAt: String,
    val ask: TodoAsk,
    val directionLabel: String? = null,
    val manager: String? = null,
) {
    /** Round-scoped identity so drafts, confirmations, and results never leak onto a newer ask round. */
    val roundKey: String get() = decisionRoundKey(todoId, askedAt, askId)

    /** True when the ask is irreversible or visible to others and requires two-step confirmation. */
    val requiresConfirmation: Boolean get() = ask.confirmsOptions

    /** Non-blank selectable option buttons (never pre-selected). */
    val options: List<TodoDecisionOption> get() = ask.options.orEmpty().filter { it.label.isNotBlank() }

    /** Primary question text, falling back to verdict line on older hubs. */
    val questionText: String get() = ask.asked

    /** Safe http/https evidence link, if any. */
    val safeLink: String? get() = safeExternalDecisionUrl(ask.link)
}

/** Stable round key binding drafts and batch outcomes to `(todoId, askedAt, askId)`. */
fun decisionRoundKey(todoId: String, askedAt: String, askId: String): String =
    "${todoId.length}:$todoId|${askedAt.length}:$askedAt|${askId.length}:$askId"

/** Accepts only `http://` or `https://` URLs for external evidence or group links. */
fun safeExternalDecisionUrl(raw: String?): String? {
    val trimmed = raw?.trim().orEmpty()
    if (trimmed.isEmpty()) return null
    return trimmed.takeIf { it.startsWith("https://", ignoreCase = true) || it.startsWith("http://", ignoreCase = true) }
}

/**
 * Extracts all batch-answerable pending decision items from [todos], matching the server's
 * `pendingBoardDecisions` / `batchDecisionCandidate` rules:
 * open, not cancelled, not dismissed, `ask.outcome == "decide"`, non-empty `askedAt`, and at least one labelled option.
 */
fun pendingDecisionItems(
    todos: List<Todo>,
    directionTitleOf: (String) -> String? = { null },
): List<PendingDecisionItem> = todos.mapNotNull { todo ->
    if (todo.isDone || todo.isCancelled) return@mapNotNull null
    if (!todo.decisionReview?.dismissalId.isNullOrEmpty()) return@mapNotNull null
    val ask = todo.ask ?: return@mapNotNull null
    if (ask.outcome != "decide") return@mapNotNull null
    val labelled = ask.options.orEmpty().filter { it.label.isNotBlank() }
    if (labelled.isEmpty()) return@mapNotNull null
    val viewAsk = todo.view?.asks?.firstOrNull { it.home == "todo" && it.kind == "decision" }
    val askedAt = viewAsk?.round?.takeIf(String::isNotBlank) ?: ask.askedAt
    if (askedAt.isBlank()) return@mapNotNull null
    val askId = viewAsk?.id?.takeIf(String::isNotBlank) ?: "todo:decision@$askedAt"
    PendingDecisionItem(
        todoId = todo.id,
        title = todo.title.ifBlank { ask.verdict },
        askId = askId,
        askedAt = askedAt,
        ask = ask,
        directionLabel = directionTitleOf(todo.id)?.trim()?.takeIf(String::isNotEmpty),
        manager = todo.manager,
    )
}

/** One resolved same-cause cluster of pending decision items for the Decision Queue. */
data class ClusteredDecisionGroup(
    val key: String,
    val causeKind: TodoDecisionCauseKind,
    val label: String,
    val url: String?,
    val items: List<PendingDecisionItem>,
)

/**
 * Clusters [items] according to [serverGroups], preserving server order and appending any remaining
 * items in a fallback `"standalone:unlisted"` singleton group (exact parity with Web `DecisionQueuePanel`).
 * Returns null when [serverGroups] is null/empty or matches none of [items].
 */
fun clusterPendingDecisions(
    items: List<PendingDecisionItem>,
    serverGroups: List<TodoDecisionGroup>?,
    fallbackOtherLabel: String,
): List<ClusteredDecisionGroup>? {
    if (serverGroups.isNullOrEmpty() || items.isEmpty()) return null
    val byId = items.associateBy { it.todoId }
    val assigned = HashSet<String>()
    val out = ArrayList<ClusteredDecisionGroup>()
    for (group in serverGroups) {
        val grouped = ArrayList<PendingDecisionItem>()
        for (todoId in group.todoIds) {
            val rawId = todoId.raw
            if (!assigned.add(rawId)) continue
            val item = byId[rawId]
            if (item != null) grouped += item
        }
        if (grouped.isNotEmpty()) {
            out += ClusteredDecisionGroup(
                key = group.key,
                causeKind = group.causeKind,
                label = group.label.trim().ifEmpty { fallbackOtherLabel },
                url = safeExternalDecisionUrl(group.url),
                items = grouped,
            )
        }
    }
    if (out.isEmpty()) return null
    val remaining = items.filter { it.todoId !in assigned }
    if (remaining.isNotEmpty()) {
        out += ClusteredDecisionGroup(
            key = "standalone:unlisted",
            causeKind = TodoDecisionCauseKind.Singleton,
            label = fallbackOtherLabel,
            url = null,
            items = remaining,
        )
    }
    return out
}
