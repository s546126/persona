package persona.feature.agents

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import kotlinx.coroutines.CoroutineScope
import persona.core.contracts.Todo
import persona.core.designsystem.ImageViewer
import persona.core.designsystem.JButton
import persona.core.designsystem.JButtonKind
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.JCard
import persona.core.designsystem.JIcon
import persona.core.designsystem.JSectionHeader
import persona.core.designsystem.JSpinner
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Tokens
import persona.core.designsystem.icons.PersonaIcons
import persona.core.domain.tasks.TodoCausalTraceSource
import persona.core.domain.tasks.TodoImagesSource

/** Combined state holder for Battlefield B2 detail sections so [TodoDetailScreen] stays within Compose budgets. */
internal data class TodoDetailExtrasState(
    val images: TodoImagesState,
    val causalTrace: TodoCausalTraceState,
)

@Composable
internal fun rememberTodoDetailExtrasState(
    todo: Todo?,
    imagesSource: TodoImagesSource?,
    causalTraceSource: TodoCausalTraceSource?,
): TodoDetailExtrasState {
    val scope = rememberCoroutineScope()
    val images = remember(imagesSource) { TodoImagesState(imagesSource) }
    val causalTrace = remember(causalTraceSource) { TodoCausalTraceState(causalTraceSource) }

    LaunchedEffect(todo?.id, todo?.manager, todo?.images, imagesSource) {
        if (todo != null) {
            images.sync(todo, scope)
        } else {
            images.dispose()
        }
    }
    LaunchedEffect(todo?.id, todo?.manager, causalTraceSource) {
        if (todo != null) {
            causalTrace.select(todo.id, todo.manager)
        } else {
            causalTrace.reset()
        }
    }
    DisposableEffect(images) {
        onDispose { images.dispose() }
    }
    return remember(images, causalTrace) { TodoDetailExtrasState(images, causalTrace) }
}

/**
 * Persisted private to-do images section for [TodoDetailScreen], aligned with Web `TodoImages.tsx`:
 * renders horizontally scrollable thumbnails, loading/retry states, and opens full-screen [ImageViewer].
 */
internal fun LazyListScope.todoImagesSection(
    state: TodoImagesState,
    scope: CoroutineScope,
) {
    if (state.entries.isEmpty()) return
    item(key = "todo-images-header") {
        JSectionHeader(
            title = stringResource(R.string.agents_todo_images_section, state.entries.size),
            modifier = Modifier.testTag("todo-images-header"),
        )
    }
    item(key = "todo-images-card") {
        TodoImagesCard(state = state, scope = scope)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun TodoImagesCard(
    state: TodoImagesState,
    scope: CoroutineScope,
) {
    val res = LocalResources.current
    val palette = PersonaTheme.palette
    val entries = state.entries
    val readyCount = entries.count { it.state == StoredImageLoadState.Ready }
    val failedEntries = entries.mapIndexedNotNull { idx, entry ->
        if (entry.state == StoredImageLoadState.Failed) idx to entry else null
    }

    JCard(Modifier.fillMaxWidth().testTag("todo-images-section")) {
        Column(
            modifier = Modifier.padding(Tokens.Space.m),
            verticalArrangement = Arrangement.spacedBy(Tokens.Space.s),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
            ) {
                entries.forEachIndexed { index, entry ->
                    val name = entry.image.name.trim().ifEmpty {
                        stringResource(R.string.agents_todo_image_label, index + 1)
                    }
                    StoredTodoImageThumb(
                        entry = entry,
                        name = name,
                        onOpen = { state.openViewer(entry.image.id) },
                        onRetry = { state.retry(entry.image.id, scope) },
                    )
                }
            }

            if (readyCount == 0 && failedEntries.isEmpty()) {
                Text(
                    text = stringResource(R.string.agents_todo_images_loading),
                    style = PersonaTheme.type.caption,
                    color = palette.ink3,
                    modifier = Modifier.testTag("todo-images-loading"),
                )
            }

            if (failedEntries.isNotEmpty()) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                    verticalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
                ) {
                    failedEntries.forEach { (index, entry) ->
                        val name = entry.image.name.trim().ifEmpty {
                            stringResource(R.string.agents_todo_image_label, index + 1)
                        }
                        JButton(
                            text = stringResource(R.string.agents_todo_image_retry, name),
                            onClick = { state.retry(entry.image.id, scope) },
                            kind = JButtonKind.Quiet,
                            size = JButtonSize.Small,
                            icon = PersonaIcons.retry,
                            modifier = Modifier.testTag("todo-image-retry-${entry.image.id}"),
                        )
                    }
                }
            }
        }
    }

    val (viewerImages, startIndex) = remember(entries, state.viewerImageId) {
        state.readyViewerImages { n -> res.getString(R.string.agents_todo_image_label, n) }
    }
    if (startIndex >= 0 && viewerImages.isNotEmpty()) {
        ImageViewer(
            images = viewerImages,
            initialIndex = startIndex,
            onDismiss = state::closeViewer,
        )
    }
}

@Composable
private fun StoredTodoImageThumb(
    entry: StoredImageEntry,
    name: String,
    onOpen: () -> Unit,
    onRetry: () -> Unit,
) {
    val palette = PersonaTheme.palette
    val shape = RoundedCornerShape(Tokens.Radius.control)
    val openLabel = stringResource(R.string.agents_todo_image_open, name)
    val retryLabel = stringResource(R.string.agents_todo_image_retry, name)
    val borderColor = if (entry.state == StoredImageLoadState.Failed) palette.danger.dot else palette.line

    val clickModifier = when (entry.state) {
        StoredImageLoadState.Ready -> Modifier
            .clickable(role = Role.Button, onClickLabel = openLabel, onClick = onOpen)
            .semantics { contentDescription = openLabel }
        StoredImageLoadState.Failed -> Modifier
            .clickable(role = Role.Button, onClickLabel = retryLabel, onClick = onRetry)
            .semantics { contentDescription = retryLabel }
        else -> Modifier.semantics { contentDescription = name }
    }

    Box(
        modifier = Modifier
            .size(Tokens.Size.box80)
            .clip(shape)
            .background(palette.surfaceStrong)
            .border(Tokens.Size.line, borderColor, shape)
            .then(clickModifier)
            .testTag("todo-image-thumb-${entry.image.id}"),
        contentAlignment = Alignment.Center,
    ) {
        when (entry.state) {
            StoredImageLoadState.Ready -> {
                val bitmap = entry.thumbnail
                if (bitmap != null) {
                    Image(
                        bitmap = bitmap,
                        contentDescription = null,
                        modifier = Modifier.fillMaxSize(),
                        contentScale = ContentScale.Crop,
                    )
                } else {
                    JIcon(PersonaIcons.fileImage, null, size = Tokens.Size.icon, tint = palette.ink2)
                }
            }
            StoredImageLoadState.Queued, StoredImageLoadState.Loading -> {
                JSpinner(modifier = Modifier.size(Tokens.Size.iconXS))
            }
            StoredImageLoadState.Failed -> {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(Tokens.Space.xxs),
                    modifier = Modifier.padding(Tokens.Space.xs),
                ) {
                    JIcon(PersonaIcons.retry, null, size = Tokens.Size.iconXS, tint = palette.danger.text)
                    Text(
                        text = stringResource(R.string.agents_todo_image_failed_short),
                        style = PersonaTheme.type.micro,
                        color = palette.danger.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}
