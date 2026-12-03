package persona.feature.agents

import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.TodoAsk
import persona.core.contracts.TodoDecision
import persona.core.contracts.TodoDecisionBatchItem
import persona.core.contracts.TodoDecisionBatchResponse
import persona.core.contracts.TodoDecisionBatchResult
import persona.core.contracts.generated.TodoDecisionCauseKind
import persona.core.contracts.generated.TodoDecisionGroup
import persona.core.contracts.generated.TodoDecisionGroupsResponse
import persona.core.contracts.generated.TodoDecisionOption
import persona.core.contracts.generated.TodoID
import persona.core.domain.tasks.PendingDecisionItem
import persona.core.domain.tasks.TodoDecisionsSource

class DecisionQueueStateTest {
    private class FakeDecisionsSource : TodoDecisionsSource {
        val submitted = mutableListOf<List<TodoDecisionBatchItem>>()
        var nextHandler: (List<TodoDecisionBatchItem>) -> TodoDecisionBatchResponse = { items ->
            TodoDecisionBatchResponse(
                results = items.map { TodoDecisionBatchResult(it.todoId, ok = true) },
                succeeded = items.size,
                failed = 0,
            )
        }
        var groupsResponse: TodoDecisionGroupsResponse? = null
        var failGroups = false
        var refreshes = 0

        override suspend fun decisions(todoId: String): List<TodoDecision> = emptyList()
        override suspend fun addDecision(todoId: String, question: String, choice: String, reason: String, supersedesId: String): TodoDecision =
            error("unused")

        override suspend fun submitDecisionBatch(items: List<TodoDecisionBatchItem>): TodoDecisionBatchResponse {
            submitted += items
            return nextHandler(items)
        }

        override suspend fun decisionGroups(): TodoDecisionGroupsResponse? {
            if (failGroups) error("groups failed")
            return groupsResponse
        }

        override fun refreshTodos() {
            refreshes++
        }
    }

    private fun item(
        id: String,
        title: String,
        askedAt: String = "2026-12-03T08:00:00Z",
        recommend: String? = "Approve",
        whyOwner: String? = null,
    ) = PendingDecisionItem(
        todoId = id,
        title = title,
        askId = "todo:decision@$askedAt",
        askedAt = askedAt,
        ask = TodoAsk(
            outcome = "decide",
            verdict = "Verdict for $title",
            question = "Question for $title?",
            recommend = recommend,
            whyOwner = whyOwner,
            askedAt = askedAt,
            options = listOf(
                TodoDecisionOption(label = "Approve", leadsTo = "Proceeds immediately"),
                TodoDecisionOption(label = "Wait", leadsTo = "Pauses rollout"),
            ),
        ),
    )

    @Test
    fun focusModeNeverPreSelectsSupportsSkipAutoAdvanceAndCompletesToEmpty() = runBlocking {
        val source = FakeDecisionsSource()
        val state = DecisionQueueState(source)
        val items = listOf(item("t1", "First"), item("t2", "Second"))

        state.openQueue(DecisionQueueMode.Focus)
        assertTrue(state.choices.isEmpty())
        assertEquals(1 to 2, state.focusPosition(items))
        assertEquals("t1", state.currentFocusItem(items)?.todoId)

        // Skip moves t1 behind t2.
        state.skipCurrent(items)
        assertEquals(1 to 2, state.focusPosition(items))
        assertEquals("t2", state.currentFocusItem(items)?.todoId)

        // Pick option for t2 and decide -> auto-advances to skipped t1.
        state.toggleOption(items[1].roundKey, "Approve")
        assertTrue(state.decideCurrent(items, "Failed"))
        assertEquals(1, state.sessionSubmittedCount)
        assertEquals(1 to 1, state.focusPosition(items))
        assertEquals("t1", state.currentFocusItem(items)?.todoId)

        // Write custom note for t1 and decide -> queue becomes empty.
        state.setCustomReply(items[0].roundKey, "Hold until Monday")
        assertTrue(state.decideCurrent(items, "Failed"))
        assertEquals(2, state.sessionSubmittedCount)
        assertNull(state.currentFocusItem(items))
        assertTrue(state.activeItems(items).isEmpty())
        assertEquals(2, source.refreshes)
        assertEquals("Approve", source.submitted[0].single().option)
        assertEquals("Hold until Monday", source.submitted[1].single().reply)
    }

    @Test
    fun twoStepConfirmationArmsDisarmsOnEditAndSubmitsOnSecondTap() = runBlocking {
        val source = FakeDecisionsSource()
        val state = DecisionQueueState(source)
        val risky = item("t1", "Drop prod table", whyOwner = "irreversible")
        val items = listOf(risky)

        state.openQueue(DecisionQueueMode.Focus)
        state.toggleOption(risky.roundKey, "Approve")

        // First press only arms confirmation.
        assertFalse(state.decideCurrent(items, "Failed"))
        assertTrue(state.isFocusConfirmArmed(risky))
        assertTrue(source.submitted.isEmpty())

        // Changing selection disarms confirmation.
        state.toggleOption(risky.roundKey, "Wait")
        assertFalse(state.isFocusConfirmArmed(risky))

        // Re-arm and confirm.
        assertFalse(state.decideCurrent(items, "Failed"))
        assertTrue(state.isFocusConfirmArmed(risky))
        assertTrue(state.decideCurrent(items, "Failed"))
        assertEquals(1, source.submitted.size)
        assertEquals("Wait", source.submitted.single().single().option)
    }

    @Test
    fun batchModeSupportsModeAModeBPartialFailureStaleConflictAndGroupsFallback() = runBlocking {
        val source = FakeDecisionsSource().apply {
            groupsResponse = TodoDecisionGroupsResponse(
                groups = listOf(
                    TodoDecisionGroup(
                        key = "pr:1",
                        causeKind = TodoDecisionCauseKind.SharedPr,
                        label = "PR #1",
                        todoIds = listOf(TodoID("t1"), TodoID("t2")),
                        count = 2,
                    ),
                ),
                totalPending = 3,
            )
            nextHandler = { payload ->
                TodoDecisionBatchResponse(
                    results = payload.map {
                        if (it.todoId == "t2") TodoDecisionBatchResult("t2", ok = false, status = 409, error = "stale round")
                        else TodoDecisionBatchResult(it.todoId, ok = true)
                    },
                    succeeded = payload.count { it.todoId != "t2" },
                    failed = payload.count { it.todoId == "t2" },
                )
            }
        }
        val state = DecisionQueueState(source)
        val i1 = item("t1", "One")
        val i2 = item("t2", "Two")
        val i3 = item("t3", "Three")
        val items = listOf(i1, i2, i3)

        state.openQueue(DecisionQueueMode.Batch)
        state.loadGroups()
        val clustered = state.clusteredGroups(items, "Other")!!
        assertEquals(2, clustered.size)
        assertEquals(listOf("t1", "t2"), clustered[0].items.map { it.todoId })

        // Mode A explicit option on t1; Mode B checkbox + shared reply on t2 and t3.
        state.toggleOption(i1.roundKey, "Approve")
        state.toggleChecked(i2.roundKey)
        state.toggleChecked(i3.roundKey)
        state.updateSharedReply("Defer to tomorrow")

        val payload = state.buildBatchPayload(items)
        assertEquals(3, payload.size)
        assertEquals("Approve", payload[0].option)
        assertEquals("Defer to tomorrow", payload[1].reply)
        assertEquals("Defer to tomorrow", payload[2].reply)

        assertTrue(state.submitBatch(items, "Failed"))
        assertEquals(DecisionBatchSummary(succeeded = 2, failed = 1), state.lastSummary)
        assertEquals(setOf(i1.roundKey, i3.roundKey), state.settledRounds)
        assertEquals(409, state.resultsByRound[i2.roundKey]?.status)
        assertEquals("Defer to tomorrow", state.sharedReply)
        assertEquals(listOf("t2"), state.activeItems(items).map { it.todoId })

        // Groups failure falls back cleanly to null (flat list).
        source.failGroups = true
        state.loadGroups()
        assertNull(state.clusteredGroups(items, "Other"))
    }

    @Test
    fun roundKeyIsolatesDraftsWhenNewerAskRoundArrivesForSameTodo() {
        val state = DecisionQueueState(FakeDecisionsSource())
        val round1 = item("t1", "Ship", askedAt = "2026-12-03T08:00:00Z")
        val round2 = item("t1", "Ship", askedAt = "2026-12-03T09:00:00Z")

        state.openQueue(DecisionQueueMode.Batch)
        state.toggleOption(round1.roundKey, "Approve")
        assertEquals(1, state.buildBatchPayload(listOf(round1)).size)
        assertTrue("draft for round 1 must never apply to round 2", state.buildBatchPayload(listOf(round2)).isEmpty())
    }
}
