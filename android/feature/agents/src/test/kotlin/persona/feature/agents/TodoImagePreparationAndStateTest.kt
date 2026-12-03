package persona.feature.agents

import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.TODO_IMAGE_MAX_BYTES
import persona.core.contracts.TODO_IMAGE_MAX_SOURCE_BYTES
import persona.core.contracts.Todo
import persona.core.contracts.TodoImage
import persona.core.contracts.TodoImageUpload
import persona.core.domain.tasks.TodoImagesSource

@OptIn(ExperimentalCoroutinesApi::class)
class TodoImagePreparationAndStateTest {
    private fun fakePng(width: Int, height: Int, totalSize: Int = 64): ByteArray {
        val out = ByteArray(maxOf(24, totalSize))
        val sig = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)
        sig.copyInto(out, 0)
        out[12] = 'I'.code.toByte()
        out[13] = 'H'.code.toByte()
        out[14] = 'D'.code.toByte()
        out[15] = 'R'.code.toByte()
        ByteBuffer.wrap(out, 16, 4).putInt(width)
        ByteBuffer.wrap(out, 20, 4).putInt(height)
        return out
    }

    private fun fakeJpeg(width: Int, height: Int): ByteArray {
        return byteArrayOf(
            0xFF.toByte(), 0xD8.toByte(),
            0xFF.toByte(), 0xC0.toByte(),
            0x00, 0x11, 0x08,
            ((height ushr 8) and 0xFF).toByte(), (height and 0xFF).toByte(),
            ((width ushr 8) and 0xFF).toByte(), (width and 0xFF).toByte(),
        )
    }

    @Test
    fun parsesPngAndJpegHeadersAndRejectsGarbage() {
        val png = parseTodoImageHeader(fakePng(1200, 800))!!
        assertEquals(MIME_PNG, png.mime)
        assertEquals(1200, png.width)
        assertEquals(800, png.height)

        val jpeg = parseTodoImageHeader(fakeJpeg(640, 480))!!
        assertEquals(MIME_JPEG, jpeg.mime)
        assertEquals(640, jpeg.width)
        assertEquals(480, jpeg.height)

        assertNull(parseTodoImageHeader("not an image".toByteArray()))
    }

    @Test
    fun passesSmallImageThroughWithoutDecodingAndRejectsBombsBeforeDecode() {
        var encodeCalls = 0
        val encoder = TodoImageEncoder { _, _, _, _ ->
            encodeCalls++
            null
        }

        val small = fakePng(800, 600, totalSize = 512)
        val ok = prepareTodoImageBytes(small, "screen.png", encoder = encoder) as TodoImagePrepResult.Ready
        assertArrayEquals(small, ok.bytes)
        assertEquals(MIME_PNG, ok.mime)
        assertEquals("screen.png", ok.fileName)
        assertEquals(0, encodeCalls)

        // > 50 MP decompression bomb rejected before decode
        val bomb = fakePng(10_000, 6_000, totalSize = 1024)
        val bombResult = prepareTodoImageBytes(bomb, "bomb.png", encoder = encoder) as TodoImagePrepResult.Failed
        assertEquals(TodoImagePrepFailure.SourceTooBig, bombResult.reason)
        assertEquals(0, encodeCalls)

        // > 64 MiB source rejected before decode
        val huge = prepareTodoImageBytes(small, "huge.png", declaredSize = TODO_IMAGE_MAX_SOURCE_BYTES + 1, encoder = encoder)
        assertEquals(TodoImagePrepFailure.SourceTooBig, (huge as TodoImagePrepResult.Failed).reason)
        assertEquals(0, encodeCalls)

        // Too long screenshot (> 4096 * 3 = 12288) rejected as TooLong
        val tall = fakePng(500, 15_000, totalSize = 1024)
        val tallResult = prepareTodoImageBytes(tall, "tall.png", encoder = encoder) as TodoImagePrepResult.Failed
        assertEquals(TodoImagePrepFailure.TooLong, tallResult.reason)
        assertEquals(0, encodeCalls)
    }

    @Test
    fun scalesOversizedPngFallingBackToJpegAndRenamesExtension() {
        val attempts = mutableListOf<Triple<Int, Boolean, Int>>()
        val encoder = TodoImageEncoder { _, maxSide, asPng, quality ->
            attempts += Triple(maxSide, asPng, quality)
            if (!asPng && quality == 80) {
                EncodedTodoImage(ByteArray(200_000), MIME_JPEG, maxSide, 1800)
            } else {
                // PNG still too large (> 1 MiB)
                EncodedTodoImage(ByteArray(TODO_IMAGE_MAX_BYTES + 10), MIME_PNG, maxSide, 1800)
            }
        }
        val bigPng = fakePng(5000, 2200, totalSize = 2048)
        val ready = prepareTodoImageBytes(bigPng, "capture.png", encoder = encoder) as TodoImagePrepResult.Ready
        assertEquals(MIME_JPEG, ready.mime)
        assertEquals("capture.jpg", ready.fileName)
        assertEquals(4096, ready.width)
        assertEquals(listOf(Triple(4096, true, 100), Triple(4096, false, 80)), attempts)
    }

    @Test
    fun storedImagesStateBoundsConcurrencyRetriesAndIsolatesScopeSwitches() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val scope = CoroutineScope(dispatcher)
        val inFlight = AtomicInteger(0)
        val maxInFlight = AtomicInteger(0)
        val gate = CompletableDeferred<Unit>()
        var failImg1 = true
        val calls = mutableListOf<String>()

        val source = object : TodoImagesSource {
            override suspend fun todoImageBytes(todoId: String, imageId: String, manager: String?): ByteArray {
                calls += "$todoId/$imageId/$manager"
                val now = inFlight.incrementAndGet()
                maxInFlight.accumulateAndGet(now, ::maxOf)
                try {
                    gate.await()
                    if (imageId == "img-1" && failImg1) error("transient")
                    return fakePng(10, 10)
                } finally {
                    inFlight.decrementAndGet()
                }
            }

            override suspend fun createTodoWithImages(
                title: String,
                notes: String,
                due: persona.core.contracts.TodoDue?,
                images: List<TodoImageUpload>,
                operationId: String?,
            ): Todo = error("unused")
        }

        val images = (1..5).map { idx ->
            TodoImage(id = "img-$idx", mime = MIME_PNG, width = 10, height = 10, url = "/api/v1/todos/t1/images/img-$idx")
        } + TodoImage(id = "bad", mime = MIME_PNG, width = 10, height = 10, url = "https://evil.example/bad.png")
        val todo = Todo(id = "t1", title = "With images", manager = "mgr-a", images = images)

        val state = TodoImagesState(source, decodeThumb = { null })
        state.sync(todo, scope)
        advanceUntilIdle()
        // Bad URL filtered out; only 3 running concurrently while gate is held.
        assertEquals(5, state.entries.size)
        assertEquals(3, maxInFlight.get())

        gate.complete(Unit)
        advanceUntilIdle()
        assertEquals(StoredImageLoadState.Failed, state.entries.first { it.image.id == "img-1" }.state)
        assertEquals(4, state.entries.count { it.state == StoredImageLoadState.Ready })

        // Re-sync with same metadata does not re-fetch already-ready entries.
        val beforeCalls = calls.size
        state.sync(todo.copy(title = "Updated title"), scope)
        advanceUntilIdle()
        assertEquals(beforeCalls, calls.size)

        // Retry failed image recovers it.
        failImg1 = false
        state.retry("img-1", scope)
        advanceUntilIdle()
        assertEquals(StoredImageLoadState.Ready, state.entries.first { it.image.id == "img-1" }.state)
        assertTrue(calls.all { it.endsWith("/mgr-a") })

        // Scope switch to another manager resets entries cleanly.
        state.sync(Todo(id = "t2", title = "Other", manager = "mgr-b", images = emptyList()), scope)
        advanceUntilIdle()
        assertTrue(state.entries.isEmpty())
    }

    @Test
    fun newTodoImagesStateKeepsStableOpIdAndConfirmsRemoval() {
        var seq = 0
        val state = NewTodoImagesState(idFactory = { "id-${++seq}" })
        val op1 = state.resolveOperationId("Title", "Notes")
        assertEquals(op1, state.resolveOperationId("  Title ", "Notes "))

        val added = state.addStaged(TodoImagePrepResult.Ready(byteArrayOf(1, 2), MIME_PNG, 10, 10, "a.png"))!!
        val op2 = state.resolveOperationId("Title", "Notes")
        assertTrue(op2 != op1)

        state.requestRemove(added.id)
        assertEquals(added.id, state.pendingRemoveId)
        val removed = state.confirmRemove(added.id)
        assertEquals("a.png", removed?.name)
        assertTrue(state.staged.isEmpty())
        assertNull(state.pendingRemoveId)
    }
}
