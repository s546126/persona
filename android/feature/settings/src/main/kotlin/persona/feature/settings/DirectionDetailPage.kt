package persona.feature.settings

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import persona.core.contracts.api.ExternalDirectionInfo
import persona.core.contracts.api.ExternalSourcesApi
import persona.core.contracts.api.ExternalTodoInfo
import persona.core.designsystem.GroupPosition
import persona.core.designsystem.JGroupItem
import persona.core.designsystem.JListPage
import persona.core.designsystem.JLoading
import persona.core.designsystem.JNotice
import persona.core.designsystem.JRow
import persona.core.designsystem.JSectionHeader
import persona.core.designsystem.Status
import persona.core.designsystem.Tokens
import persona.core.designsystem.icons.PersonaIcons

private const val MAX_DIRECTION_TODO_PREVIEW = 5

/**
 * Direction detail view showing active to-dos for the direction and full external source bindings management
 * (aligned with `web/src/features/external-sources/DirectionDetail.tsx`).
 */
@Composable
internal fun DirectionDetailPage(
    api: ExternalSourcesApi,
    directionId: String,
    onBack: () -> Unit,
    onOpenTodo: ((String) -> Unit)? = null,
    onBindingsChanged: (() -> Unit)? = null,
    nowMillis: () -> Long = System::currentTimeMillis,
) {
    val res = LocalResources.current
    var attempt by remember { mutableIntStateOf(0) }
    var loading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var directions by remember { mutableStateOf<List<ExternalDirectionInfo>?>(null) }
    var todos by remember { mutableStateOf<List<ExternalTodoInfo>>(emptyList()) }

    LaunchedEffect(api, directionId, attempt) {
        loading = true
        error = null
        coroutineScope {
            launch {
                try {
                    directions = api.directions()
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    error = ExternalSourcesText.writeErrorText(res, e)
                } finally {
                    loading = false
                }
            }
            launch {
                todos = try {
                    api.todos()
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    emptyList()
                }
            }
        }
    }

    val direction = directions?.firstOrNull { it.id == directionId }
    val untitled = stringResource(R.string.settings_ext_src_untitled)
    val pageTitle = direction?.displayTitle?.ifBlank { untitled }
        ?: stringResource(R.string.settings_ext_src_direction_details)
    val activeTodos = remember(todos, directionId) {
        persona.core.domain.externalsources.ExternalSourcesDraft.activeTodosForDirection(todos, directionId, nowMillis())
    }
    val connectionsState = if (direction != null) {
        rememberExternalSourceConnectionsState(api, "direction", directionId)
    } else null

    BackHandler(onBack = onBack)

    JListPage(
        title = pageTitle,
        onBack = onBack,
        modifier = Modifier.testTag("direction-detail-page"),
    ) {
        if (loading && directions == null) {
            item("direction-loading") { JLoading() }
        }
        error?.let { err ->
            item("direction-error") {
                JNotice(
                    text = err,
                    status = Status.NeedsYou,
                    actionLabel = stringResource(R.string.settings_ext_src_retry),
                    onAction = { attempt++ },
                )
            }
        }
        if (directions != null && direction == null) {
            item("direction-unavailable") {
                JNotice(
                    text = stringResource(R.string.settings_ext_src_direction_unavailable),
                    modifier = Modifier.padding(top = Tokens.Space.s),
                )
            }
        }
        if (activeTodos.isNotEmpty()) {
            val previewTodos = activeTodos.take(MAX_DIRECTION_TODO_PREVIEW)
            item("direction-todos-header") {
                JSectionHeader(
                    title = stringResource(R.string.settings_ext_src_direction_active_todos, activeTodos.size),
                )
            }
            itemsIndexed(previewTodos, key = { _, td -> "dir-todo-${td.id}" }) { index, td ->
                JGroupItem(GroupPosition.of(index, previewTodos.size)) {
                    JRow(
                        title = td.title.ifBlank { untitled },
                        leadingIcon = PersonaIcons.todo,
                        onClick = onOpenTodo?.let { open -> { open(td.id) } },
                    )
                }
            }
        }
        if (direction != null && connectionsState != null) {
            externalSourceConnectionsItems(connectionsState)
        }
    }

    if (direction != null && connectionsState != null) {
        ExternalSourceConnectionsOverlays(
            api = api,
            targetKind = "direction",
            targetId = directionId,
            targetTitle = pageTitle,
            state = connectionsState,
            onChanged = onBindingsChanged,
        )
    }
}
