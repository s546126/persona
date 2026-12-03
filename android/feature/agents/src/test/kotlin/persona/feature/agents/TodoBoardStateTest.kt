package persona.feature.agents

import java.time.Instant
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.Direction
import persona.core.contracts.DirectionTask
import persona.core.contracts.DirectionTree
import persona.core.contracts.Session
import persona.core.contracts.Supervision
import persona.core.contracts.TaskProgress
import persona.core.contracts.Todo
import persona.core.contracts.TodoAgent
import persona.core.contracts.TodoResponsible
import persona.core.contracts.generated.ConversationID
import persona.core.contracts.generated.TodoBoardCounts
import persona.core.contracts.generated.TodoBoardDirectionCounts
import persona.core.contracts.generated.TodoBoardDirectionGroup
import persona.core.contracts.generated.TodoBoardEntry
import persona.core.contracts.generated.TodoBoardProjectCounts
import persona.core.contracts.generated.TodoBoardProjectGroup
import persona.core.contracts.generated.TodoBoardProjection
import persona.core.contracts.generated.TodoBoardRead
import persona.core.contracts.generated.TodoBoardRepository
import persona.core.contracts.generated.TodoBoardSectionKey
import persona.core.contracts.generated.TodoBoardStatusGroup
import persona.core.contracts.generated.TodoChildSummary
import persona.core.contracts.generated.TodoID
import persona.core.contracts.generated.TodoRepositoryID
import persona.core.domain.tasks.projectTodos

class TodoBoardStateTest {
    private val now = Instant.parse("2026-12-03T12:00:00Z")

    @Test
    fun parseBoardStaleHoursValidatesPositiveFiniteValues() {
        assertEquals(72.0, parseBoardStaleHours("72"))
        assertEquals(12.5, parseBoardStaleHours(" 12.5 "))
        assertNull(parseBoardStaleHours(""))
        assertNull(parseBoardStaleHours("0"))
        assertNull(parseBoardStaleHours("-4"))
        assertNull(parseBoardStaleHours("abc"))
        assertNull(parseBoardStaleHours("NaN"))
        assertEquals("72", formatBoardHours(72.0))
        assertEquals("12.5", formatBoardHours(12.5))
    }

    @Test
    fun resolveTodoBoardProjectionSelectsDefaultAndNamedManagerWithoutFallingBackToMerged() {
        val merged = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 5))
        val defaultAssistant = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 3))
        val mgrA = TodoBoardProjection(counts = TodoBoardCounts(openTotal = 2))
        val multiManagerRead = TodoBoardRead(
            board = merged,
            boardsByManager = mapOf("assistant" to defaultAssistant, "mgr-a" to mgrA),
        )
        // Multi-manager hub: default assistant (choice.manager == null, assistant.id == "assistant")
        // resolves its own scoped projection and never falls back to the merged multi-manager board.
        assertEquals(3, resolveTodoBoardProjection(multiManagerRead, "assistant")?.counts?.openTotal)
        assertEquals(2, resolveTodoBoardProjection(multiManagerRead, "mgr-a")?.counts?.openTotal)
        assertNull(resolveTodoBoardProjection(multiManagerRead, "other"))
        assertNull(resolveTodoBoardProjection(multiManagerRead, null))

        // Single-manager hub (boardsByManager absent) uses read.board directly.
        val singleManagerRead = TodoBoardRead(board = merged, boardsByManager = null)
        assertEquals(5, resolveTodoBoardProjection(singleManagerRead, "assistant")?.counts?.openTotal)
        assertNull(resolveTodoBoardProjection(null, "assistant"))
    }

    @Test
    fun offsetRfc3339TimestampsParseForLatestProgressAndStaleness() {
        val recentOffsetTodo = Todo(
            id = "todo_offset_recent",
            title = "Local zone progress",
            createdAt = "2026-11-20T08:00:00+08:00",
            supervision = Supervision(
                supervisor = "main",
                // 2026-12-03T19:30:00+08:00 == 2026-12-03T11:30:00Z (30 min before now)
                progress = TaskProgress(at = "2026-12-03T19:30:00+08:00", line = "Fresh local report"),
            ),
        )
        val staleOffsetTodo = Todo(
            id = "todo_offset_stale",
            title = "Negative offset stale session",
            createdAt = "2026-11-20T08:00:00-05:00",
            agents = listOf(TodoAgent(machineId = "m1", sessionId = "s-offset", title = "Worker")),
        )
        val staleSession = Session(
            machineId = "m1",
            sessionId = "s-offset",
            title = "Worker",
            status = "working",
            // 2026-11-29T07:00:00-05:00 == 2026-11-29T12:00:00Z (96h before now -> stale under 72h)
            updatedAt = "2026-11-29T07:00:00-05:00",
            lastText = "Old checkpoint",
        )
        val all = listOf(recentOffsetTodo, staleOffsetTodo)
        val projection = projectTodos(
            all,
            { if (it == staleSession.key) staleSession else null },
            now.toEpochMilli(),
            zone = ZoneOffset.UTC,
        )

        val snapshot = buildTodoBoardSnapshot(
            allTodos = all,
            visibleTodos = all,
            serverBoard = null,
            projection = projection,
            directions = null,
            sessionLookup = { if (it == staleSession.key) staleSession else null },
            now = now,
            staleHours = 72.0,
            showClosed = false,
            seenOn = false,
            noProjectLabel = "No project",
            uncategorizedLabel = "Uncategorized",
            parentFallbackLabel = "Parent goal",
        )
        val cards = snapshot.statusColumns.flatMap { it.cards }.associateBy { it.todo.id }
        val recentCard = cards.getValue("todo_offset_recent")
        assertEquals("Fresh local report", recentCard.progress?.text)
        assertEquals(Instant.parse("2026-12-03T11:30:00Z"), recentCard.progress?.at)
        assertFalse(recentCard.stale)

        val staleCard = cards.getValue("todo_offset_stale")
        assertEquals("Old checkpoint", staleCard.progress?.text)
        assertEquals(Instant.parse("2026-11-29T12:00:00Z"), staleCard.progress?.at)
        assertTrue(staleCard.stale)
    }

    @Test
    fun serverBoardDrivesStatusColumnsProjectAndDirectionGroupsWithFolding() {
        val parent = Todo(
            id = "todo_parent",
            title = "Ship Wave 1",
            createdAt = "2026-11-28T10:00:00Z",
            project = "apollo",
            supervision = Supervision(
                supervisor = "main",
                progress = TaskProgress(at = "2026-12-03T11:00:00Z", line = "Almost ready"),
            ),
        )
        val foldedChild = Todo(
            id = "todo_child_hidden",
            title = "Internal subtask",
            partOf = "todo_parent",
            createdAt = "2026-12-01T10:00:00Z",
        )
        val staleExternal = Todo(
            id = "todo_stale",
            title = "External review",
            notes = "Waiting on vendor sign-off\nSecond line",
            createdAt = "2026-11-25T10:00:00Z",
            updatedAt = "2026-11-26T10:00:00Z",
            responsible = TodoResponsible(kind = "person", name = "Taylor"),
        )
        val doneRow = Todo(
            id = "todo_done",
            title = "Merged PR",
            createdAt = "2026-12-01T10:00:00Z",
            doneAt = "2026-12-02T10:00:00Z",
        )
        val all = listOf(parent, foldedChild, staleExternal, doneRow)
        val serverBoard = TodoBoardProjection(
            statusGroups = listOf(
                TodoBoardStatusGroup(
                    key = TodoBoardSectionKey.NeedsYou,
                    totalCount = 1,
                    visibleCount = 1,
                    entries = listOf(TodoBoardEntry(todoId = TodoID("todo_stale"))),
                ),
                TodoBoardStatusGroup(
                    key = TodoBoardSectionKey.InProgress,
                    totalCount = 2,
                    visibleCount = 1,
                    entries = listOf(
                        TodoBoardEntry(
                            todoId = TodoID("todo_parent"),
                            foldedChildIds = listOf(TodoID("todo_child_hidden")),
                            childSummary = TodoChildSummary(total = 2, open = 1, needsYou = 0, working = 1, done = 1),
                        ),
                    ),
                ),
                TodoBoardStatusGroup(
                    key = TodoBoardSectionKey.Done,
                    totalCount = 1,
                    visibleCount = 1,
                    entries = listOf(TodoBoardEntry(todoId = TodoID("todo_done"))),
                ),
            ),
            directionGroups = listOf(
                TodoBoardDirectionGroup(
                    directionId = ConversationID("dir-1"),
                    label = "Mobile",
                    counts = TodoBoardDirectionCounts(needsYou = 0, inProgress = 1, total = 1),
                    todoIds = listOf(TodoID("todo_parent")),
                ),
                TodoBoardDirectionGroup(
                    directionId = ConversationID(""),
                    label = "",
                    counts = TodoBoardDirectionCounts(needsYou = 1, total = 1),
                    todoIds = listOf(TodoID("todo_stale")),
                ),
            ),
            projectGroups = listOf(
                TodoBoardProjectGroup(
                    key = "direction:dir-1/project:apollo",
                    project = "apollo",
                    label = "Apollo",
                    todoIds = listOf(TodoID("todo_parent")),
                    counts = TodoBoardProjectCounts(total = 1, open = 1, needsYou = 0),
                ),
                TodoBoardProjectGroup(
                    key = "direction:/repositories/repo-1",
                    repositories = listOf(TodoBoardRepository(TodoRepositoryID("repo-1"), "nwverse/persona")),
                    todoIds = listOf(TodoID("todo_stale")),
                    counts = TodoBoardProjectCounts(total = 1, open = 1, needsYou = 1),
                ),
            ),
            counts = TodoBoardCounts(needsYou = 1, inProgress = 1, done = 1, openTotal = 2),
        )
        val projection = projectTodos(all, { null }, now.toEpochMilli(), zone = ZoneOffset.UTC)

        val snapshot = buildTodoBoardSnapshot(
            allTodos = all,
            visibleTodos = all,
            serverBoard = serverBoard,
            projection = projection,
            directions = null,
            sessionLookup = { null },
            now = now,
            staleHours = 72.0,
            showClosed = false,
            seenOn = true,
            noProjectLabel = "No project",
            uncategorizedLabel = "Uncategorized",
            parentFallbackLabel = "Parent goal",
        )

        assertTrue(snapshot.usingServerBoard)
        assertEquals(2, snapshot.openTotal)
        assertEquals(1, snapshot.needsYouCount)
        assertEquals(BOARD_OPEN_SECTION_ORDER.size, snapshot.statusColumns.size)

        val inProgressCol = snapshot.statusColumns.first { it.key == TodoBoardSectionKey.InProgress }
        assertEquals(2, inProgressCol.totalCount)
        assertEquals(1, inProgressCol.visibleCount)
        assertEquals(listOf("todo_parent"), inProgressCol.cards.map { it.todo.id })
        assertEquals(2, inProgressCol.cards.first().childSummary?.total)
        assertEquals("Almost ready", inProgressCol.cards.first().progress?.text)
        assertFalse(inProgressCol.cards.first().stale)

        val needsYouCol = snapshot.statusColumns.first { it.key == TodoBoardSectionKey.NeedsYou }
        assertEquals(listOf("todo_stale"), needsYouCol.cards.map { it.todo.id })
        assertTrue(needsYouCol.cards.first().waiting)
        assertTrue(needsYouCol.cards.first().stale)
        assertEquals("Taylor", needsYouCol.cards.first().responsible)
        assertEquals("Waiting on vendor sign-off", needsYouCol.cards.first().progress?.text)

        assertEquals(listOf("Apollo", "nwverse/persona"), snapshot.projectGroups.map { it.name })
        assertEquals(listOf("Mobile", "Uncategorized"), snapshot.directionGroups.map { it.name })
    }

    @Test
    fun legacyHubFallbackBuildsColumnsProjectsDirectionsAndParentGoal() {
        val parent = Todo(
            id = "todo_a1b2c3d4",
            title = "Parent Epic",
            createdAt = "2026-12-03T10:00:00Z",
            project = "alpha",
        )
        val child = Todo(
            id = "todo_child",
            title = "Subtask",
            partOf = "todo_a1b2c3d4",
            createdAt = "2026-12-03T11:00:00Z",
            agents = listOf(TodoAgent(machineId = "m1", sessionId = "s1", title = "Builder")),
        )
        val session = Session(
            machineId = "m1",
            sessionId = "s1",
            title = "Builder",
            status = "working",
            updatedAt = "2026-12-03T11:55:00Z",
            lastText = "Running unit tests",
        )
        val directions = DirectionTree(
            directions = listOf(
                Direction(
                    id = "dir-core",
                    name = "Core",
                    tasks = listOf(DirectionTask(id = "todo_a1b2c3d4")),
                ),
            ),
        )
        val all = listOf(parent, child)
        val projection = projectTodos(all, { if (it == session.key) session else null }, now.toEpochMilli(), zone = ZoneOffset.UTC)

        val snapshot = buildTodoBoardSnapshot(
            allTodos = all,
            visibleTodos = all,
            serverBoard = null,
            projection = projection,
            directions = directions,
            sessionLookup = { if (it == session.key) session else null },
            now = now,
            staleHours = 72.0,
            showClosed = true,
            seenOn = false,
            noProjectLabel = "No project",
            uncategorizedLabel = "Uncategorized",
            parentFallbackLabel = "Parent goal",
        )

        assertFalse(snapshot.usingServerBoard)
        assertEquals(BOARD_OPEN_SECTION_ORDER.size + BOARD_CLOSED_SECTION_ORDER.size, snapshot.statusColumns.size)
        val workingCol = snapshot.statusColumns.first { it.key == TodoBoardSectionKey.InProgress }
        assertTrue("todo_child" in workingCol.cards.map { it.todo.id })
        val childCard = workingCol.cards.first { it.todo.id == "todo_child" }
        assertEquals("Builder", childCard.responsible)
        assertEquals("Running unit tests", childCard.progress?.text)
        assertNotNull(childCard.parentGoal)
        assertEquals("Parent Epic", childCard.parentGoal?.title)
        assertTrue(childCard.parentGoal?.loaded == true)

        assertEquals(listOf("alpha", "No project"), snapshot.projectGroups.map { it.name })
        assertEquals(listOf("Core", "Uncategorized"), snapshot.directionGroups.map { it.name })
    }
}
