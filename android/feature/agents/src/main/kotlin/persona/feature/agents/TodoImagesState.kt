package persona.feature.agents

import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import persona.core.contracts.TODO_IMAGE_MAX_COUNT
import persona.core.contracts.Todo
import persona.core.contracts.TodoImage
import persona.core.contracts.storedTodoImagePath
import persona.core.designsystem.ViewerImage
import persona.core.designsystem.decodePicture
import persona.core.domain.tasks.TodoImagesSource

private const val TODO_IMAGE_PARALLEL = 3
private const val TODO_IMAGE_THUMB_MAX_SIDE = 320

internal enum class StoredImageLoadState {
    Queued,
    Loading,
    Ready,
    Failed,
}

internal data class StoredImageEntry(
    val image: TodoImage,
    val path: String,
    val state: StoredImageLoadState = StoredImageLoadState.Queued,
    val bytes: ByteArray? = null,
    val thumbnail: ImageBitmap? = null,
)

/**
 * Scoped private image loader for [TodoDetailScreen], aligned with Web `useStoredTodoImages`
 * (`web/src/features/todos/detail/TodoImages.tsx`):
 * - Validates every image URL via [storedTodoImagePath] and caps at [TODO_IMAGE_MAX_COUNT].
 * - Bounds concurrent reads to [TODO_IMAGE_PARALLEL] (3).
 * - Preserves already-loaded entries across metadata refreshes when `(id, path)` is unchanged.
 * - Cancels in-flight reads and drops stale completions whenever source, manager, or to-do changes.
 */
@Stable
internal class TodoImagesState(
    private val source: TodoImagesSource?,
    private val decodeThumb: suspend (ByteArray) -> ImageBitmap? = ::defaultDecodeTodoThumb,
) {
    var entries by mutableStateOf<List<StoredImageEntry>>(emptyList())
        private set
    var viewerImageId by mutableStateOf<String?>(null)

    private var activeScopeKey: String = ""
    private var activeTodoId: String = ""
    private var activeManager: String? = null
    private var generation: Long = 0L
    private val semaphore = Semaphore(TODO_IMAGE_PARALLEL)
    private val jobs = LinkedHashMap<String, Job>()

    /** Reconciles [todo]'s persisted image metadata against the active scope and kicks off needed reads. */
    fun sync(todo: Todo, scope: CoroutineScope) {
        val nextScope = scopeKey(todo)
        val valid = todo.images
            .take(TODO_IMAGE_MAX_COUNT)
            .mapNotNull { img -> storedTodoImagePath(todo.id, img)?.let { path -> img to path } }

        if (nextScope != activeScopeKey) {
            clearActiveJobs()
            generation++
            activeScopeKey = nextScope
            activeTodoId = todo.id
            activeManager = todo.manager
            viewerImageId = null
            entries = valid.map { (img, path) -> StoredImageEntry(image = img, path = path) }
        } else {
            val existingById = entries.associateBy { it.image.id }
            val wantedIds = valid.mapTo(HashSet()) { it.first.id }
            val removedIds = jobs.keys.filter { it !in wantedIds }
            removedIds.forEach { id -> jobs.remove(id)?.cancel() }

            entries = valid.map { (img, path) ->
                val prev = existingById[img.id]
                if (prev != null && prev.path == path) {
                    prev.copy(image = img)
                } else {
                    jobs.remove(img.id)?.cancel()
                    StoredImageEntry(image = img, path = path)
                }
            }
            if (viewerImageId != null && viewerImageId !in wantedIds) {
                viewerImageId = null
            }
        }

        val currentGen = generation
        for (entry in entries) {
            if (entry.state == StoredImageLoadState.Queued && entry.image.id !in jobs) {
                launchLoad(entry.image.id, entry.path, currentGen, scope)
            }
        }
    }

    /** Retries a single failed image read inside the active scope. */
    fun retry(imageId: String, scope: CoroutineScope) {
        val target = entries.firstOrNull { it.image.id == imageId } ?: return
        if (target.state != StoredImageLoadState.Failed) return
        jobs.remove(imageId)?.cancel()
        updateEntry(imageId) { it.copy(state = StoredImageLoadState.Queued) }
        launchLoad(imageId, target.path, generation, scope)
    }

    fun openViewer(imageId: String) {
        viewerImageId = imageId
    }

    fun closeViewer() {
        viewerImageId = null
    }

    fun dispose() {
        clearActiveJobs()
        generation++
        entries = emptyList()
        viewerImageId = null
        activeScopeKey = ""
    }

    /** Builds [ViewerImage] list for full-screen `ImageViewer` over all ready entries. */
    fun readyViewerImages(fallbackLabel: (Int) -> String): Pair<List<ViewerImage>, Int> {
        val ready = entries.mapIndexedNotNull { idx, entry ->
            val bytes = entry.bytes ?: return@mapIndexedNotNull null
            if (entry.state != StoredImageLoadState.Ready) return@mapIndexedNotNull null
            val label = entry.image.name.trim().ifEmpty { fallbackLabel(idx + 1) }
            entry.image.id to ViewerImage(
                key = "$activeScopeKey/${entry.image.id}",
                description = label,
                width = entry.image.width.takeIf { it > 0 },
                height = entry.image.height.takeIf { it > 0 },
                load = { bytes },
            )
        }
        val selected = viewerImageId
        val startIndex = if (selected == null) -1 else ready.indexOfFirst { it.first == selected }
        return ready.map { it.second } to startIndex
    }

    private fun launchLoad(imageId: String, path: String, expectedGen: Long, scope: CoroutineScope) {
        val api = source ?: run {
            updateEntry(imageId) { it.copy(state = StoredImageLoadState.Failed) }
            return
        }
        val todoId = activeTodoId
        val manager = activeManager
        val job = scope.launch {
            try {
                semaphore.withPermit {
                    if (generation != expectedGen) return@withPermit
                    updateEntry(imageId) {
                        if (it.path == path) it.copy(state = StoredImageLoadState.Loading) else it
                    }
                    val bytes = api.todoImageBytes(todoId, imageId, manager)
                    if (generation != expectedGen) return@withPermit
                    val thumb = runCatching { decodeThumb(bytes) }.getOrNull()
                    if (generation != expectedGen) return@withPermit
                    updateEntry(imageId) {
                        if (it.path == path) {
                            it.copy(state = StoredImageLoadState.Ready, bytes = bytes, thumbnail = thumb)
                        } else {
                            it
                        }
                    }
                }
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                if (generation == expectedGen) {
                    updateEntry(imageId) {
                        if (it.path == path) it.copy(state = StoredImageLoadState.Failed) else it
                    }
                }
            } finally {
                if (generation == expectedGen) {
                    jobs.remove(imageId)
                }
            }
        }
        jobs[imageId] = job
    }

    private fun updateEntry(imageId: String, transform: (StoredImageEntry) -> StoredImageEntry) {
        entries = entries.map { if (it.image.id == imageId) transform(it) else it }
    }

    private fun clearActiveJobs() {
        jobs.values.forEach { it.cancel() }
        jobs.clear()
    }

    private fun scopeKey(todo: Todo): String =
        "${System.identityHashCode(source)}/${todo.manager.orEmpty()}/${todo.id}"
}

/** One validated image staged for a new to-do before `POST /api/v1/todos`. */
internal data class StagedTodoImage(
    val id: String,
    val name: String,
    val mime: String,
    val width: Int,
    val height: Int,
    val bytes: ByteArray,
    val thumbnail: ImageBitmap? = null,
)

/**
 * State holder for picking, preparing, previewing, confirming removal, and submitting images in [NewTodoSheet].
 * Keeps a stable `X-Persona-Op-Id` across retries until draft text or staged image IDs change.
 */
@Stable
internal class NewTodoImagesState(
    private val idFactory: () -> String = { UUID.randomUUID().toString() },
) {
    var staged by mutableStateOf<List<StagedTodoImage>>(emptyList())
        private set
    var preparingCount by mutableIntStateOf(0)
        private set
    var errorMessage by mutableStateOf<String?>(null)
    var statusMessage by mutableStateOf<String?>(null)
    var pendingRemoveId by mutableStateOf<String?>(null)
    var previewImageId by mutableStateOf<String?>(null)

    private var operationKey: String = ""
    private var operationId: String = idFactory()

    val canAddMore: Boolean get() = staged.size + preparingCount < TODO_IMAGE_MAX_COUNT
    val remainingSlots: Int get() = (TODO_IMAGE_MAX_COUNT - staged.size - preparingCount).coerceAtLeast(0)

    fun beginPreparing(count: Int) {
        if (count > 0) preparingCount += count
    }

    fun finishPreparingOne() {
        if (preparingCount > 0) preparingCount--
    }

    fun addStaged(
        ready: TodoImagePrepResult.Ready,
        thumbnail: ImageBitmap? = null,
    ): StagedTodoImage? {
        if (staged.size >= TODO_IMAGE_MAX_COUNT) return null
        val item = StagedTodoImage(
            id = idFactory(),
            name = ready.fileName,
            mime = ready.mime,
            width = ready.width,
            height = ready.height,
            bytes = ready.bytes,
            thumbnail = thumbnail,
        )
        staged = staged + item
        statusMessage = null
        return item
    }

    fun appendError(message: String) {
        if (message.isBlank()) return
        errorMessage = errorMessage?.takeIf(String::isNotBlank)?.let { "$it\n$message" } ?: message
    }

    fun requestRemove(id: String) {
        if (staged.any { it.id == id }) {
            pendingRemoveId = id
        }
    }

    fun cancelRemove() {
        pendingRemoveId = null
    }

    /** Confirms removal of [id] and returns the removed image so UI can display clear confirmation feedback. */
    fun confirmRemove(id: String): StagedTodoImage? {
        val removed = staged.firstOrNull { it.id == id } ?: return null
        staged = staged.filterNot { it.id == id }
        if (pendingRemoveId == id) pendingRemoveId = null
        if (previewImageId == id) previewImageId = null
        errorMessage = null
        return removed
    }

    /** Returns a stable UUID for `X-Persona-Op-Id`, refreshing only if draft text or staged image IDs changed. */
    fun resolveOperationId(title: String, notes: String): String {
        val key = "${title.trim()}|${notes.trim()}|${staged.joinToString(",") { it.id }}"
        if (key != operationKey) {
            operationKey = key
            operationId = idFactory()
        }
        return operationId
    }

    fun reset() {
        staged = emptyList()
        preparingCount = 0
        errorMessage = null
        statusMessage = null
        pendingRemoveId = null
        previewImageId = null
        operationKey = ""
        operationId = idFactory()
    }
}

internal suspend fun defaultDecodeTodoThumb(bytes: ByteArray): ImageBitmap? = withContext(Dispatchers.IO) {
    runCatching { decodePicture(bytes, TODO_IMAGE_THUMB_MAX_SIDE, atMost = true).asImageBitmap() }.getOrNull()
}
