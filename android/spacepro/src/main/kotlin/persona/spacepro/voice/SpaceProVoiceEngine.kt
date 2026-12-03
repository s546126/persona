package persona.spacepro.voice

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.NoiseSuppressor
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import persona.spacepro.i18n.SpatialLocale
import persona.spacepro.platform.LaunchActivity
import persona.spacepro.state.VoiceCaptureStatus
import persona.spacepro.state.VoiceOrbState
import java.io.IOException
import java.io.OutputStream
import java.util.Locale
import kotlin.math.log10
import kotlin.math.sqrt

/**
 * Pure PCM audio math & envelope helpers shared by [SpaceProVoiceEngine] and JVM unit tests.
 */
object VoiceRmsMath {
    const val WAVEFORM_BAND_COUNT = 16
    private const val MIN_DBFS = -54.0
    private const val MAX_DBFS = -6.0
    private const val MAX_PCM_AMPLITUDE = 32768.0
    private const val SPEECH_THRESHOLD = 0.14f

    /** Computes perceptual normalized RMS amplitude (`0f..1f`) from 16-bit signed linear PCM samples. */
    fun computeNormalizedRms(samples: ShortArray, count: Int): Float {
        if (count <= 0 || samples.isEmpty()) return 0f
        val safeCount = count.coerceAtMost(samples.size)
        var sumSquares = 0.0
        for (i in 0 until safeCount) {
            val v = samples[i].toDouble() / MAX_PCM_AMPLITUDE
            sumSquares += v * v
        }
        val rms = sqrt(sumSquares / safeCount)
        if (rms <= 1e-6) return 0f
        val dbfs = 20.0 * log10(rms)
        return ((dbfs - MIN_DBFS) / (MAX_DBFS - MIN_DBFS)).toFloat().coerceIn(0f, 1f)
    }

    /** Asymmetric envelope follower: responsive attack for speech onset, calm release for visual stability. */
    fun smoothEnvelope(
        previous: Float,
        target: Float,
        attack: Float = 0.55f,
        release: Float = 0.22f,
    ): Float {
        val clampedPrev = previous.coerceIn(0f, 1f)
        val clampedTarget = target.coerceIn(0f, 1f)
        val alpha = if (clampedTarget >= clampedPrev) attack else release
        return (clampedPrev + (clampedTarget - clampedPrev) * alpha).coerceIn(0f, 1f)
    }

    /** Appends [nextAmplitude] onto a fixed-width rolling waveform history. */
    fun pushWaveformBand(
        bands: List<Float>,
        nextAmplitude: Float,
        bandCount: Int = WAVEFORM_BAND_COUNT,
    ): List<Float> {
        val normalized = if (bands.size == bandCount) {
            bands
        } else {
            List(bandCount) { idx -> bands.getOrElse(idx) { 0f } }
        }
        return normalized.drop(1) + nextAmplitude.coerceIn(0f, 1f)
    }

    /** True when the smoothed normalized RMS crosses the voice-activity threshold. */
    fun isSpeechEnergy(rmsNormalized: Float, threshold: Float = SPEECH_THRESHOLD): Boolean =
        rmsNormalized >= threshold

    /** Maps Android `SpeechRecognizer.onRmsChanged(rmsdB)` (`~ -2..10 dB`) into `0f..1f`. */
    fun normalizeRecognizerRmsDb(rmsdB: Float): Float =
        ((rmsdB + 2f) / 12f).coerceIn(0f, 1f)

    /** Combines a previous utterance with newly recognized speech without duplicating trailing overlap. */
    fun appendTranscript(existing: String, addition: String): String {
        val left = existing.trim()
        val right = addition.trim()
        if (right.isEmpty()) return left
        if (left.isEmpty()) return right
        if (left.endsWith(right)) return left
        return "$left $right"
    }
}

/**
 * Production Android voice capture & speech dictation engine for Persona Space Pro:
 * - Verifies runtime `RECORD_AUDIO` permission (triggering OS prompt via [LaunchActivity] when absent).
 * - Opens real 16 kHz mono PCM_16BIT [AudioRecord] with hardware [AcousticEchoCanceler] (+ optional [NoiseSuppressor]).
 * - Computes live RMS amplitude & 16-band waveform directly from microphone PCM frames for the 3D Voice Orb.
 * - Streams real PCM audio via API 33+ `EXTRA_AUDIO_SOURCE` pipe into [SpeechRecognizer] (with clean fallback
 *   to standard recognizer if the OEM recognizer rejects piped audio, and honest status if no STT service exists).
 */
class SpaceProVoiceEngine(
    private val scope: CoroutineScope,
    private val onStateChanged: (VoiceOrbState) -> Unit,
    private val onAutoSendTranscript: (String) -> Unit,
) {
    private val lock = Any()
    private val mainHandler: Handler by lazy { Handler(Looper.getMainLooper()) }

    private var sessionGen: Long = 0L
    private var captureJob: Job? = null
    private var finishTimeoutJob: Job? = null
    private var speechRecognizer: SpeechRecognizer? = null
    private var audioPipeOutput: OutputStream? = null
    private var audioPipeReadFd: ParcelFileDescriptor? = null
    private var audioPipeWriteFd: ParcelFileDescriptor? = null
    private var activeContext: Context? = null
    private var activeLanguageTag: String = ""
    private var autoSendWhenFinished: Boolean = false
    private var usingPipedRecognizer: Boolean = false
    private var fallenBackToSystemRecognizer: Boolean = false
    private var fallenBackFromPipe: Boolean = false
    private var currentState: VoiceOrbState = VoiceOrbState()

    fun hasRecordAudioPermission(context: Context): Boolean =
        ContextCompat.checkSelfPermission(context, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED

    fun start(context: Context, languageTag: String) {
        val appContext = context.applicationContext
        if (!hasRecordAudioPermission(appContext)) {
            LaunchActivity.requestRecordAudioPermission(appContext)
            updateState {
                it.copy(
                    status = VoiceCaptureStatus.PermissionRequired,
                    isListening = false,
                    rmsAmplitude = 0f,
                    waveformBands = List(VoiceRmsMath.WAVEFORM_BAND_COUNT) { 0f },
                    aecAttached = false,
                    isSpeechDetected = false,
                    permissionRequired = true,
                    errorMessage = "record_audio_permission_required",
                )
            }
            return
        }

        val gen: Long
        synchronized(lock) {
            teardownLocked(destroyRecognizer = true)
            sessionGen += 1
            gen = sessionGen
            activeContext = appContext
            activeLanguageTag = languageTag
            autoSendWhenFinished = false
            fallenBackToSystemRecognizer = false
            fallenBackFromPipe = false
            usingPipedRecognizer = false
        }

        val hasStt = isAnyRecognizerAvailable(appContext)
        updateState {
            VoiceOrbState(
                status = VoiceCaptureStatus.Listening,
                isListening = true,
                rmsAmplitude = 0f,
                waveformBands = List(VoiceRmsMath.WAVEFORM_BAND_COUNT) { 0f },
                aecAttached = false,
                isSpeechDetected = false,
                speechRecognizerAvailable = hasStt,
                permissionRequired = false,
                partialTranscript = "",
                finalTranscript = it.finalTranscript,
                errorMessage = null,
            )
        }

        if (hasStt) {
            startSpeechRecognizer(appContext, gen, useOnDevice = isOnDeviceAvailable(appContext), usePipe = true)
        }
        startAudioRecordLoop(appContext, gen)
    }

    /** Gracefully stops mic capture and allows in-flight STT up to 1.8 s to emit final text. */
    fun stop(autoSend: Boolean = false) {
        val gen: Long
        val recognizer: SpeechRecognizer?
        synchronized(lock) {
            if (!currentState.isListening && currentState.status != VoiceCaptureStatus.Processing) {
                if (autoSend && currentState.activeTranscript.isNotBlank()) {
                    val toSend = currentState.activeTranscript
                    currentState = currentState.copy(partialTranscript = "", finalTranscript = "")
                    onStateChanged(currentState)
                    onAutoSendTranscript(toSend)
                }
                return
            }
            gen = sessionGen
            autoSendWhenFinished = autoSend
            stopAudioCaptureOnlyLocked()
            recognizer = speechRecognizer
        }

        if (recognizer == null) {
            finalizeToIdle(gen, deliverAutoSend = autoSend)
            return
        }

        updateState {
            it.copy(
                status = VoiceCaptureStatus.Processing,
                isListening = false,
                rmsAmplitude = 0f,
                waveformBands = List(VoiceRmsMath.WAVEFORM_BAND_COUNT) { 0f },
                isSpeechDetected = false,
            )
        }
        mainHandler.post {
            ignoreError { recognizer.stopListening() }
        }
        synchronized(lock) {
            finishTimeoutJob?.cancel()
            finishTimeoutJob = scope.launch {
                delay(FINISH_GRACE_MS)
                finalizeToIdle(gen, deliverAutoSend = autoSend)
            }
        }
    }

    /** Immediately halts audio capture and STT without auto-sending pending partial text. */
    fun cancel() {
        synchronized(lock) {
            sessionGen += 1
            autoSendWhenFinished = false
            teardownLocked(destroyRecognizer = true)
            currentState = currentState.copy(
                status = VoiceCaptureStatus.Idle,
                isListening = false,
                rmsAmplitude = 0f,
                waveformBands = List(VoiceRmsMath.WAVEFORM_BAND_COUNT) { 0f },
                aecAttached = false,
                isSpeechDetected = false,
                partialTranscript = "",
                errorMessage = null,
            )
            onStateChanged(currentState)
        }
    }

    fun clearTranscript() {
        updateState { it.copy(partialTranscript = "", finalTranscript = "", errorMessage = null) }
    }

    fun onPermissionResult(context: Context, granted: Boolean, languageTag: String) {
        if (granted) {
            updateState { it.copy(permissionRequired = false, errorMessage = null) }
            start(context, languageTag)
        } else {
            updateState {
                it.copy(
                    status = VoiceCaptureStatus.PermissionRequired,
                    isListening = false,
                    permissionRequired = true,
                    errorMessage = "record_audio_permission_denied",
                )
            }
        }
    }

    @SuppressLint("MissingPermission")
    private fun startAudioRecordLoop(context: Context, gen: Long) {
        val job = scope.launch(Dispatchers.IO) {
            if (!hasRecordAudioPermission(context)) {
                updateStateIfGen(gen) {
                    it.copy(
                        status = VoiceCaptureStatus.PermissionRequired,
                        isListening = false,
                        permissionRequired = true,
                        errorMessage = "record_audio_permission_required",
                    )
                }
                return@launch
            }

            val audioRecord = createAudioRecord()
            if (audioRecord == null) {
                updateStateIfGen(gen) {
                    it.copy(
                        status = if (speechRecognizer != null) VoiceCaptureStatus.Listening else VoiceCaptureStatus.Error,
                        isListening = speechRecognizer != null,
                        aecAttached = false,
                        errorMessage = if (speechRecognizer != null) null else "audio_record_init_failed",
                    )
                }
                return@launch
            }

            var aec: AcousticEchoCanceler? = null
            var ns: NoiseSuppressor? = null
            var aecEnabled = false
            try {
                if (AcousticEchoCanceler.isAvailable()) {
                    aec = runCatching {
                        AcousticEchoCanceler.create(audioRecord.audioSessionId)?.apply { enabled = true }
                    }.getOrNull()
                    aecEnabled = aec?.enabled == true
                }
                if (NoiseSuppressor.isAvailable()) {
                    ns = runCatching {
                        NoiseSuppressor.create(audioRecord.audioSessionId)?.apply { enabled = true }
                    }.getOrNull()
                }

                updateStateIfGen(gen) { it.copy(aecAttached = aecEnabled) }
                audioRecord.startRecording()

                val pcmShorts = ShortArray(FRAME_SAMPLES)
                val pcmBytes = ByteArray(FRAME_SAMPLES * 2)
                var smoothedRms = 0f
                var lastUiPublishNs = 0L

                while (isActive && isCurrentGen(gen)) {
                    val read = audioRecord.read(pcmShorts, 0, pcmShorts.size)
                    if (read <= 0) {
                        if (read == AudioRecord.ERROR_INVALID_OPERATION || read == AudioRecord.ERROR_BAD_VALUE) {
                            break
                        }
                        continue
                    }

                    // Stream raw 16kHz little-endian PCM into SpeechRecognizer pipe when active.
                    val pipeOut = synchronized(lock) { if (sessionGen == gen) audioPipeOutput else null }
                    if (pipeOut != null) {
                        for (i in 0 until read) {
                            val sample = pcmShorts[i].toInt()
                            pcmBytes[i * 2] = (sample and 0xFF).toByte()
                            pcmBytes[i * 2 + 1] = ((sample ushr 8) and 0xFF).toByte()
                        }
                        try {
                            pipeOut.write(pcmBytes, 0, read * 2)
                        } catch (_: IOException) {
                            closePipeOutputLocked(gen)
                        }
                    }

                    val frameRms = VoiceRmsMath.computeNormalizedRms(pcmShorts, read)
                    smoothedRms = VoiceRmsMath.smoothEnvelope(smoothedRms, frameRms)

                    val nowNs = System.nanoTime()
                    if (nowNs - lastUiPublishNs >= UI_PUBLISH_INTERVAL_NS) {
                        lastUiPublishNs = nowNs
                        val rmsToEmit = smoothedRms
                        val speechActive = VoiceRmsMath.isSpeechEnergy(rmsToEmit)
                        updateStateIfGen(gen) { current ->
                            if (!current.isListening) current
                            else current.copy(
                                rmsAmplitude = rmsToEmit,
                                waveformBands = VoiceRmsMath.pushWaveformBand(current.waveformBands, rmsToEmit),
                                aecAttached = aecEnabled,
                                isSpeechDetected = speechActive,
                            )
                        }
                    }
                }
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                updateStateIfGen(gen) { current ->
                    if (current.isListening && speechRecognizer == null) {
                        current.copy(
                            status = VoiceCaptureStatus.Error,
                            isListening = false,
                            rmsAmplitude = 0f,
                            errorMessage = "audio_record_failed",
                        )
                    } else {
                        current
                    }
                }
            } finally {
                ignoreError { audioRecord.stop() }
                ignoreError { aec?.release() }
                ignoreError { ns?.release() }
                ignoreError { audioRecord.release() }
                closePipeOutputLocked(gen)
            }
        }
        synchronized(lock) {
            if (sessionGen == gen) {
                captureJob = job
            } else {
                job.cancel()
            }
        }
    }

    @SuppressLint("MissingPermission")
    private fun createAudioRecord(): AudioRecord? {
        val minBytes = AudioRecord.getMinBufferSize(SAMPLE_RATE_HZ, CHANNEL_CONFIG, AUDIO_ENCODING)
        val bufferBytes = maxOf(
            if (minBytes > 0) minBytes * 2 else FRAME_SAMPLES * 4,
            FRAME_SAMPLES * 8,
        )
        val sources = listOf(
            MediaRecorder.AudioSource.VOICE_COMMUNICATION,
            MediaRecorder.AudioSource.VOICE_RECOGNITION,
            MediaRecorder.AudioSource.MIC,
        )
        for (source in sources) {
            val candidate = runCatching {
                AudioRecord(
                    source,
                    SAMPLE_RATE_HZ,
                    CHANNEL_CONFIG,
                    AUDIO_ENCODING,
                    bufferBytes,
                )
            }.getOrNull()
            if (candidate != null && candidate.state == AudioRecord.STATE_INITIALIZED) {
                return candidate
            }
            ignoreError { candidate?.release() }
        }
        return null
    }

    private fun startSpeechRecognizer(
        context: Context,
        gen: Long,
        useOnDevice: Boolean,
        usePipe: Boolean,
    ) {
        mainHandler.post {
            if (!isCurrentGen(gen)) return@post
            destroyRecognizerOnMain()

            val recognizer = runCatching {
                if (useOnDevice) {
                    SpeechRecognizer.createOnDeviceSpeechRecognizer(context)
                } else {
                    SpeechRecognizer.createSpeechRecognizer(context)
                }
            }.getOrNull()

            if (recognizer == null) {
                if (useOnDevice && !fallenBackToSystemRecognizer && SpeechRecognizer.isRecognitionAvailable(context)) {
                    synchronized(lock) { fallenBackToSystemRecognizer = true }
                    startSpeechRecognizer(context, gen, useOnDevice = false, usePipe = usePipe)
                } else {
                    updateStateIfGen(gen) { it.copy(speechRecognizerAvailable = false) }
                }
                return@post
            }

            var readFd: ParcelFileDescriptor? = null
            var writeFd: ParcelFileDescriptor? = null
            if (usePipe) {
                val pipe = runCatching { ParcelFileDescriptor.createPipe() }.getOrNull()
                if (pipe != null) {
                    readFd = pipe[0]
                    writeFd = pipe[1]
                }
            }

            val intent = buildRecognizerIntent(activeLanguageTag, readFd)
            synchronized(lock) {
                if (sessionGen != gen) {
                    ignoreError { recognizer.destroy() }
                    ignoreError { readFd?.close() }
                    ignoreError { writeFd?.close() }
                    return@post
                }
                closePipeLocked()
                speechRecognizer = recognizer
                usingPipedRecognizer = readFd != null
                audioPipeReadFd = readFd
                audioPipeWriteFd = writeFd
                audioPipeOutput = writeFd?.let { ParcelFileDescriptor.AutoCloseOutputStream(it) }
            }

            recognizer.setRecognitionListener(
                createRecognitionListener(
                    context = context,
                    gen = gen,
                    usingOnDevice = useOnDevice,
                    usingPipe = readFd != null,
                ),
            )
            val started = runCatching {
                recognizer.startListening(intent)
                true
            }.getOrDefault(false)

            if (!started) {
                handleRecognizerFallback(context, gen, usingOnDevice = useOnDevice, usingPipe = readFd != null)
            }
        }
    }

    private fun createRecognitionListener(
        context: Context,
        gen: Long,
        usingOnDevice: Boolean,
        usingPipe: Boolean,
    ): RecognitionListener = object : RecognitionListener {
        override fun onReadyForSpeech(params: Bundle?) = Unit
        override fun onBeginningOfSpeech() = Unit
        override fun onBufferReceived(buffer: ByteArray?) = Unit
        override fun onEvent(eventType: Int, params: Bundle?) = Unit
        override fun onEndOfSpeech() = Unit

        override fun onRmsChanged(rmsdB: Float) {
            // Only feed SpeechRecognizer RMS if direct AudioRecord capture was paused during unpiped fallback.
            val needFallbackRms = synchronized(lock) {
                sessionGen == gen && captureJob?.isActive != true && currentState.isListening
            }
            if (!needFallbackRms) return
            val target = VoiceRmsMath.normalizeRecognizerRmsDb(rmsdB)
            updateStateIfGen(gen) { current ->
                val smoothed = VoiceRmsMath.smoothEnvelope(current.rmsAmplitude, target)
                current.copy(
                    rmsAmplitude = smoothed,
                    waveformBands = VoiceRmsMath.pushWaveformBand(current.waveformBands, smoothed),
                    isSpeechDetected = VoiceRmsMath.isSpeechEnergy(smoothed),
                )
            }
        }

        override fun onPartialResults(partialResults: Bundle?) {
            val words = extractPartialText(partialResults)
            if (words.isEmpty()) return
            updateStateIfGen(gen) { it.copy(partialTranscript = words, errorMessage = null) }
        }

        override fun onResults(results: Bundle?) {
            val recognized = extractFinalText(results)
            var shouldRestart = false
            var shouldFinalize = false
            var deliverAutoSend = false
            synchronized(lock) {
                if (sessionGen != gen) return
                val fallbackPartial = currentState.partialTranscript
                val utterance = recognized.ifEmpty { fallbackPartial }
                val merged = VoiceRmsMath.appendTranscript(currentState.finalTranscript, utterance)
                currentState = currentState.copy(
                    finalTranscript = merged,
                    partialTranscript = "",
                    errorMessage = null,
                )
                onStateChanged(currentState)
                if (currentState.status == VoiceCaptureStatus.Processing) {
                    shouldFinalize = true
                    deliverAutoSend = autoSendWhenFinished
                } else if (currentState.isListening) {
                    shouldRestart = true
                }
            }
            if (shouldFinalize) {
                finalizeToIdle(gen, deliverAutoSend = deliverAutoSend)
            } else if (shouldRestart) {
                startSpeechRecognizer(
                    context = context,
                    gen = gen,
                    useOnDevice = !fallenBackToSystemRecognizer && isOnDeviceAvailable(context),
                    usePipe = !fallenBackFromPipe,
                )
            }
        }

        override fun onError(error: Int) {
            if (!isCurrentGen(gen)) return
            val isProcessing = synchronized(lock) { currentState.status == VoiceCaptureStatus.Processing }
            if (isProcessing) {
                finalizeToIdle(gen, deliverAutoSend = autoSendWhenFinished)
                return
            }
            if (error == SpeechRecognizer.ERROR_NO_MATCH || error == SpeechRecognizer.ERROR_SPEECH_TIMEOUT) {
                // Keep live listening open when the user pauses between phrases.
                val stillListening = synchronized(lock) { sessionGen == gen && currentState.isListening }
                if (stillListening) {
                    startSpeechRecognizer(
                        context = context,
                        gen = gen,
                        useOnDevice = !fallenBackToSystemRecognizer && isOnDeviceAvailable(context),
                        usePipe = !fallenBackFromPipe,
                    )
                }
                return
            }
            handleRecognizerFallback(context, gen, usingOnDevice = usingOnDevice, usingPipe = usingPipe)
        }
    }

    private fun handleRecognizerFallback(
        context: Context,
        gen: Long,
        usingOnDevice: Boolean,
        usingPipe: Boolean,
    ) {
        if (!isCurrentGen(gen)) return
        if (usingOnDevice && !fallenBackToSystemRecognizer && SpeechRecognizer.isRecognitionAvailable(context)) {
            synchronized(lock) { fallenBackToSystemRecognizer = true }
            startSpeechRecognizer(context, gen, useOnDevice = false, usePipe = usingPipe)
            return
        }
        if (usingPipe && !fallenBackFromPipe && isAnyRecognizerAvailable(context)) {
            synchronized(lock) {
                fallenBackFromPipe = true
                closePipeLocked()
                // Release direct mic only if needed for non-piped system STT so mic isn't contended.
                captureJob?.cancel()
                captureJob = null
            }
            startSpeechRecognizer(
                context = context,
                gen = gen,
                useOnDevice = !fallenBackToSystemRecognizer && isOnDeviceAvailable(context),
                usePipe = false,
            )
            return
        }
        // Keep real AudioRecord RMS alive even if platform STT service is unavailable on this headset ROM.
        synchronized(lock) {
            closePipeLocked()
        }
        mainHandler.post { destroyRecognizerOnMain() }
        updateStateIfGen(gen) { it.copy(speechRecognizerAvailable = false) }
    }

    private fun finalizeToIdle(gen: Long, deliverAutoSend: Boolean) {
        val textToSend: String?
        synchronized(lock) {
            if (sessionGen != gen) return
            finishTimeoutJob?.cancel()
            finishTimeoutJob = null
            teardownLocked(destroyRecognizer = true)
            val merged = VoiceRmsMath.appendTranscript(currentState.finalTranscript, currentState.partialTranscript)
            textToSend = if (deliverAutoSend && merged.isNotBlank()) merged else null
            currentState = currentState.copy(
                status = VoiceCaptureStatus.Idle,
                isListening = false,
                rmsAmplitude = 0f,
                waveformBands = List(VoiceRmsMath.WAVEFORM_BAND_COUNT) { 0f },
                aecAttached = false,
                isSpeechDetected = false,
                partialTranscript = "",
                finalTranscript = if (textToSend != null) "" else merged,
            )
            onStateChanged(currentState)
        }
        if (textToSend != null) {
            onAutoSendTranscript(textToSend)
        }
    }

    private fun buildRecognizerIntent(languageTag: String, audioReadFd: ParcelFileDescriptor?): Intent =
        Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
            putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
            putExtra(RecognizerIntent.EXTRA_MAX_RESULTS, 3)
            val bcp47 = when (languageTag) {
                SpatialLocale.ZH_HANS -> "zh-CN"
                SpatialLocale.JA -> "ja-JP"
                SpatialLocale.EN -> "en-US"
                else -> Locale.getDefault().toLanguageTag()
            }
            putExtra(RecognizerIntent.EXTRA_LANGUAGE, bcp47)
            putExtra(RecognizerIntent.EXTRA_LANGUAGE_PREFERENCE, bcp47)
            if (audioReadFd != null) {
                putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE, audioReadFd)
                putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_CHANNEL_COUNT, 1)
                putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_ENCODING, AUDIO_ENCODING)
                putExtra(RecognizerIntent.EXTRA_AUDIO_SOURCE_SAMPLING_RATE, SAMPLE_RATE_HZ)
            }
        }

    private fun isOnDeviceAvailable(context: Context): Boolean =
        runCatching { SpeechRecognizer.isOnDeviceRecognitionAvailable(context) }.getOrDefault(false)

    private fun isAnyRecognizerAvailable(context: Context): Boolean =
        isOnDeviceAvailable(context) ||
            runCatching { SpeechRecognizer.isRecognitionAvailable(context) }.getOrDefault(false)

    private fun stopAudioCaptureOnlyLocked() {
        captureJob?.cancel()
        captureJob = null
        closePipeLocked()
    }

    private fun teardownLocked(destroyRecognizer: Boolean) {
        finishTimeoutJob?.cancel()
        finishTimeoutJob = null
        captureJob?.cancel()
        captureJob = null
        closePipeLocked()
        if (destroyRecognizer) {
            val rec = speechRecognizer
            speechRecognizer = null
            if (rec != null) {
                mainHandler.post {
                    ignoreError { rec.cancel() }
                    ignoreError { rec.destroy() }
                }
            }
        }
    }

    private fun destroyRecognizerOnMain() {
        val rec = synchronized(lock) {
            val prev = speechRecognizer
            speechRecognizer = null
            prev
        }
        if (rec != null) {
            ignoreError { rec.cancel() }
            ignoreError { rec.destroy() }
        }
    }

    private fun closePipeOutputLocked(gen: Long) {
        synchronized(lock) {
            if (sessionGen != gen) return
            ignoreError { audioPipeOutput?.close() }
            audioPipeOutput = null
            ignoreError { audioPipeWriteFd?.close() }
            audioPipeWriteFd = null
        }
    }

    private fun closePipeLocked() {
        ignoreError { audioPipeOutput?.close() }
        audioPipeOutput = null
        ignoreError { audioPipeWriteFd?.close() }
        audioPipeWriteFd = null
        ignoreError { audioPipeReadFd?.close() }
        audioPipeReadFd = null
    }

    private inline fun ignoreError(block: () -> Unit) {
        try {
            block()
        } catch (_: Throwable) {
            // Best-effort cleanup of audio/recognizer resources.
        }
    }

    private fun isCurrentGen(gen: Long): Boolean = synchronized(lock) { sessionGen == gen }

    private fun updateState(transform: (VoiceOrbState) -> VoiceOrbState) {
        synchronized(lock) {
            currentState = transform(currentState)
            onStateChanged(currentState)
        }
    }

    private fun updateStateIfGen(gen: Long, transform: (VoiceOrbState) -> VoiceOrbState) {
        synchronized(lock) {
            if (sessionGen != gen) return
            currentState = transform(currentState)
            onStateChanged(currentState)
        }
    }

    private fun extractFinalText(results: Bundle?): String =
        results?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)
            ?.firstOrNull { it.isNotBlank() }
            ?.trim()
            .orEmpty()

    private fun extractPartialText(partial: Bundle?): String {
        if (partial == null) return ""
        val stable = extractFinalText(partial)
        val unstable = partial.getStringArrayList(EXTRA_UNSTABLE_TEXT)
            ?.firstOrNull { it.isNotBlank() }
            ?.trim()
            .orEmpty()
        return VoiceRmsMath.appendTranscript(stable, unstable)
    }

    companion object {
        const val SAMPLE_RATE_HZ = 16_000
        private const val CHANNEL_CONFIG = AudioFormat.CHANNEL_IN_MONO
        private const val AUDIO_ENCODING = AudioFormat.ENCODING_PCM_16BIT
        private const val FRAME_SAMPLES = 320 // 20 ms at 16 kHz
        private const val UI_PUBLISH_INTERVAL_NS = 33_000_000L // ~30 fps orb updates
        private const val FINISH_GRACE_MS = 1_800L
        private const val EXTRA_UNSTABLE_TEXT = "android.speech.extra.UNSTABLE_TEXT"
    }
}
