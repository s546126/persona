package persona.feature.agents

import android.text.format.DateFormat
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.style.TextOverflow
import java.time.DayOfWeek
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.launch
import persona.core.contracts.Todo
import persona.core.designsystem.ContentTokens
import persona.core.designsystem.Haptic
import persona.core.designsystem.JAction
import persona.core.designsystem.JActionSheet
import persona.core.designsystem.JBottomBar
import persona.core.designsystem.JButton
import persona.core.designsystem.JButtonKind
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.JDatePickerDialog
import persona.core.designsystem.JDialog
import persona.core.designsystem.JIcon
import persona.core.designsystem.JLinearProgress
import persona.core.designsystem.JTextButton
import persona.core.designsystem.LocalAppFeedback
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Tokens
import persona.core.designsystem.Tone
import persona.core.designsystem.icons.PersonaIcons
import persona.core.designsystem.rememberHaptics
import persona.core.domain.tasks.TodoBulkAction
import persona.core.domain.tasks.bulkDuePresets

/**
 * Row checkbox shown in place of the circular completion tick while bulk selection mode is active
 * (mirrors Web `BulkBox`: filled accent when selected, filled danger with X when the last bulk call failed).
 */
@Composable
internal fun TodoBulkCheckBox(
    selected: Boolean,
    failed: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = PersonaTheme.palette
    val shape = PersonaTheme.shapes.chipShape
    val fill = when {
        failed -> palette.danger.dot
        selected -> palette.accent
        else -> palette.surface
    }
    val stroke = when {
        failed -> palette.danger.dot
        selected -> palette.accent
        else -> palette.ink3
    }
    Box(
        modifier
            .size(Tokens.Space.Standard.xl)
            .clip(shape)
            .clickable(role = Role.Checkbox, onClick = onToggle)
            .semantics { toggleableState = ToggleableState(selected) }
            .testTag("todo-bulk-check"),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier
                .size(ContentTokens.statusIcon)
                .clip(shape)
                .background(fill)
                .border(ContentTokens.optionOutline, stroke, shape),
            contentAlignment = Alignment.Center,
        ) {
            if (failed || selected) {
                JIcon(
                    if (failed) PersonaIcons.close else PersonaIcons.done,
                    contentDescription = null,
                    size = Tokens.Space.m,
                    tint = palette.onAction,
                )
            }
        }
    }
}

/** Per-row inline failure explanation rendered directly under a failed row's title (mirrors Web `BulkError`). */
@Composable
internal fun TodoBulkErrorLine(todoId: String, error: String, modifier: Modifier = Modifier) {
    val palette = PersonaTheme.palette
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = Tokens.Space.xxl)
            .testTag("todo-bulk-error-$todoId"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        JIcon(PersonaIcons.error, null, size = Tokens.Space.m, tint = palette.danger.text)
        Text(
            error,
            style = PersonaTheme.type.caption,
            color = palette.danger.text,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}

/** Per-section "Select all" / "Deselect all" header button while selecting (mirrors Web `BulkSectionToggle`). */
@Composable
internal fun TodoBulkSectionToggle(
    sectionTag: String,
    sectionName: String,
    ids: List<String>,
    bulk: TodoBulkState,
) {
    if (!bulk.selecting || ids.isEmpty()) return
    val state = bulk.sectionState(ids)
    val label = stringResource(
        if (state == ToggleableState.On) R.string.agents_todo_bulk_deselect_all
        else R.string.agents_todo_bulk_select_all,
    )
    val accessibilityLabel = stringResource(R.string.agents_todo_bulk_section_action, label, sectionName)
    JTextButton(
        text = label,
        onClick = { bulk.toggleMany(ids) },
        enabled = !bulk.busy,
        modifier = Modifier
            .semantics { contentDescription = accessibilityLabel }
            .testTag("todo-bulk-section-$sectionTag"),
    )
}

/**
 * Bottom bulk action bar shown while selecting multiple to-dos (aligned with Web `TodoBulkBar`):
 * displays selection count / batch progress / failed+Retry / completed+Undo, Select All,
 * Complete, Due date (Today / Tomorrow / Next week / Pick date / Clear), Priority, Delete (with confirmation), and Done.
 */
@Composable
internal fun TodoBulkBar(
    bulk: TodoBulkState,
    todos: List<Todo>,
    visibleIds: List<String>,
    isOpen: (Todo) -> Boolean,
    now: Instant,
    zone: ZoneId,
    firstDayOfWeek: DayOfWeek,
    onError: (String) -> Unit,
) {
    if (!bulk.selecting) return
    val scope = rememberCoroutineScope()
    val res = agentResources()
    val feedback = LocalAppFeedback.current
    val haptics = rememberHaptics()
    val locale = LocalConfiguration.current.locales[0]

    var dueSheetOpen by remember { mutableStateOf(false) }
    var pickingDate by remember { mutableStateOf(false) }
    var prioritySheetOpen by remember { mutableStateOf(false) }
    var confirmingDelete by remember { mutableStateOf(false) }

    val barDescription = stringResource(R.string.agents_todo_bulk_bar)
    val concernMsg = stringResource(R.string.agents_todo_bulk_concern)
    val fallbackError = stringResource(R.string.agents_todo_bulk_action_failed, "")

    fun notifyOutcome(outcome: TodoBulkRunOutcome?) {
        if (outcome == null) return
        if (outcome.succeededCount > 0 && outcome.failedCount == 0) {
            haptics(Haptic.Success)
        }
        when (outcome.action) {
            TodoBulkAction.Delete -> if (outcome.succeededCount > 0) {
                feedback?.notice(res.getQuantityString(R.plurals.agents_todo_bulk_deleted, outcome.succeededCount, outcome.succeededCount))
            }
            is TodoBulkAction.SetDue -> if (outcome.succeededCount > 0 && outcome.failedCount == 0) {
                feedback?.notice(res.getQuantityString(R.plurals.agents_todo_bulk_due_saved, outcome.succeededCount, outcome.succeededCount))
            }
            is TodoBulkAction.SetPriority -> if (outcome.succeededCount > 0 && outcome.failedCount == 0) {
                feedback?.notice(res.getQuantityString(R.plurals.agents_todo_bulk_priority_saved, outcome.succeededCount, outcome.succeededCount))
            }
            TodoBulkAction.Complete -> Unit
        }
    }

    JBottomBar(
        modifier = Modifier
            .semantics { contentDescription = barDescription }
            .testTag("todos-bulk-bar"),
    ) {
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
        ) {
            TodoBulkStatusRow(
                bulk = bulk,
                visibleIds = visibleIds,
                onRetry = {
                    scope.launch {
                        notifyOutcome(bulk.retryFailed(todos, isOpen, zone, concernMsg, fallbackError, scope))
                    }
                },
                onUndo = {
                    scope.launch {
                        val err = bulk.undoLastComplete { todos }
                        if (!err.isNullOrBlank()) {
                            onError(res.getString(R.string.agents_todo_bulk_action_failed, err))
                        }
                    }
                },
            )
            bulk.progress?.let { p ->
                val ratio = if (p.total > 0) p.done.toFloat() / p.total.toFloat() else null
                JLinearProgress(progress = ratio, modifier = Modifier.fillMaxWidth().testTag("todos-bulk-progress"))
            }
            TodoBulkActionsRow(
                bulk = bulk,
                onComplete = {
                    scope.launch {
                        notifyOutcome(bulk.runComplete(todos, isOpen, concernMsg, fallbackError, scope))
                    }
                },
                onDue = { dueSheetOpen = true },
                onPriority = { prioritySheetOpen = true },
                onDelete = { confirmingDelete = true },
            )
        }
    }

    if (dueSheetOpen) {
        val presets = remember(now, zone, firstDayOfWeek) { bulkDuePresets(now, zone, firstDayOfWeek) }
        val weekdayFormat = remember(locale) {
            DateTimeFormatter.ofPattern(DateFormat.getBestDateTimePattern(locale, "EEE"), locale)
        }
        fun applyDue(day: LocalDate?) {
            dueSheetOpen = false
            scope.launch {
                notifyOutcome(bulk.runSetDue(day, todos, zone, fallbackError))
            }
        }
        JActionSheet(
            actions = listOf(
                JAction(
                    label = stringResource(R.string.agents_todo_bulk_due_today),
                    subtitle = weekdayFormat.format(presets.today),
                    icon = PersonaIcons.calendarView,
                    onClick = { applyDue(presets.today) },
                ),
                JAction(
                    label = stringResource(R.string.agents_todo_bulk_due_tomorrow),
                    subtitle = weekdayFormat.format(presets.tomorrow),
                    icon = PersonaIcons.calendarView,
                    onClick = { applyDue(presets.tomorrow) },
                ),
                JAction(
                    label = stringResource(R.string.agents_todo_bulk_due_next_week),
                    subtitle = weekdayFormat.format(presets.nextWeek),
                    icon = PersonaIcons.calendarView,
                    onClick = { applyDue(presets.nextWeek) },
                ),
                JAction(
                    label = stringResource(R.string.agents_todo_bulk_due_pick),
                    icon = PersonaIcons.calendarView,
                    onClick = {
                        dueSheetOpen = false
                        pickingDate = true
                    },
                ),
                JAction(
                    label = stringResource(R.string.agents_todo_bulk_due_none),
                    icon = PersonaIcons.close,
                    separatorBefore = true,
                    onClick = { applyDue(null) },
                ),
            ),
            onDismiss = { dueSheetOpen = false },
            title = stringResource(R.string.agents_todo_bulk_due),
        )
    }

    if (pickingDate) {
        JDatePickerDialog(
            initial = now.atZone(zone).toLocalDate(),
            onPick = { picked ->
                pickingDate = false
                scope.launch {
                    notifyOutcome(bulk.runSetDue(picked, todos, zone, fallbackError))
                }
            },
            onDismiss = { pickingDate = false },
        )
    }

    if (prioritySheetOpen) {
        fun applyPriority(value: String) {
            prioritySheetOpen = false
            scope.launch {
                notifyOutcome(bulk.runSetPriority(value, todos, fallbackError))
            }
        }
        JActionSheet(
            actions = listOf(
                JAction(stringResource(R.string.agents_todo_plan_high), icon = PersonaIcons.highPriority, onClick = { applyPriority("high") }),
                JAction(stringResource(R.string.agents_todo_plan_normal), icon = PersonaIcons.highPriority, onClick = { applyPriority("") }),
                JAction(stringResource(R.string.agents_todo_plan_low), icon = PersonaIcons.highPriority, onClick = { applyPriority("low") }),
            ),
            onDismiss = { prioritySheetOpen = false },
            title = stringResource(R.string.agents_todo_bulk_priority),
        )
    }

    if (confirmingDelete) {
        val count = bulk.selectedCount
        JDialog(
            onDismiss = { confirmingDelete = false },
            title = pluralStringResource(R.plurals.agents_todo_bulk_delete_title, count, count),
            text = pluralStringResource(R.plurals.agents_todo_bulk_delete_body, count, count),
            destructive = true,
            confirm = stringResource(R.string.agents_todo_delete_action) to {
                confirmingDelete = false
                scope.launch {
                    notifyOutcome(bulk.runDelete(todos, fallbackError))
                }
            },
            dismiss = stringResource(R.string.agents_todo_cancel) to { confirmingDelete = false },
        )
    }
}

@Composable
private fun TodoBulkStatusRow(
    bulk: TodoBulkState,
    visibleIds: List<String>,
    onRetry: () -> Unit,
    onUndo: () -> Unit,
) {
    val palette = PersonaTheme.palette
    val count = bulk.selectedCount
    val progress = bulk.progress
    val failedCount = bulk.failed.size
    val undo = bulk.undo
    val allVisibleSelected = bulk.allSelected(visibleIds)

    Row(
        modifier = Modifier.fillMaxWidth().testTag("todos-bulk-status"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        when {
            progress != null -> {
                Text(
                    stringResource(R.string.agents_todo_bulk_progress, progress.done, progress.total),
                    style = PersonaTheme.type.labelSmall,
                    color = palette.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
            }
            failedCount > 0 -> {
                Text(
                    pluralStringResource(R.plurals.agents_todo_bulk_failed, failedCount, failedCount),
                    style = PersonaTheme.type.labelSmall,
                    color = palette.danger.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                JTextButton(
                    text = stringResource(R.string.agents_todo_decisions_retry),
                    onClick = onRetry,
                    modifier = Modifier.testTag("todos-bulk-retry"),
                )
            }
            undo != null && count == 0 -> {
                Text(
                    pluralStringResource(R.plurals.agents_todo_bulk_completed, undo.count, undo.count),
                    style = PersonaTheme.type.labelSmall,
                    color = palette.positive,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                JTextButton(
                    text = stringResource(R.string.agents_todo_done_undo),
                    onClick = onUndo,
                    modifier = Modifier.testTag("todos-bulk-undo"),
                )
            }
            else -> {
                Text(
                    pluralStringResource(R.plurals.agents_todo_bulk_selected, count, count),
                    style = PersonaTheme.type.labelSmall,
                    color = palette.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (visibleIds.isNotEmpty()) {
                    JTextButton(
                        text = stringResource(
                            if (allVisibleSelected) R.string.agents_todo_bulk_deselect_all
                            else R.string.agents_todo_bulk_select_all,
                        ),
                        onClick = { bulk.toggleSelectAll(visibleIds) },
                        modifier = Modifier.testTag("todos-bulk-select-all"),
                    )
                }
            }
        }
        JTextButton(
            text = stringResource(R.string.agents_todo_bulk_exit),
            onClick = { bulk.exit() },
            enabled = !bulk.busy,
            modifier = Modifier.testTag("todos-bulk-exit"),
        )
    }
}

@Composable
private fun TodoBulkActionsRow(
    bulk: TodoBulkState,
    onComplete: () -> Unit,
    onDue: () -> Unit,
    onPriority: () -> Unit,
    onDelete: () -> Unit,
) {
    val actionsEnabled = !bulk.busy && bulk.selectedCount > 0
    Row(
        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        JButton(
            text = stringResource(R.string.agents_todo_bulk_complete),
            onClick = onComplete,
            kind = JButtonKind.Primary,
            size = JButtonSize.Small,
            icon = PersonaIcons.done,
            enabled = actionsEnabled,
            modifier = Modifier.testTag("todos-bulk-complete"),
        )
        JButton(
            text = stringResource(R.string.agents_todo_bulk_due),
            onClick = onDue,
            kind = JButtonKind.Secondary,
            size = JButtonSize.Small,
            icon = PersonaIcons.calendarView,
            enabled = actionsEnabled,
            modifier = Modifier.testTag("todos-bulk-due"),
        )
        JButton(
            text = stringResource(R.string.agents_todo_bulk_priority),
            onClick = onPriority,
            kind = JButtonKind.Secondary,
            size = JButtonSize.Small,
            icon = PersonaIcons.highPriority,
            enabled = actionsEnabled,
            modifier = Modifier.testTag("todos-bulk-priority"),
        )
        Spacer(Modifier.width(Tokens.Space.xxs))
        JButton(
            text = stringResource(R.string.agents_todo_delete_action),
            onClick = onDelete,
            kind = JButtonKind.Destructive,
            size = JButtonSize.Small,
            icon = PersonaIcons.delete,
            enabled = actionsEnabled,
            modifier = Modifier.testTag("todos-bulk-delete"),
        )
    }
}
