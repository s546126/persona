package persona.feature.agents

import android.content.Context
import android.content.res.Resources
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Rect
import android.net.Uri
import android.provider.OpenableColumns
import java.io.ByteArrayOutputStream
import java.util.Base64
import persona.core.contracts.TODO_IMAGE_MAX_BYTES
import persona.core.contracts.TODO_IMAGE_MAX_SIDE
import persona.core.contracts.TODO_IMAGE_MAX_SOURCE_BYTES
import persona.core.contracts.TODO_IMAGE_MAX_SOURCE_PIXELS
import persona.core.contracts.TodoImageUpload
import persona.core.designsystem.ImageMath
import persona.core.designsystem.decodePicture
import persona.core.designsystem.jpegBytes
import kotlin.math.max
import kotlin.math.min

/** Parsed PNG or JPEG header metadata read without decoding pixel data (`web/src/lib/todo-image.ts` `imageHead`). */
internal data class TodoImageHeader(
    val mime: String,
    val width: Int,
    val height: Int,
)

/** Encoded candidate produced by scaling/re-encoding an oversized to-do image. */
internal data class EncodedTodoImage(
    val bytes: ByteArray,
    val mime: String,
    val width: Int,
    val height: Int,
)

/** Strategy for decoding and re-encoding oversized to-do images; injectable for JVM unit tests. */
internal fun interface TodoImageEncoder {
    fun encode(sourceBytes: ByteArray, maxSide: Int, asPng: Boolean, jpegQuality: Int): EncodedTodoImage?
}

/** Why a picked picture could not be prepared for a new to-do (`web/src/lib/todo-image.ts`). */
internal enum class TodoImagePrepFailure {
    SourceTooBig,
    Unreadable,
    TooLong,
    NotPrepared,
    LimitReached,
    UnsupportedType,
}

internal sealed interface TodoImagePrepResult {
    data class Ready(
        val bytes: ByteArray,
        val mime: String,
        val width: Int,
        val height: Int,
        val fileName: String,
    ) : TodoImagePrepResult

    data class Failed(
        val reason: TodoImagePrepFailure,
        val fileName: String,
    ) : TodoImagePrepResult
}

internal const val MIME_PNG = "image/png"
internal const val MIME_JPEG = "image/jpeg"

private val PNG_SIGNATURE = byteArrayOf(
    0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
)
private val PREP_SIDES = listOf(TODO_IMAGE_MAX_SIDE, 2560, 1600)
private const val JPEG_QUALITY_HIGH = 80
private const val JPEG_QUALITY_MEDIUM = 60
private const val MAX_JPEG_MARKERS = 256

/**
 * Reads the format and pixel dimensions of a PNG (`IHDR`) or JPEG (`SOF0`–`SOF15`) header without decoding pixels.
 * Returns null for any other format or malformed/truncated header. Mirrors `web/src/lib/todo-image.ts` `imageHead`.
 */
internal fun parseTodoImageHeader(bytes: ByteArray): TodoImageHeader? {
    if (bytes.size >= 24 && isPngHeader(bytes)) {
        val width = u32be(bytes, 16)
        val height = u32be(bytes, 20)
        return if (width > 0 && height > 0) TodoImageHeader(MIME_PNG, width, height) else null
    }
    if (bytes.size < 2 || u8(bytes, 0) != 0xFF || u8(bytes, 1) != 0xD8) return null
    var at = 2
    var count = 0
    while (count < MAX_JPEG_MARKERS && at + 1 < bytes.size) {
        count++
        if (u8(bytes, at) != 0xFF) return null
        val marker = u8(bytes, at + 1)
        when {
            marker == 0xFF -> at++
            marker in 0xC0..0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC -> {
                if (at + 8 >= bytes.size) return null
                val height = u16be(bytes, at + 5)
                val width = u16be(bytes, at + 7)
                return if (width > 0 && height > 0) TodoImageHeader(MIME_JPEG, width, height) else null
            }
            marker == 0xD8 || marker == 0xD9 || marker == 0xDA -> return null
            at + 3 >= bytes.size -> return null
            else -> {
                val segLen = u16be(bytes, at + 2)
                if (segLen < 2) return null
                at += 2 + segLen
            }
        }
    }
    return null
}

private fun isPngHeader(bytes: ByteArray): Boolean {
    for (i in PNG_SIGNATURE.indices) {
        if (bytes[i] != PNG_SIGNATURE[i]) return false
    }
    return bytes[12] == 'I'.code.toByte() &&
        bytes[13] == 'H'.code.toByte() &&
        bytes[14] == 'D'.code.toByte() &&
        bytes[15] == 'R'.code.toByte()
}

private fun u8(bytes: ByteArray, index: Int): Int = bytes[index].toInt() and 0xFF
private fun u16be(bytes: ByteArray, index: Int): Int = (u8(bytes, index) shl 8) or u8(bytes, index + 1)
private fun u32be(bytes: ByteArray, index: Int): Int {
    val v = (u8(bytes, index).toLong() shl 24) or
        (u8(bytes, index + 1).toLong() shl 16) or
        (u8(bytes, index + 2).toLong() shl 8) or
        u8(bytes, index + 3).toLong()
    return if (v in 1L..Int.MAX_VALUE.toLong()) v.toInt() else 0
}

/** Keeps [name] matching [mime]'s extension (`shot.png` converted to JPEG becomes `shot.jpg`). */
internal fun renameTodoImageForMime(name: String, mime: String): String {
    val trimmed = name.trim().ifEmpty { "image" }
    val already = if (mime == MIME_PNG) {
        trimmed.endsWith(".png", ignoreCase = true)
    } else {
        trimmed.endsWith(".jpg", ignoreCase = true) || trimmed.endsWith(".jpeg", ignoreCase = true)
    }
    if (already) return trimmed
    val base = trimmed.replace(Regex("\\.(png|jpe?g)$", RegexOption.IGNORE_CASE), "").ifEmpty { "image" }
    return base + if (mime == MIME_PNG) ".png" else ".jpg"
}

/**
 * Validates and prepares [rawBytes] for a new to-do (`web/src/lib/todo-image.ts` `prepareTodoImage`):
 * - Refuses sources exceeding 64 MiB or 50 MP before decoding pixels.
 * - Passes PNG/JPEG within 1 MiB and 4096 px through unmodified.
 * - Scales/re-encodes larger pictures down to at least 1/3 of their original long side (PNG if only scaled,
 *   else JPEG 80% then 60% at 4096 / 2560 / 1600 px) so screenshots stay legible.
 */
internal fun prepareTodoImageBytes(
    rawBytes: ByteArray,
    fileName: String,
    declaredSize: Long = rawBytes.size.toLong(),
    encoder: TodoImageEncoder = AndroidTodoImageEncoder,
): TodoImagePrepResult {
    val safeName = fileName.trim().ifEmpty { "image" }
    if (declaredSize > TODO_IMAGE_MAX_SOURCE_BYTES || rawBytes.size.toLong() > TODO_IMAGE_MAX_SOURCE_BYTES) {
        return TodoImagePrepResult.Failed(TodoImagePrepFailure.SourceTooBig, safeName)
    }
    val header = parseTodoImageHeader(rawBytes)
        ?: return TodoImagePrepResult.Failed(TodoImagePrepFailure.Unreadable, safeName)
    if (header.width.toLong() * header.height.toLong() > TODO_IMAGE_MAX_SOURCE_PIXELS) {
        return TodoImagePrepResult.Failed(TodoImagePrepFailure.SourceTooBig, safeName)
    }
    val longSide = max(header.width, header.height)
    if (rawBytes.size <= TODO_IMAGE_MAX_BYTES && longSide <= TODO_IMAGE_MAX_SIDE) {
        return TodoImagePrepResult.Ready(
            bytes = rawBytes,
            mime = header.mime,
            width = header.width,
            height = header.height,
            fileName = renameTodoImageForMime(safeName, header.mime),
        )
    }
    // Keep at least 1/3 of original long side so screenshots stay readable.
    val sides = PREP_SIDES.map { min(it, longSide) }.distinct().filter { it.toLong() * 3L >= longSide.toLong() }
    if (sides.isEmpty()) {
        return TodoImagePrepResult.Failed(TodoImagePrepFailure.TooLong, safeName)
    }

    val attempts = buildList {
        if (header.mime == MIME_PNG && longSide > TODO_IMAGE_MAX_SIDE) {
            add(Triple(sides[0], true, 100))
        }
        add(Triple(sides[0], false, JPEG_QUALITY_HIGH))
        for (side in sides) {
            add(Triple(side, false, JPEG_QUALITY_MEDIUM))
        }
    }

    for ((side, asPng, quality) in attempts) {
        val candidate = runCatching { encoder.encode(rawBytes, side, asPng, quality) }.getOrNull() ?: continue
        if ((candidate.mime == MIME_PNG || candidate.mime == MIME_JPEG) &&
            candidate.bytes.isNotEmpty() &&
            candidate.bytes.size <= TODO_IMAGE_MAX_BYTES &&
            candidate.width > 0 && candidate.height > 0 &&
            max(candidate.width, candidate.height) <= TODO_IMAGE_MAX_SIDE
        ) {
            return TodoImagePrepResult.Ready(
                bytes = candidate.bytes,
                mime = candidate.mime,
                width = candidate.width,
                height = candidate.height,
                fileName = renameTodoImageForMime(safeName, candidate.mime),
            )
        }
    }
    return TodoImagePrepResult.Failed(TodoImagePrepFailure.NotPrepared, safeName)
}

/** Default Android decoder/encoder backed by [decodePicture] and [jpegBytes] from `core:designsystem`. */
internal object AndroidTodoImageEncoder : TodoImageEncoder {
    override fun encode(sourceBytes: ByteArray, maxSide: Int, asPng: Boolean, jpegQuality: Int): EncodedTodoImage? {
        val decoded = decodePicture(sourceBytes, maxSide, atMost = true, software = true)
        return try {
            val (width, height) = ImageMath.scaledSize(decoded.width, decoded.height, maxSide)
            if (asPng) {
                val scaled = if (width == decoded.width && height == decoded.height) {
                    decoded
                } else {
                    Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888).also { target ->
                        Canvas(target).drawBitmap(
                            decoded,
                            null,
                            Rect(0, 0, width, height),
                            Paint(Paint.FILTER_BITMAP_FLAG or Paint.ANTI_ALIAS_FLAG),
                        )
                    }
                }
                try {
                    val out = ByteArrayOutputStream()
                    if (!scaled.compress(Bitmap.CompressFormat.PNG, 100, out)) return null
                    EncodedTodoImage(out.toByteArray(), MIME_PNG, width, height)
                } finally {
                    if (scaled !== decoded) scaled.recycle()
                }
            } else {
                val bytes = decoded.jpegBytes(maxSide, jpegQuality)
                EncodedTodoImage(bytes, MIME_JPEG, width, height)
            }
        } finally {
            decoded.recycle()
        }
    }
}

/** Reads bytes and display name/size from an Android content [uri], enforcing the 64 MiB source cap before reading. */
internal fun readAndPrepareTodoImageUri(context: Context, uri: Uri): TodoImagePrepResult {
    val resolver = context.contentResolver
    var displayName = "image.png"
    var declaredSize = -1L
    resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)?.use { cursor ->
        if (cursor.moveToFirst()) {
            val nameIdx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
            if (nameIdx >= 0 && !cursor.isNull(nameIdx)) {
                displayName = cursor.getString(nameIdx)?.takeIf(String::isNotBlank) ?: displayName
            }
            val sizeIdx = cursor.getColumnIndex(OpenableColumns.SIZE)
            if (sizeIdx >= 0 && !cursor.isNull(sizeIdx)) {
                declaredSize = cursor.getLong(sizeIdx)
            }
        }
    }
    if (declaredSize > TODO_IMAGE_MAX_SOURCE_BYTES) {
        return TodoImagePrepResult.Failed(TodoImagePrepFailure.SourceTooBig, displayName)
    }
    val rawBytes = resolver.openInputStream(uri)?.use { stream ->
        val out = ByteArrayOutputStream()
        val buf = ByteArray(16 * 1024)
        var total = 0L
        while (true) {
            val read = stream.read(buf)
            if (read <= 0) break
            total += read
            if (total > TODO_IMAGE_MAX_SOURCE_BYTES) {
                return TodoImagePrepResult.Failed(TodoImagePrepFailure.SourceTooBig, displayName)
            }
            out.write(buf, 0, read)
        }
        out.toByteArray()
    } ?: return TodoImagePrepResult.Failed(TodoImagePrepFailure.Unreadable, displayName)
    return prepareTodoImageBytes(rawBytes, displayName, declaredSize = rawBytes.size.toLong())
}

internal fun TodoImagePrepFailure.formatMessage(res: Resources, fileName: String, maxCount: Int): String = when (this) {
    TodoImagePrepFailure.SourceTooBig -> res.getString(
        R.string.agents_todo_image_source_too_big,
        fileName,
        (TODO_IMAGE_MAX_SOURCE_BYTES / (1024L * 1024L)).toInt(),
        (TODO_IMAGE_MAX_SOURCE_PIXELS / 1_000_000L).toInt(),
    )
    TodoImagePrepFailure.Unreadable -> res.getString(R.string.agents_todo_image_unreadable, fileName)
    TodoImagePrepFailure.TooLong -> res.getString(R.string.agents_todo_image_too_long, fileName, TODO_IMAGE_MAX_SIDE)
    TodoImagePrepFailure.NotPrepared -> res.getString(R.string.agents_todo_image_not_prepared, fileName)
    TodoImagePrepFailure.LimitReached -> res.getString(R.string.agents_todo_images_limit, maxCount)
    TodoImagePrepFailure.UnsupportedType -> res.getString(R.string.agents_todo_image_type, fileName)
}

internal fun StagedTodoImage.toUpload(): TodoImageUpload = TodoImageUpload(
    id = id,
    mime = mime,
    data = Base64.getEncoder().encodeToString(bytes),
    name = name,
)
