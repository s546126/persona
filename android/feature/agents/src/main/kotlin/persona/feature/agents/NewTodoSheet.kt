package persona.feature.agents

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import persona.core.contracts.TODO_IMAGES_FEATURE
import persona.core.contracts.TODO_IMAGE_MAX_COUNT
import persona.core.contracts.TodoImagesNotSavedException
import persona.core.designsystem.ImageViewer
import persona.core.designsystem.JButton
import persona.core.designsystem.JButtonKind
import persona.core.designsystem.JButtonSize
import persona.core.designsystem.JDialog
import persona.core.designsystem.JIcon
import persona.core.designsystem.JSheet
import persona.core.designsystem.JSpinner
import persona.core.designsystem.JTextField
import persona.core.designsystem.PersonaTheme
import persona.core.designsystem.Tokens
import persona.core.designsystem.ViewerImage
import persona.core.designsystem.icons.PersonaIcons
import persona.core.domain.tasks.TasksStore
import persona.core.domain.tasks.TodoImagesSource

/**
 * New to-do bottom sheet extracted from [TodosScreen], with gallery image picking, compression/validation
 * ([TodoImagePreparation]), staged preview/confirmed removal, and atomic upload (`POST /api/v1/todos`).
 */
@Composable
internal fun NewTodoSheet(
    tasks: TasksStore?,
    onDismiss: () -> Unit,
    onError: (String) -> Unit,
    imagesSource: TodoImagesSource? = tasks,
    imagesState: NewTodoImagesState = remember { NewTodoImagesState() },
    onPickImagesOverride: (() -> Unit)? = null,
) {
    val context = LocalContext.current
    val res = LocalResources.current
    val scope = rememberCoroutineScope()
    val palette = PersonaTheme.palette

    var title by remember { mutableStateOf("") }
    var notes by remember { mutableStateOf("") }
    var submitting by remember { mutableStateOf(false) }

    val features by (imagesSource?.todoImageFeatures ?: flowOf(emptySet())).collectAsStateWithLifecycle(emptySet())
    val imagesSupported = imagesSource != null && (TODO_IMAGES_FEATURE in features || imagesSource.todoImagesSupported)

    val prepareUris: (List<Uri>) -> Unit = { uris ->
        if (uris.isNotEmpty() && !submitting) {
            val allowed = uris.take(imagesState.remainingSlots)
            if (uris.size > allowed.size) {
                imagesState.appendError(
                    TodoImagePrepFailure.LimitReached.formatMessage(res, "", TODO_IMAGE_MAX_COUNT),
                )
            }
            if (allowed.isNotEmpty()) {
                imagesState.beginPreparing(allowed.size)
                scope.launch {
                    for (uri in allowed) {
                        val prepared = try {
                            withContext(Dispatchers.IO) { readAndPrepareTodoImageUri(context, uri) }
                        } catch (cancelled: CancellationException) {
                            throw cancelled
                        } catch (_: Exception) {
                            TodoImagePrepResult.Failed(TodoImagePrepFailure.Unreadable, "")
                        }
                        imagesState.finishPreparingOne()
                        when (prepared) {
                            is TodoImagePrepResult.Ready -> {
                                val thumb = defaultDecodeTodoThumb(prepared.bytes)
                                imagesState.addStaged(prepared, thumb)
                            }
                            is TodoImagePrepResult.Failed -> {
                                val label = prepared.fileName.ifBlank {
                                    res.getString(R.string.agents_todo_image_label, imagesState.staged.size + 1)
                                }
                                imagesState.appendError(
                                    prepared.reason.formatMessage(res, label, TODO_IMAGE_MAX_COUNT),
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    val photoPicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.PickMultipleVisualMedia(TODO_IMAGE_MAX_COUNT),
        onResult = prepareUris,
    )

    val close: () -> Unit = {
        if (!submitting) {
            imagesState.reset()
            onDismiss()
        }
    }

    JSheet(
        onDismiss = close,
        title = stringResource(R.string.agents_todo_new),
        dismissible = !submitting,
        scrollable = true,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = Tokens.Space.l, vertical = Tokens.Space.s),
            verticalArrangement = Arrangement.spacedBy(Tokens.Space.m),
        ) {
            JTextField(
                value = title,
                onValueChange = { title = it },
                label = stringResource(R.string.agents_todo_title_label),
                placeholder = stringResource(R.string.agents_todo_title_placeholder),
                singleLine = true,
            )
            JTextField(
                value = notes,
                onValueChange = { notes = it },
                label = stringResource(R.string.agents_todo_notes_optional),
                placeholder = stringResource(R.string.agents_todo_notes_placeholder),
                minLines = 3,
                maxLines = 6,
            )

            if (imagesSupported || imagesState.staged.isNotEmpty() || imagesState.preparingCount > 0) {
                Column(verticalArrangement = Arrangement.spacedBy(Tokens.Space.s)) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                    ) {
                        if (imagesSupported) {
                            JButton(
                                text = stringResource(R.string.agents_todo_add_images),
                                onClick = {
                                    if (onPickImagesOverride != null) {
                                        onPickImagesOverride()
                                    } else {
                                        photoPicker.launch(
                                            PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                                        )
                                    }
                                },
                                kind = JButtonKind.Secondary,
                                size = JButtonSize.Small,
                                icon = PersonaIcons.fileImage,
                                enabled = !submitting && imagesState.canAddMore,
                                modifier = Modifier.testTag("new-todo-add-images"),
                            )
                        }
                        if (imagesState.preparingCount > 0) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(Tokens.Space.xs),
                                modifier = Modifier.testTag("new-todo-images-preparing"),
                            ) {
                                JSpinner(modifier = Modifier.size(Tokens.Size.markS))
                                Text(
                                    text = pluralStringResource(
                                        R.plurals.agents_todo_images_preparing,
                                        imagesState.preparingCount,
                                        imagesState.preparingCount,
                                    ),
                                    style = PersonaTheme.type.caption,
                                    color = palette.ink2,
                                )
                            }
                        }
                    }

                    if (imagesSupported) {
                        Text(
                            text = stringResource(R.string.agents_todo_images_hint, TODO_IMAGE_MAX_COUNT),
                            style = PersonaTheme.type.caption,
                            color = palette.ink3,
                        )
                    }

                    if (imagesState.staged.isNotEmpty()) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(Tokens.Space.s),
                        ) {
                            imagesState.staged.forEach { item ->
                                StagedTodoImageThumb(
                                    item = item,
                                    enabled = !submitting,
                                    onPreview = { imagesState.previewImageId = item.id },
                                    onRemoveRequest = { imagesState.requestRemove(item.id) },
                                )
                            }
                        }
                    }

                    imagesState.statusMessage?.takeIf(String::isNotBlank)?.let { feedback ->
                        Text(
                            text = feedback,
                            style = PersonaTheme.type.caption,
                            color = palette.ink2,
                            modifier = Modifier.testTag("new-todo-image-status"),
                        )
                    }

                    imagesState.errorMessage?.takeIf(String::isNotBlank)?.let { error ->
                        Text(
                            text = error,
                            style = PersonaTheme.type.caption,
                            color = palette.danger.text,
                            modifier = Modifier.testTag("new-todo-image-error"),
                        )
                    }
                }
            }

            Spacer(Modifier.height(Tokens.Space.xs))

            val createLabel = if (submitting && imagesState.staged.isNotEmpty()) {
                stringResource(R.string.agents_todo_images_uploading)
            } else {
                stringResource(R.string.agents_todo_create)
            }
            JButton(
                text = createLabel,
                onClick = {
                    val trimmedTitle = title.trim()
                    val trimmedNotes = notes.trim()
                    if (trimmedTitle.isBlank() || submitting || imagesState.preparingCount > 0) return@JButton
                    val stagedImages = imagesState.staged
                    if (stagedImages.isEmpty()) {
                        imagesState.reset()
                        onDismiss()
                        scope.launch {
                            try {
                                tasks?.createTodo(trimmedTitle, trimmedNotes)
                            } catch (e: Exception) {
                                onError(res.getString(R.string.agents_todo_create_failed, e.message.orEmpty()))
                            }
                        }
                        return@JButton
                    }
                    if (!imagesSupported || imagesSource == null) {
                        imagesState.errorMessage = res.getString(R.string.agents_todo_images_unsupported)
                        return@JButton
                    }
                    val opId = imagesState.resolveOperationId(trimmedTitle, trimmedNotes)
                    submitting = true
                    imagesState.errorMessage = null
                    scope.launch {
                        try {
                            val uploads = withContext(Dispatchers.Default) { stagedImages.map { it.toUpload() } }
                            imagesSource.createTodoWithImages(
                                title = trimmedTitle,
                                notes = trimmedNotes,
                                due = null,
                                images = uploads,
                                operationId = opId,
                            )
                            imagesState.reset()
                            onDismiss()
                        } catch (cancelled: CancellationException) {
                            throw cancelled
                        } catch (e: TodoImagesNotSavedException) {
                            val msg = res.getString(
                                if (e.cleanupFailed) R.string.agents_todo_images_cleanup_failed
                                else R.string.agents_todo_images_not_saved,
                            )
                            imagesState.errorMessage = msg
                            onError(msg)
                        } catch (e: Exception) {
                            val msg = res.getString(R.string.agents_todo_create_failed, e.message.orEmpty())
                            imagesState.errorMessage = msg
                            onError(msg)
                        } finally {
                            submitting = false
                        }
                    }
                },
                enabled = title.isNotBlank() && !submitting && imagesState.preparingCount == 0,
                loading = submitting,
                modifier = Modifier.fillMaxWidth().testTag("new-todo-create"),
            )
        }
    }

    val pendingRemove = imagesState.pendingRemoveId?.let { id -> imagesState.staged.firstOrNull { it.id == id } }
    if (pendingRemove != null) {
        JDialog(
            onDismiss = imagesState::cancelRemove,
            title = stringResource(R.string.agents_todo_image_remove_confirm_title),
            text = stringResource(R.string.agents_todo_image_remove_confirm_body, pendingRemove.name),
            confirm = stringResource(R.string.agents_todo_image_remove_confirm_action) to {
                val removed = imagesState.confirmRemove(pendingRemove.id)
                if (removed != null) {
                    imagesState.statusMessage = res.getString(R.string.agents_todo_image_removed, removed.name)
                }
            },
            destructive = true,
        )
    }

    val previewIndex = imagesState.previewImageId?.let { id ->
        imagesState.staged.indexOfFirst { it.id == id }
    } ?: -1
    if (previewIndex >= 0) {
        val viewerImages = remember(imagesState.staged) {
            imagesState.staged.map { item ->
                ViewerImage(
                    key = "staged:${item.id}",
                    description = item.name,
                    width = item.width.takeIf { it > 0 },
                    height = item.height.takeIf { it > 0 },
                    load = { item.bytes },
                )
            }
        }
        ImageViewer(
            images = viewerImages,
            initialIndex = previewIndex,
            onDismiss = { imagesState.previewImageId = null },
        )
    }
}

@Composable
private fun StagedTodoImageThumb(
    item: StagedTodoImage,
    enabled: Boolean,
    onPreview: () -> Unit,
    onRemoveRequest: () -> Unit,
) {
    val palette = PersonaTheme.palette
    val shape = RoundedCornerShape(Tokens.Radius.control)
    val openLabel = stringResource(R.string.agents_todo_image_open, item.name)
    val removeLabel = stringResource(R.string.agents_todo_image_remove, item.name)

    Box(Modifier.size(Tokens.Size.box80)) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .clip(shape)
                .background(palette.surfaceStrong)
                .border(Tokens.Size.line, palette.line, shape)
                .clickable(enabled = enabled, role = Role.Button, onClickLabel = openLabel, onClick = onPreview)
                .semantics { contentDescription = openLabel }
                .testTag("new-todo-staged-thumb-${item.id}"),
            contentAlignment = Alignment.Center,
        ) {
            val bitmap = item.thumbnail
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
        if (enabled) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .size(Tokens.Size.wellXS)
                    .clip(CircleShape)
                    .clickable(role = Role.Button, onClickLabel = removeLabel, onClick = onRemoveRequest)
                    .semantics { contentDescription = removeLabel }
                    .testTag("new-todo-staged-remove-${item.id}"),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(Tokens.Size.iconXS)
                        .clip(CircleShape)
                        .background(palette.scrim),
                    contentAlignment = Alignment.Center,
                ) {
                    JIcon(PersonaIcons.close, null, size = Tokens.Size.markXS, tint = palette.onAction)
                }
            }
        }
    }
}
