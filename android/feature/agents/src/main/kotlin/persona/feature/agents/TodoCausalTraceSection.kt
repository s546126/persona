package persona.feature.agents

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import persona.core.contracts.TodoCausalTraceEvent
import persona.core.contracts.parseTime
import persona.core.contracts.safeCausalTraceUrl
import persona.core.designsystem.JButton
import persona.core.designsystem.JButtonKind
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.JCard
import persona.core.designsystem.JDivider
import persona.core.designsystem.JIcon
import persona.core.designsystem.JSpinner
import persona.core.designsystem.JTag
import persona.core.designsystem.JTextButton
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Status
import persona.core.designsystem.Tokens
import persona.core.designsystem.Tone
import persona.core.designsystem.foldToggle
import persona.core.designsystem.icons.PersonaIcons
import persona.core.domain.tasks.TodoCausalTraceSource

/**
 * Lazy on-demand causal audit trace state holder for [TodoDetailScreen], aligned with Web `TodoCausalTraceSection.tsx`:
 * - Starts collapsed with zero network requests until expanded.
 * - Switching `todoId` or `manager` resets state and ignores any late in-flight reply.
 * - Gracefully degrades on older hubs (`null` returned for 404/409).
 */
@Stable
internal class TodoCausalTraceState(
    private val source: TodoCausalTraceSource?,
) {
    val hasSource: Boolean get() = source != null

    var expanded by mutableStateOf(false)
        private set
    var loading by mutableStateOf(false)
        private set
    var unsupported by mutableStateOf(false)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    var events by mutableStateOf<List<TodoCausalTraceEvent>?>(null)
        private set
    var expandedEventIds by mutableStateOf<Set<String>>(emptySet())
        private set

    private var activeTodoId: String = ""
    private var activeManager: String? = null
    private var generation: Long = 0L

    fun select(todoId: String, manager: String?) {
        if (todoId == activeTodoId && manager == activeManager) return
        activeTodoId = todoId
        activeManager = manager
        generation++
        expanded = false
        loading = false
        unsupported = false
        error = null
        events = null
        expandedEventIds = emptySet()
    }

    fun reset() {
        activeTodoId = ""
        activeManager = null
        generation++
        expanded = false
        loading = false
        unsupported = false
        error = null
        events = null
        expandedEventIds = emptySet()
    }

    fun toggle(scope: CoroutineScope) {
        val next = !expanded
        expanded = next
        if (next && events == null && !loading && !unsupported) {
            scope.launch { load() }
        }
    }

    fun toggleEventDetails(eventId: String) {
        expandedEventIds = if (eventId in expandedEventIds) {
            expandedEventIds - eventId
        } else {
            expandedEventIds + eventId
        }
    }

    suspend fun load() {
        val api = source ?: return
        if (activeTodoId.isBlank()) return
        val expectedGen = ++generation
        val todoId = activeTodoId
        val manager = activeManager
        loading = true
        error = null
        try {
            val response = api.causalTrace(todoId, manager)
            if (generation != expectedGen) return
            if (response == null) {
                unsupported = true
                events = null
            } else {
                unsupported = false
                events = response.events
            }
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (e: Exception) {
            if (generation != expectedGen) return
            error = e.message?.takeIf(String::isNotBlank) ?: e::class.java.simpleName
        } finally {
            if (generation == expectedGen) {
                loading = false
            }
        }
    }
}

/** Lazy-loaded causal audit trace disclosure for [TodoDetailScreen]. */
internal fun LazyListScope.todoCausalTraceSection(
    state: TodoCausalTraceState,
    scope: CoroutineScope,
) {
    if (!state.hasSource) return
    item(key = "todo-causal-trace") {
        TodoCausalTraceCard(state = state, scope = scope)
    }
}

@Composable
private fun TodoCausalTraceCard(
    state: TodoCausalTraceState,
    scope: CoroutineScope,
) {
    val palette = PersonaTheme.palette
    val uriHandler = LocalUriHandler.current

    JCard(Modifier.fillMaxWidth().testTag("todo-causal-trace-section")) {
        Column(modifier = Modifier.padding(Tokens.Space.m)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .foldToggle(open = state.expanded) { state.toggle(scope) }
                    .testTag("todo-causal-trace-toggle"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
            ) {
                JIcon(
                    icon = if (state.expanded) PersonaIcons.expand else PersonaIcons.disclosure,
                    contentDescription = null,
                    size = Tokens.Space.l,
                    tint = palette.ink3,
                )
                Text(
                    text = stringResource(R.string.agents_todo_causal_trace_title),
                    style = PersonaTheme.type.headline,
                    color = palette.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                state.events?.let { list ->
                    JTag(
                        text = list.size.toString(),
                        modifier = Modifier.testTag("todo-causal-trace-count"),
                    )
                }
                if (state.expanded && !state.unsupported) {
                    JTextButton(
                        text = stringResource(R.string.agents_todo_causal_trace_refresh),
                        onClick = { scope.launch { state.load() } },
                        enabled = !state.loading,
                        modifier = Modifier.testTag("todo-causal-trace-refresh"),
                    )
                }
            }

            if (state.expanded) {
                JDivider(Modifier.padding(vertical = Tokens.Space.s))
                when {
                    state.loading && state.events == null -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                            modifier = Modifier
                                .padding(vertical = Tokens.Space.xs)
                                .testTag("todo-causal-trace-loading"),
                        ) {
                            JSpinner(modifier = Modifier.size(Tokens.Size.markS))
                            Text(
                                text = stringResource(R.string.agents_todo_causal_trace_loading),
                                style = PersonaTheme.type.caption,
                                color = palette.ink3,
                            )
                        }
                    }
                    state.unsupported -> {
                        Text(
                            text = stringResource(R.string.agents_todo_causal_trace_unavailable),
                            style = PersonaTheme.type.caption,
                            color = palette.ink3,
                            modifier = Modifier
                                .padding(vertical = Tokens.Space.xs)
                                .testTag("todo-causal-trace-unavailable"),
                        )
                    }
                    state.error != null -> {
                        Column(
                            verticalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                            modifier = Modifier.testTag("todo-causal-trace-error"),
                        ) {
                            Text(
                                text = stringResource(R.string.agents_todo_causal_trace_failed, state.error.orEmpty()),
                                style = PersonaTheme.type.caption,
                                color = palette.danger.text,
                            )
                            JButton(
                                text = stringResource(R.string.agents_todo_causal_trace_retry),
                                onClick = { scope.launch { state.load() } },
                                kind = JButtonKind.Secondary,
                                size = JButtonSize.Small,
                                icon = PersonaIcons.retry,
                                modifier = Modifier.testTag("todo-causal-trace-retry"),
                            )
                        }
                    }
                    state.events.isNullOrEmpty() -> {
                        Text(
                            text = stringResource(R.string.agents_todo_causal_trace_empty),
                            style = PersonaTheme.type.caption,
                            color = palette.ink3,
                            modifier = Modifier
                                .padding(vertical = Tokens.Space.xs)
                                .testTag("todo-causal-trace-empty"),
                        )
                    }
                    else -> {
                        val list = state.events.orEmpty()
                        Column(
                            verticalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                            modifier = Modifier.testTag("todo-causal-trace-list"),
                        ) {
                            list.forEachIndexed { index, ev ->
                                val eventKey = ev.id.ifBlank { "ev-$index" }
                                CausalTraceEventRow(
                                    event = ev,
                                    eventKey = eventKey,
                                    detailsExpanded = eventKey in state.expandedEventIds,
                                    onToggleDetails = { state.toggleEventDetails(eventKey) },
                                    onOpenUrl = { url -> val _ = runCatching { uriHandler.openUri(url) } },
                                )
                                if (index < list.lastIndex) {
                                    JDivider()
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun CausalTraceEventRow(
    event: TodoCausalTraceEvent,
    eventKey: String,
    detailsExpanded: Boolean,
    onToggleDetails: () -> Unit,
    onOpenUrl: (String) -> Unit,
) {
    val palette = PersonaTheme.palette
    val safeUrl = safeCausalTraceUrl(event.url)
    val dotColor = when (event.category.lowercase()) {
        "blocker" -> palette.needsYou.dot
        "recovery" -> palette.working.dot
        "pr" -> palette.positive
        "review", "supervision" -> palette.accent
        else -> palette.ink3
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onToggleDetails)
            .padding(vertical = Tokens.Space.xxs)
            .testTag("todo-causal-trace-event-$eventKey"),
        verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
        ) {
            Box(
                modifier = Modifier
                    .size(Tokens.Size.dotS)
                    .clip(CircleShape)
                    .background(dotColor),
            )
            CausalTraceCategoryTag(event.category)
            Text(
                text = formatCausalTraceTime(event.at),
                style = PersonaTheme.type.micro,
                color = palette.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            JIcon(
                icon = if (detailsExpanded) PersonaIcons.expand else PersonaIcons.disclosure,
                contentDescription = null,
                size = Tokens.Size.markS,
                tint = palette.ink3,
            )
        }

        Text(
            text = event.summary,
            style = PersonaTheme.type.body,
            color = palette.ink,
        )

        if (detailsExpanded) {
            Column(
                verticalArrangement = Arrangement.spacedBy(Tokens.Space.xxs),
                modifier = Modifier
                    .padding(start = Tokens.Space.l)
                    .testTag("todo-causal-trace-details-$eventKey"),
            ) {
                if (event.kind.isNotBlank()) {
                    Text(
                        text = stringResource(R.string.agents_todo_causal_trace_kind, event.kind),
                        style = PersonaTheme.type.micro,
                        color = palette.ink2,
                    )
                }
                val refText = event.ref?.trim().orEmpty()
                if (refText.isNotEmpty() && safeUrl == null) {
                    Text(
                        text = stringResource(R.string.agents_todo_causal_trace_ref, refText),
                        style = PersonaTheme.type.micro,
                        color = palette.ink3,
                    )
                }
                if (event.at.isNotBlank()) {
                    Text(
                        text = event.at,
                        style = PersonaTheme.type.micro,
                        color = palette.ink3,
                    )
                }
            }
        }

        if (safeUrl != null) {
            val linkLabel = event.ref?.trim()?.takeIf(String::isNotEmpty)
                ?: stringResource(R.string.agents_todo_causal_trace_open_link)
            JButton(
                text = linkLabel,
                onClick = { onOpenUrl(safeUrl) },
                kind = JButtonKind.Quiet,
                size = JButtonSize.Small,
                icon = PersonaIcons.openExternal,
                modifier = Modifier.testTag("todo-causal-trace-link-$eventKey"),
            )
        }
    }
}

@Composable
private fun CausalTraceCategoryTag(category: String) {
    when (category.lowercase()) {
        "lifecycle" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_lifecycle))
        "queue" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_queue))
        "blocker" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_blocker), status = Status.NeedsYou)
        "recovery" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_recovery), status = Status.Working)
        "review" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_review), tone = Tone.Caution)
        "supervision" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_supervision), tone = Tone.Caution)
        "pr" -> JTag(stringResource(R.string.agents_todo_causal_trace_cat_pr), tone = Tone.Positive)
        else -> JTag(category)
    }
}

internal fun formatCausalTraceTime(raw: String, zone: ZoneId = ZoneId.systemDefault(), locale: Locale = Locale.getDefault()): String {
    val instant = parseTime(raw) ?: return raw
    return DateTimeFormatter.ofPattern("MMM d, HH:mm", locale)
        .withZone(zone)
        .format(instant)
}
