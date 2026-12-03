package persona.feature.agents

import android.content.Context
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.isDialog
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToKey
import androidx.compose.ui.test.performTextClearance
import androidx.compose.ui.test.performTextInput
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import java.time.Instant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.FeedItem
import persona.core.contracts.FeedResponse
import persona.core.contracts.ServerEvent
import persona.core.contracts.TaskPlan
import persona.core.contracts.Todo
import persona.core.contracts.TodoAsk
import persona.core.contracts.TodoResponsible
import persona.core.contracts.api.ConnectionState
import persona.core.contracts.api.HubConnection
import persona.core.contracts.api.TasksApi
import persona.core.contracts.generated.ConversationID
import persona.core.contracts.generated.TodoBoardCounts
import persona.core.contracts.generated.TodoBoardDirectionCounts
import persona.core.contracts.generated.TodoBoardDirectionGroup
import persona.core.contracts.generated.TodoBoardEntry
import persona.core.contracts.generated.TodoBoardProjectCounts
import persona.core.contracts.generated.TodoBoardProjectGroup
import persona.core.contracts.generated.TodoBoardProjection
import persona.core.contracts.generated.TodoBoardRead
import persona.core.contracts.generated.TodoBoardSectionKey
import persona.core.contracts.generated.TodoBoardStatusGroup
import persona.core.contracts.generated.TodoDecisionOption
import persona.core.contracts.generated.TodoID
import persona.core.designsystem.PersonaTheme
import persona.core.domain.tasks.TasksStore

@RunWith(AndroidJUnit4::class)
@Config(sdk = [35], qualifiers = "en-w320dp-h900dp-xhdpi")
class TodoBoardUiTest {
    @get:Rule val rule = createComposeRule()

    private val now = Instant.parse("2026-12-03T12:00:00Z")

    @Before
    fun clearPrefs() {
        val ctx = ApplicationProvider.getApplicationContext<Context>()
        ctx.getSharedPreferences("todos_calendar", Context.MODE_PRIVATE).edit().clear().commit()
        ctx.getSharedPreferences("todos_board", Context.MODE_PRIVATE).edit().clear().commit()
    }

    private class StubConnection : HubConnection {
        override val state = MutableStateFlow(ConnectionState.WaitingForNetwork)
        override val events = MutableSharedFlow<ServerEvent>()
        override fun reconnect() = Unit
        override fun send(message: JsonObject) = true
    }

    private class FakeBoardTasksApi(
        initial: List<Todo>,
        var boardRead: TodoBoardRead? = null,
    ) : TasksApi {
        var rows = initial.toMutableList()
        val patchedDone = mutableListOf<Pair<String, Boolean>>()

        override suspend fun todos(): List<Todo> = rows.toList()

        override suspend fun todoBoard(manager: String?): TodoBoardRead? = boardRead

        override suspend fun patchTodo(id: String, title: String?, notes: String?, done: Boolean?): Todo {
            if (done != null) patchedDone += id to done
            val idx = rows.indexOfFirst { it.id == id }
            val current = rows[idx]
            val updated = current.copy(
                title = title ?: current.title,
                notes = notes ?: current.notes,
                doneAt = when (done) {
                    true -> "2026-12-03T12:01:00Z"
                    false -> null
                    null -> current.doneAt
                },
            )
            rows[idx] = updated
            return updated
        }

        override suspend fun feed(conversation: String, since: String?): FeedResponse = FeedResponse()
        override suspend fun startPlan(id: String, remember: Boolean): TaskPlan = error("unused")
        override suspend fun dismissPlan(id: String): TaskPlan = error("unused")
        override suspend fun retryTask(todoId: String): Todo = error("unused")
        override suspend fun removeTask(todoId: String) = Unit
        override suspend fun route(conversation: String, todoId: String, text: String): FeedItem = error("unused")
        override suspend fun today(conversation: String): FeedItem = error("unused")
        override suspend fun mainConversation(): String? = null
        override suspend fun inboxReply(itemId: String, text: String, card: String?) = Unit
    }

    private fun storeWith(api: FakeBoardTasksApi): TasksStore {
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Unconfined)
        return TasksStore(api, StubConnection(), scope).also { it.refreshTodos() }
    }

    @Test
    fun switchBetweenListCalendarAndBoardPersistsPreferenceAndRendersKanbanAndGroups() {
        val todos = listOf(
            Todo(
                id = "t-1",
                title = "Review board PR",
                project = "apollo",
                createdAt = "2026-11-28T10:00:00Z",
                responsible = TodoResponsible(kind = "person", name = "Casey"),
                ask = TodoAsk(
                    askedAt = "2026-12-03T11:00:00Z",
                    outcome = "decide",
                    question = "Ship now?",
                    options = listOf(TodoDecisionOption(label = "Ship it")),
                ),
            ),
            Todo(
                id = "t-2",
                title = "Build docs",
                project = "apollo",
                createdAt = "2026-12-03T10:00:00Z",
            ),
        )
        val boardRead = TodoBoardRead(
            board = TodoBoardProjection(
                statusGroups = listOf(
                    TodoBoardStatusGroup(
                        key = TodoBoardSectionKey.NeedsYou,
                        totalCount = 1,
                        visibleCount = 1,
                        entries = listOf(TodoBoardEntry(todoId = TodoID("t-1"))),
                    ),
                    TodoBoardStatusGroup(
                        key = TodoBoardSectionKey.Todo,
                        totalCount = 1,
                        visibleCount = 1,
                        entries = listOf(TodoBoardEntry(todoId = TodoID("t-2"))),
                    ),
                ),
                projectGroups = listOf(
                    TodoBoardProjectGroup(
                        key = "project:apollo",
                        project = "apollo",
                        label = "Apollo",
                        todoIds = listOf(TodoID("t-1"), TodoID("t-2")),
                        counts = TodoBoardProjectCounts(total = 2, open = 2, needsYou = 1),
                    ),
                ),
                directionGroups = listOf(
                    TodoBoardDirectionGroup(
                        directionId = ConversationID("dir-1"),
                        label = "Core",
                        counts = TodoBoardDirectionCounts(needsYou = 1, total = 2),
                        todoIds = listOf(TodoID("t-1"), TodoID("t-2")),
                    ),
                ),
                counts = TodoBoardCounts(needsYou = 1, todo = 1, openTotal = 2),
            ),
        )
        val api = FakeBoardTasksApi(todos, boardRead)
        val store = storeWith(api)
        val opened = mutableListOf<String>()

        rule.setContent {
            PersonaTheme {
                val liveTodos by store.todos.collectAsState()
                TodosScreen(
                    todos = liveTodos,
                    sessions = emptyList(),
                    tasks = store,
                    onBack = null,
                    onOpenTodo = { opened += it },
                    now = now,
                )
            }
        }

        // Enter bulk select on List, then switch to Board -> bulk select exits cleanly and Decision Queue remains available.
        rule.onNodeWithTag("todos-bulk-toggle").performClick()
        rule.onNodeWithText("Board").performClick()
        rule.waitForIdle()

        val ctx = ApplicationProvider.getApplicationContext<Context>()
        assertEquals("board", ctx.getSharedPreferences("todos_calendar", Context.MODE_PRIVATE).getString("view", null))

        rule.onNodeWithTag("todos-board").assertIsDisplayed()
        rule.onNodeWithTag("todo-board-column-needs_you").assertIsDisplayed()
        rule.onNodeWithTag("todo-board-card-t-1").assertIsDisplayed()
        rule.onNodeWithTag("todos-decision-queue-open").assertIsDisplayed()

        // Tap card -> opens detail
        rule.onNodeWithTag("todo-board-card-t-1").performClick()
        assertEquals(listOf("t-1"), opened)

        // Quick done action
        rule.onNodeWithTag("todo-board-quick-done-t-1").performClick()
        rule.waitForIdle()
        assertTrue(api.patchedDone.contains("t-1" to true))

        // Switch to Project grouping
        rule.onNodeWithTag("todo-board-grouping-project").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("Apollo").assertIsDisplayed()

        // Switch to Direction grouping
        rule.onNodeWithTag("todo-board-grouping-direction").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("Core").assertIsDisplayed()

        // Edit stale hours with invalid then valid value
        rule.onNodeWithTag("todo-board-stale-hours").performClick()
        rule.waitForIdle()
        val hoursInput = hasSetTextAction() and hasAnyAncestor(isDialog())
        rule.onNode(hoursInput).performTextClearance()
        rule.onNode(hoursInput).performTextInput("0")
        rule.onNodeWithText("Enter a positive number of hours").assertIsDisplayed()
        rule.onNode(hoursInput).performTextClearance()
        rule.onNode(hoursInput).performTextInput("24")
        rule.onNodeWithText("Apply").performClick()
        rule.waitForIdle()
        assertEquals("24", ctx.getSharedPreferences("todos_board", Context.MODE_PRIVATE).getString("stale_hours", null))
    }

    @Test
    fun legacyHubWithoutServerBoardDegradesGracefully() {
        val todos = listOf(
            Todo(id = "t-legacy", title = "Legacy item", project = "zeta", createdAt = "2026-12-03T10:00:00Z"),
        )
        val api = FakeBoardTasksApi(todos, boardRead = null)
        val store = storeWith(api)

        rule.setContent {
            PersonaTheme {
                val liveTodos by store.todos.collectAsState()
                TodosScreen(
                    todos = liveTodos,
                    sessions = emptyList(),
                    tasks = store,
                    onBack = null,
                    onOpenTodo = {},
                    now = now,
                )
            }
        }

        rule.onNodeWithText("Board").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("todos-board").assertIsDisplayed()
        rule.onNodeWithTag("todo-board-kanban").performScrollToKey("todo")
        rule.onNodeWithTag("todo-board-card-t-legacy").assertIsDisplayed()

        // Project fallback still groups by todo.project
        rule.onNodeWithTag("todo-board-grouping-project").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("zeta").assertIsDisplayed()
    }
}
