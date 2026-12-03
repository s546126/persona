package persona.spacepro.ui

import android.annotation.SuppressLint
import android.graphics.Color as AndroidColor
import android.net.http.SslError
import android.os.Handler
import android.os.Looper
import android.webkit.JavascriptInterface
import android.webkit.SslErrorHandler
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import com.pico.spatial.ui.design.Button
import com.pico.spatial.ui.design.ButtonDefaults
import com.pico.spatial.ui.design.PicoTheme
import com.pico.spatial.ui.design.Text
import com.pico.spatial.ui.design.TextField
import com.pico.spatial.ui.design.TitleBar
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import persona.spacepro.R
import persona.spacepro.i18n.SpatialLocale
import persona.spacepro.remote.HubScreenPage
import persona.spacepro.remote.HubTlsPin
import persona.spacepro.remote.ScreenKeysyms
import persona.spacepro.remote.ScreenPageEvent
import persona.spacepro.remote.ScreenPageEvents
import persona.spacepro.remote.ScreenPageScripts
import persona.spacepro.remote.ScreenPhase
import persona.spacepro.state.RemoteScreenTarget
import persona.spacepro.state.SpatialAppController

private enum class PinPreflightState {
    Checking,
    Verified,
    Failed,
}

/**
 * Independent floating spatial Remote Screen / VNC WindowContainer (`persona_remote_screen_window`).
 * Renders live hub-relayed `/screen/<machine>` streams (with SPKI pin verification before loading `#token=`)
 * or a clearly scoped offline Demo spatial display preview, wrapped with SpacePro localization.
 */
@Composable
fun RemoteScreenWindow(
    controller: SpatialAppController,
    boundMachineId: String? = null,
    modifier: Modifier = Modifier,
) {
    val state by controller.state.collectAsState()
    val baseContext = LocalContext.current
    val localizedContext = remember(baseContext, state.selectedLanguageTag) {
        SpatialLocale.wrapContext(baseContext, state.selectedLanguageTag)
    }
    // Keep boundMachineId strict so switching hubs never retargets machine A's window to machine B.
    val target = if (boundMachineId != null) {
        state.remoteScreenTargetFor(boundMachineId)
    } else {
        state.remoteScreenTarget
    }
    var reloadNonce by remember { mutableIntStateOf(0) }
    val page = remember { ScreenPageHandle() }
    var typing by remember { mutableStateOf(false) }
    var typed by remember { mutableStateOf("") }
    var keysNote by remember { mutableStateOf<ScreenPageScripts.KeysNote?>(null) }
    // A "still connecting" note goes once the page reports it is live.
    val screenPhase = target?.phase
    LaunchedEffect(screenPhase) {
        if (screenPhase != null) keysNote = ScreenPageScripts.keysNoteAfterPhase(keysNote, screenPhase)
    }
    // The Type bar and chord buttons reach a live page only while the user has taken control.
    val canType = target != null && !target.demoMode && !target.viewOnly
    val keysReachPage = target != null && target.phase.takesKeys
    val sendTyped: () -> Unit = {
        val text = typed
        if (text.isNotEmpty() && keysReachPage) {
            page.evaluate(ScreenPageScripts.sendKeys(ScreenKeysyms.ofText(text, enter = true))) { result ->
                val outcome = ScreenPageScripts.keysResult(result)
                // Only keys the page took clear the field; anything else keeps the text to send again.
                keysNote = ScreenPageScripts.keysNote(outcome, typedText = true)
                if (outcome == ScreenPageScripts.KeysResult.Sent) typed = ""
            }
        }
    }
    val pressChord: (Int) -> Unit = { keysym ->
        val modifiers = if (keysym == ScreenKeysyms.ESCAPE || keysym == ScreenKeysyms.TAB) {
            IntArray(0)
        } else {
            intArrayOf(ScreenKeysyms.shortcutModifier(target?.os))
        }
        page.evaluate(ScreenPageScripts.pressKey(keysym, modifiers)) { result ->
            keysNote = ScreenPageScripts.keysNote(ScreenPageScripts.keysResult(result), typedText = false)
        }
    }

    CompositionLocalProvider(LocalContext provides localizedContext) {
        Column(
            modifier = modifier.fillMaxSize().glassCardSurface(SpatialGlass.Window, SpatialTokens.WindowRadius),
            verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
        ) {
            TitleBar(
                title = {
                    Text(
                        text = if (target != null) {
                            stringResource(R.string.spacepro_remote_screen_title, target.machineName)
                        } else {
                            stringResource(R.string.spacepro_open_remote_screen)
                        },
                        style = spatialTitleStyle(),
                        maxLines = 1,
                    )
                },
                trailingActions = {
                    if (target != null) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            val phaseWords = if (target.demoMode) null else phaseWordsRes(target.phase)
                            if (phaseWords != null) {
                                Text(
                                    text = stringResource(phaseWords),
                                    style = spatialMetaStyle(),
                                    color = PicoTheme.colorScheme.labelSecondary,
                                    maxLines = 1,
                                )
                            }
                            if (canType) {
                                Button(
                                    onClick = {
                                        typing = !typing
                                        // Closing the Type bar hands the keyboard back to the page.
                                        if (!typing) page.refocus()
                                    },
                                    size = ButtonDefaults.Regular,
                                    modifier = Modifier.spatialHitTarget(),
                                    leadingIcon = { SpatialLeadingIcon(R.drawable.ic_spacepro_keyboard) },
                                ) {
                                    Text(text = stringResource(R.string.spacepro_remote_screen_type), style = spatialBodyStyle(), maxLines = 1)
                                }
                            }
                            Button(
                                onClick = { controller.toggleRemoteScreenViewOnly(target.machineId) },
                                size = ButtonDefaults.Regular,
                                modifier = Modifier.spatialHitTarget(),
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = if (target.viewOnly) PicoTheme.colorScheme.fillSecondary else PicoTheme.colorScheme.fillPrimary,
                                    contentColor = if (target.viewOnly) PicoTheme.colorScheme.labelPrimary else PicoTheme.colorScheme.labelPrimaryLight,
                                ),
                            ) {
                                Text(
                                    text = stringResource(
                                        if (target.viewOnly) R.string.spacepro_remote_screen_view_only
                                        else R.string.spacepro_remote_screen_control,
                                    ),
                                    style = spatialBodyStyle(),
                                    maxLines = 1,
                                )
                            }
                            if (!target.demoMode && target.phase.offersReconnect) {
                                Button(
                                    onClick = {
                                        keysNote = null
                                        controller.setRemoteScreenPhase(target.machineId, ScreenPhase.Unknown)
                                        reloadNonce++
                                    },
                                    size = ButtonDefaults.Regular,
                                    modifier = Modifier.spatialHitTarget(),
                                    leadingIcon = { SpatialLeadingIcon(R.drawable.ic_spacepro_refresh) },
                                ) {
                                    Text(text = stringResource(R.string.spacepro_remote_screen_reconnect), style = spatialBodyStyle(), maxLines = 1)
                                }
                            }
                        }
                    }
                },
            )

            if (target == null) {
                // A bound window whose machine has not reached this client yet (cold-start deep link, reconnect) waits
                // for it; once the hub has listed its computers and this one is not among them, it says so instead.
                Box(modifier = Modifier.weight(1f).fillMaxWidth().padding(32.dp), contentAlignment = Alignment.Center) {
                    Text(
                        text = stringResource(
                            when {
                                boundMachineId == null || state.remoteScreenCredentials == null -> R.string.spacepro_remote_screen_empty
                                state.machines.isEmpty() -> R.string.spacepro_remote_screen_waiting_machine
                                else -> R.string.spacepro_remote_screen_unknown_machine
                            },
                        ),
                        style = spatialBodyStyle(),
                        color = PicoTheme.colorScheme.labelSecondary,
                    )
                }
                return@CompositionLocalProvider
            }

            if (canType && typing) {
                RemoteScreenTypeBar(
                    typed = typed,
                    keysNote = keysNote,
                    keysReachPage = keysReachPage,
                    onTypedChange = { typed = it },
                    onSend = sendTyped,
                    onChord = pressChord,
                    usesCtrl = ScreenKeysyms.shortcutModifier(target.os) == ScreenKeysyms.CONTROL_L,
                    modifier = Modifier.fillMaxWidth().padding(horizontal = SpatialTokens.WindowContentInset),
                )
            }

            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(
                        start = SpatialTokens.WindowContentInset,
                        end = SpatialTokens.WindowContentInset,
                        bottom = SpatialTokens.WindowContentInset,
                    ),
            ) {
                val hubUrl = target.hubUrl
                val bearer = target.bearerToken
                if (!target.demoMode && !hubUrl.isNullOrBlank() && !bearer.isNullOrBlank()) {
                    val allowedUrl = HubScreenPage.isAllowedHubUrl(hubUrl)
                    val expectedPin = target.hubFingerprint?.takeIf(String::isNotBlank)
                    // #21352: a system-trusted hub, or plain http on loopback, needs no SPKI preflight.
                    val pinForPreflight = if (
                        allowedUrl &&
                        !target.systemTrusted &&
                        hubUrl.startsWith("https://", ignoreCase = true)
                    ) {
                        expectedPin
                    } else {
                        null
                    }

                    var pinState by remember(hubUrl, pinForPreflight, allowedUrl, reloadNonce) {
                        mutableStateOf(
                            when {
                                !allowedUrl -> PinPreflightState.Failed
                                pinForPreflight != null -> PinPreflightState.Checking
                                else -> PinPreflightState.Verified
                            },
                        )
                    }

                    LaunchedEffect(hubUrl, pinForPreflight, allowedUrl, reloadNonce) {
                        if (!allowedUrl) {
                            pinState = PinPreflightState.Failed
                            return@LaunchedEffect
                        }
                        if (pinForPreflight == null) {
                            pinState = PinPreflightState.Verified
                            return@LaunchedEffect
                        }
                        pinState = PinPreflightState.Checking
                        val ok = withContext(Dispatchers.IO) {
                            HubTlsPin.verifyPinnedHubTls(hubUrl, pinForPreflight)
                        }
                        pinState = if (ok) PinPreflightState.Verified else PinPreflightState.Failed
                    }

                    when (pinState) {
                        PinPreflightState.Checking -> Box(
                            modifier = Modifier
                                .fillMaxSize()
                                .readingSurface()
                                .padding(24.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = stringResource(R.string.spacepro_connecting_badge),
                                style = spatialBodyStyle(),
                                color = PicoTheme.colorScheme.labelSecondary,
                            )
                        }

                        PinPreflightState.Failed -> Box(
                            modifier = Modifier
                                .fillMaxSize()
                                .clip(RoundedCornerShape(SpatialTokens.CardRadius))
                                .background(SpatialAccents.DangerContainer)
                                .padding(24.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = stringResource(R.string.spacepro_remote_screen_pin_failed),
                                style = spatialBodyStyle(),
                                color = SpatialAccents.DangerRed,
                            )
                        }

                        PinPreflightState.Verified -> {
                            val streamUrl = remember(hubUrl, target.machineId, target.machineName, bearer, reloadNonce) {
                                HubScreenPage.url(
                                    hubBaseUrl = hubUrl,
                                    machineId = target.machineId,
                                    machineName = target.machineName,
                                    token = bearer,
                                    reload = reloadNonce,
                                )
                            }
                            HubRemoteScreenWebView(
                                allowedHubUrl = hubUrl,
                                streamUrl = streamUrl,
                                viewOnly = target.viewOnly,
                                hubFingerprint = expectedPin,
                                reloadNonce = reloadNonce,
                                page = page,
                                onPhase = { phase -> controller.setRemoteScreenPhase(target.machineId, phase) },
                                modifier = Modifier.fillMaxSize(),
                            )
                        }
                    }
                } else {
                    DemoRemoteScreenCanvas(target = target)
                }
            }
        }
    }
}

/** The title bar's plain state word for the page's phase; nothing before the page has said where it stands. */
private fun phaseWordsRes(phase: ScreenPhase): Int? = when (phase) {
    ScreenPhase.Checking, ScreenPhase.Connecting -> R.string.spacepro_remote_screen_phase_connecting
    ScreenPhase.SignIn -> R.string.spacepro_remote_screen_phase_signin
    ScreenPhase.Live -> R.string.spacepro_remote_screen_phase_live
    ScreenPhase.Closed -> R.string.spacepro_remote_screen_phase_closed
    ScreenPhase.Blocked -> R.string.spacepro_remote_screen_phase_blocked
    ScreenPhase.Unknown -> null
}

/**
 * The Type bar: the headset's system keyboard types into a field here (it cannot reach a WebView canvas), and Send
 * hands the text to the page as keysyms followed by Return. The chord buttons are the Apple client's set, with Ctrl in
 * place of ⌘ on a Linux or Windows computer.
 */
@Composable
private fun RemoteScreenTypeBar(
    typed: String,
    keysNote: ScreenPageScripts.KeysNote?,
    keysReachPage: Boolean,
    onTypedChange: (String) -> Unit,
    onSend: () -> Unit,
    onChord: (Int) -> Unit,
    usesCtrl: Boolean,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
        ) {
            TextField(
                value = typed,
                onValueChange = onTypedChange,
                modifier = Modifier.weight(1f).defaultMinSize(minHeight = SpatialTokens.HitMin),
                placeholder = { Text(text = stringResource(R.string.spacepro_remote_screen_type_hint), style = spatialMetaStyle()) },
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { onSend() }),
            )
            Button(
                onClick = onSend,
                enabled = typed.isNotEmpty() && keysReachPage,
                size = ButtonDefaults.Regular,
                modifier = Modifier.spatialHitTarget(),
                colors = ButtonDefaults.buttonColors(
                    containerColor = PicoTheme.colorScheme.fillPrimary,
                    contentColor = PicoTheme.colorScheme.labelPrimaryLight,
                ),
                leadingIcon = { SpatialLeadingIcon(R.drawable.ic_spacepro_send) },
            ) {
                Text(text = stringResource(R.string.spacepro_remote_screen_send), style = spatialBodyStyle(), maxLines = 1)
            }
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
        ) {
            val copyLabel = if (usesCtrl) R.string.spacepro_remote_screen_key_ctrl_c else R.string.spacepro_remote_screen_key_cmd_c
            val pasteLabel = if (usesCtrl) R.string.spacepro_remote_screen_key_ctrl_v else R.string.spacepro_remote_screen_key_cmd_v
            ChordButton(copyLabel, keysReachPage) { onChord('c'.code) }
            ChordButton(pasteLabel, keysReachPage) { onChord('v'.code) }
            ChordButton(R.string.spacepro_key_esc, keysReachPage) { onChord(ScreenKeysyms.ESCAPE) }
            ChordButton(R.string.spacepro_key_tab, keysReachPage) { onChord(ScreenKeysyms.TAB) }
            if (keysNote != null) {
                Text(
                    text = stringResource(
                        when (keysNote) {
                            ScreenPageScripts.KeysNote.HubTooOld -> R.string.spacepro_remote_screen_hub_too_old
                            ScreenPageScripts.KeysNote.TextKept -> R.string.spacepro_remote_screen_type_not_ready
                            ScreenPageScripts.KeysNote.TryAgain -> R.string.spacepro_remote_screen_keys_not_ready
                        },
                    ),
                    style = spatialMetaStyle(),
                    color = SpatialAccents.AttentionAmber,
                )
            }
        }
    }
}

@Composable
private fun ChordButton(label: Int, enabled: Boolean, onClick: () -> Unit) {
    Button(
        onClick = onClick,
        enabled = enabled,
        size = ButtonDefaults.Regular,
        modifier = Modifier.spatialHitTarget(),
    ) { Text(text = stringResource(label), style = spatialMetaStyle(), maxLines = 1) }
}

/**
 * The live page's WebView, for the Type bar and chord buttons, and the control state last applied to it. Main thread
 * only (Compose and the bridge's posted events).
 *
 * A hardware keyboard types into the page because the WebView itself holds focus while the person has control:
 * [applyControl] focuses it when control is taken and again after every new load (a new window, Reconnect), and
 * [refocus] gives focus back when the Type bar closes. Nothing forwards keys from Compose.
 */
private class ScreenPageHandle {
    var webView: WebView? = null
        private set
    private var control: Boolean? = null

    fun attach(view: WebView) {
        webView = view
        control = null
    }

    /** A new page load starts with control off: the next [applyControl] must apply it again, focus included. */
    fun reloaded() {
        control = null
    }

    fun detach(view: WebView) {
        if (webView === view) webView = null
    }

    /** Taking control focuses the page so a hardware keyboard types there; View only lets go of the keys. */
    fun applyControl(view: WebView, on: Boolean) {
        if (control == on) return
        control = on
        if (on) {
            view.evaluateJavascript(ScreenPageScripts.focus(), null)
            view.requestFocus()
        } else {
            view.clearFocus()
        }
    }

    /** Gives the keyboard back to the page after something else in the window took focus, while control is on. */
    fun refocus() {
        val view = webView ?: return
        if (control != true) return
        view.evaluateJavascript(ScreenPageScripts.focus(), null)
        view.requestFocus()
    }

    fun evaluate(script: String, onResult: (String?) -> Unit) {
        webView?.evaluateJavascript(script) { result -> onResult(result) }
    }
}

/**
 * `window.personaScreenAndroid`: the page's `toApp` messages, one JSON string each. Called on WebView's own thread;
 * events are parsed with a strict shape there and handled on the main thread.
 */
private class ScreenPageBridge(private val onEvent: (ScreenPageEvent) -> Unit) {
    private val main = Handler(Looper.getMainLooper())

    @JavascriptInterface
    fun postMessage(json: String?) {
        val event = ScreenPageEvents.parse(json) ?: return
        main.post { onEvent(event) }
    }

    companion object {
        const val NAME = "personaScreenAndroid"
    }
}

@SuppressLint("SetJavaScriptEnabled", "JavascriptInterface")
@Composable
private fun HubRemoteScreenWebView(
    allowedHubUrl: String,
    streamUrl: String,
    viewOnly: Boolean,
    hubFingerprint: String?,
    reloadNonce: Int,
    page: ScreenPageHandle,
    onPhase: (ScreenPhase) -> Unit,
    modifier: Modifier = Modifier,
) {
    val loadKey = "$streamUrl::$reloadNonce"
    val currentOnPhase by rememberUpdatedState(onPhase)
    val currentViewOnly by rememberUpdatedState(viewOnly)
    // A fresh load (a new window, Reconnect) has said nothing yet; a phase left from an earlier page would mislead.
    LaunchedEffect(loadKey) { currentOnPhase(ScreenPhase.Unknown) }
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(SpatialTokens.CardRadius)),
    ) {
        AndroidView(
            modifier = Modifier.fillMaxSize(),
            factory = { context ->
                SpatialVisibleWebView(context).apply {
                    setBackgroundColor(AndroidColor.parseColor("#090D16"))
                    isFocusable = true
                    isFocusableInTouchMode = true
                    settings.javaScriptEnabled = true
                    settings.domStorageEnabled = true
                    settings.mediaPlaybackRequiresUserGesture = false
                    settings.setSupportZoom(false)
                    // Safe only because the pinned client below keeps every other origin out, and the bridge takes one
                    // string it parses with a strict shape.
                    val view = this
                    addJavascriptInterface(
                        ScreenPageBridge { event ->
                            when (event) {
                                is ScreenPageEvent.Phase -> {
                                    // The page sets `personaScreen` just before it reports a phase, after onPageFinished
                                    // has run, so the headset's Control state is applied again here, where it can land.
                                    if (page.webView === view) {
                                        view.evaluateJavascript(ScreenPageScripts.setControl(!currentViewOnly), null)
                                        if (!currentViewOnly) view.evaluateJavascript(ScreenPageScripts.focus(), null)
                                    }
                                    currentOnPhase(event.kind)
                                }
                                // The headset keeps no sign-in: the page shows its own form.
                                ScreenPageEvent.CredentialsWanted -> if (page.webView === view) {
                                    view.evaluateJavascript(ScreenPageScripts.signInWithForm(), null)
                                }
                                // Nothing is kept here, so there is nothing to unlock with, store or forget.
                                ScreenPageEvent.Unlock, ScreenPageEvent.Forget, is ScreenPageEvent.CredentialsWorked -> Unit
                            }
                        },
                        ScreenPageBridge.NAME,
                    )
                    webViewClient = createPinnedHubWebViewClient(
                        allowedHubUrl = allowedHubUrl,
                        hubFingerprint = hubFingerprint,
                        initialViewOnly = viewOnly,
                    )
                    page.attach(this)
                    tag = loadKey
                    loadUrl(streamUrl)
                    // The headset's window can report itself hidden; keep the stream's timers running while it shows.
                    onResume()
                    resumeTimers()
                }
            },
            update = { webView ->
                webView.onResume()
                webView.webViewClient = createPinnedHubWebViewClient(
                    allowedHubUrl = allowedHubUrl,
                    hubFingerprint = hubFingerprint,
                    initialViewOnly = viewOnly,
                )
                if (webView.tag != loadKey) {
                    webView.tag = loadKey
                    page.reloaded()
                    webView.loadUrl(streamUrl)
                } else {
                    webView.evaluateJavascript(ScreenPageScripts.setControl(!viewOnly), null)
                }
                page.applyControl(webView, on = !viewOnly)
            },
            onRelease = { webView ->
                page.detach(webView)
                webView.onPause()
                webView.removeJavascriptInterface(ScreenPageBridge.NAME)
                webView.stopLoading()
                webView.loadUrl("about:blank")
                webView.destroy()
            },
        )
    }
}

private fun createPinnedHubWebViewClient(
    allowedHubUrl: String,
    hubFingerprint: String?,
    initialViewOnly: Boolean,
): WebViewClient = object : WebViewClient() {
    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
        val targetUrl = request.url?.toString()
        // Block cross-origin navigations or redirects so `#token=` never escapes the paired hub origin.
        return !HubScreenPage.isSameHubOrigin(targetUrl, allowedHubUrl)
    }

    override fun onPageFinished(view: WebView, url: String?) {
        super.onPageFinished(view, url)
        view.evaluateJavascript(ScreenPageScripts.setControl(!initialViewOnly), null)
        if (!initialViewOnly) view.evaluateJavascript(ScreenPageScripts.focus(), null)
    }

    override fun onReceivedSslError(view: WebView, handler: SslErrorHandler, error: SslError) {
        val cert = error.certificate?.x509Certificate
        val pinned = cert != null && HubTlsPin.matchesSpki(cert.publicKey.encoded, hubFingerprint)
        if (pinned) {
            handler.proceed()
        } else {
            handler.cancel()
        }
    }
}

@Composable
private fun DemoRemoteScreenCanvas(
    target: RemoteScreenTarget,
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .readingSurface(fill = SpatialAccents.TerminalSurface, radius = SpatialTokens.WindowRadius)
            .padding(SpatialTokens.CardInset),
        verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
    ) {
        // Concentric inner viewport: WindowRadius (28dp) - CardInset (12dp) = CardRadius (16dp).
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .readingSurface()
                .padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
        ) {
            Text(
                text = target.machineName,
                style = spatialSubtitleStyle(),
                color = SpatialAccents.TerminalPrompt,
            )
            Text(
                text = stringResource(R.string.spacepro_remote_screen_demo_note),
                style = spatialBodyStyle(),
                color = SpatialAccents.TerminalText,
            )
            Text(
                text = stringResource(
                    if (target.viewOnly) R.string.spacepro_remote_screen_view_only
                    else R.string.spacepro_remote_screen_control,
                ),
                style = spatialMetaStyle(),
                color = SpatialAccents.UnreadBlue,
            )
        }
    }
}
