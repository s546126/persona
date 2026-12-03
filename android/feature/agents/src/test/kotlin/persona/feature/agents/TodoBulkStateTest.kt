package persona.feature.agents

import androidx.compose.ui.state.ToggleableState
import java.time.LocalDate
import java.time.ZoneOffset
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.Todo
import persona.core.contracts.TodoDue
import persona.core.domain.tasks.TodoBulkExecutor

class TodoBulkStateTest {
    private class FakeExecutor : TodoBulkExecutor {
        val completed = mutableListOf<String>()
        val reopened = mutableListOf<String>()
        val dueSet = mutableListOf<Pair<String, TodoDue>>()
        val dueCleared = mutableListOf<String>()
        val prioritySet = mutableListOf<Pair<String, String>>()
        val deleted = mutableListOf<String>()
        val failIds = mutableSetOf<String>()
        var reloads = 0

        override suspend fun completeTodo(todo: Todo): Todo {
            if (todo.id in failIds) error("hub busy for ${todo.id}")
            completed += todo.id
            return todo.copy(doneAt = "2026-12-03T10:00:00Z", doneBy = "user")
        }

        override suspend fun reopenTodo(todo: Todo): Todo {
            reopened += todo.id
            return todo.copy(doneAt = null, doneBy = null)
        }

        override suspend fun setTodoDue(id: String, due: TodoDue): Todo {
            if (id in failIds) error("due failed")
            dueSet += id to due
            return Todo(id).withDue(due)
        }

        override suspend fun clearTodoDue(id: String): Todo {
            if (id in failIds) error("clear failed")
            dueCleared += id
            return Todo(id)
        }

        override suspend fun setTodoPriority(id: String, priority: String): Todo {
            if (id in failIds) error("priority failed")
            prioritySet += id to priority
            return Todo(id, priority = priority.ifEmpty { null })
        }

        override suspend fun deleteTodo(id: String) {
            if (id in failIds) error("delete failed")
            deleted += id
        }

        override fun reloadTodos() {
            reloads++
        }
    }

    @Test
    fun selectionStateMachineTogglesRowsSectionsSelectAllAndPrunes() {
        val state = TodoBulkState(FakeExecutor())
        assertFalse(state.selecting)
        state.enter(listOf("t1"))
        assertTrue(state.selecting)
        assertEquals(setOf("t1"), state.selected)

        state.toggle("t2")
        assertEquals(setOf("t1", "t2"), state.selected)
        assertEquals(ToggleableState.Indeterminate, state.sectionState(listOf("t1", "t2", "t3")))

        state.toggleMany(listOf("t1", "t2", "t3"))
        assertEquals(setOf("t1", "t2", "t3"), state.selected)
        assertEquals(ToggleableState.On, state.sectionState(listOf("t1", "t2", "t3")))

        state.toggleMany(listOf("t1", "t2", "t3"))
        assertTrue(state.selected.isEmpty())
        assertEquals(ToggleableState.Off, state.sectionState(listOf("t1", "t2", "t3")))

        state.toggleSelectAll(listOf("t1", "t2"))
        assertEquals(setOf("t1", "t2"), state.selected)
        state.prune(setOf("t1"))
        assertEquals(setOf("t1"), state.selected)

        state.exit()
        assertFalse(state.selecting)
        assertTrue(state.selected.isEmpty())
    }

    @Test
    fun completeSkipsConcernsRetainsFailuresRetriesAndSupportsSafeUndo() = runBlocking {
        val exec = FakeExecutor().apply { failIds += "t2" }
        val state = TodoBulkState(exec, undoTimeoutMs = 0L)
        val t1 = Todo("t1", title = "Normal")
        val t2 = Todo("t2", title = "Flaky")
        val t3 = Todo("t3", title = "Concern", kind = "concern")
        val t4 = Todo("t4", title = "Already done", doneAt = "2026-12-01T00:00:00Z")
        val todos = listOf(t1, t2, t3, t4)

        state.enter(listOf("t1", "t2", "t3", "t4"))
        val outcome = state.runComplete(
            todos = todos,
            isOpen = { !it.isDone },
            concernSkipMessage = "Open it to report the concern",
            fallbackErrorMessage = "Failed",
        )!!

        assertEquals(2, outcome.succeededCount)
        assertEquals(2, outcome.failedCount)
        assertEquals(1, outcome.completedCount)
        assertEquals(listOf("t1"), exec.completed)
        assertEquals(setOf("t2", "t3"), state.selected)
        assertEquals("hub busy for t2", state.rowError("t2"))
        assertEquals("Open it to report the concern", state.rowError("t3"))
        assertNotNull(state.undo)

        // Undo reopens only t1 when its doneAt matches the batch's saved timestamp.
        val afterComplete = todos.map { if (it.id == "t1") it.copy(doneAt = "2026-12-03T10:00:00Z") else it }
        assertNull(state.undoLastComplete { afterComplete })
        assertEquals(listOf("t1"), exec.reopened)

        // Retry retries only the failed items; clear failure on t2 and verify t2 succeeds while concern t3 remains failed.
        exec.failIds.clear()
        val retryOutcome = state.retryFailed(
            todos = todos,
            isOpen = { !it.isDone },
            zone = ZoneOffset.UTC,
            concernSkipMessage = "Open it to report the concern",
            fallbackErrorMessage = "Failed",
        )!!
        assertEquals(1, retryOutcome.succeededCount)
        assertEquals(1, retryOutcome.failedCount)
        assertEquals(setOf("t3"), state.selected)
        assertNull(state.rowError("t2"))
        assertEquals("Open it to report the concern", state.rowError("t3"))
    }

    @Test
    fun dueDatePriorityAndDeleteDispatchCorrectly() = runBlocking {
        val exec = FakeExecutor()
        val state = TodoBulkState(exec)
        val t1 = Todo("t1", title = "Timed", dueAt = "2026-12-03T14:00:00Z")
        val t2 = Todo("t2", title = "Undated")
        val todos = listOf(t1, t2)

        state.enter(listOf("t1", "t2"))
        state.runSetDue(LocalDate.of(2026, 12, 9), todos, ZoneOffset.UTC, "Failed")
        assertEquals(2, exec.dueSet.size)
        assertTrue(state.selected.isEmpty())

        // Clearing due date only calls clearTodoDue for items that actually have a due date.
        state.toggleSelectAll(listOf("t1", "t2"))
        state.runSetDue(null, todos, ZoneOffset.UTC, "Failed")
        assertEquals(listOf("t1"), exec.dueCleared)

        state.toggleSelectAll(listOf("t1", "t2"))
        state.runSetPriority("high", todos, "Failed")
        assertEquals(setOf("t1" to "high", "t2" to "high"), exec.prioritySet.toSet())

        state.toggleSelectAll(listOf("t1", "t2"))
        state.runDelete(todos, "Failed")
        assertEquals(setOf("t1", "t2"), exec.deleted.toSet())
        assertTrue(state.selected.isEmpty())
    }
}
