package persona.spacepro.openui

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.pico.spatial.ui.design.Button
import com.pico.spatial.ui.design.ButtonDefaults
import com.pico.spatial.ui.design.LinearProgressIndicator
import com.pico.spatial.ui.design.PicoTheme
import com.pico.spatial.ui.design.Text
import com.pico.spatial.ui.design.TextField
import com.pico.spatial.ui.foundation.hover.spatialHoverEffect
import persona.spacepro.R
import persona.spacepro.ui.LocalSpatialPalette
import persona.spacepro.ui.SpatialTokens
import persona.spacepro.ui.rememberSpatialConfirmHaptic
import persona.spacepro.ui.spatialBodyStyle
import persona.spacepro.ui.spatialHitTarget
import persona.spacepro.ui.spatialMetaStyle
import persona.spacepro.ui.spatialSubtitleStyle
import persona.spacepro.ui.spatialTitleStyle

/**
 * Draws an OpenUI Lang block with the PICO Spatial widgets already used in Space Pro chat.
 * A still-streaming block keeps the previous finished statement when the tail is only a
 * partial rewrite, so the card does not blank out between tokens.
 */
@Composable
fun OpenUiSpatialBlock(
    source: String,
    streaming: Boolean,
    modifier: Modifier = Modifier,
    onAction: ((OpenUiHostEvent) -> Unit)? = null,
) {
    val session = remember { OpenUiSession() }
    var tick by remember { mutableIntStateOf(0) }
    val document = remember(source, streaming, tick) { session.sync(source, streaming) }
    val root = document.root
    if (root == null) {
        if (!streaming && source.isNotBlank()) {
            Text(
                text = stringResource(R.string.spacepro_openui_unavailable),
                style = spatialBodyStyle(),
                color = PicoTheme.colorScheme.labelSecondary,
                modifier = modifier,
            )
        }
        return
    }
    OpenUiNodeView(
        node = root,
        session = session,
        onAction = onAction,
        onChanged = { tick++ },
        modifier = modifier,
    )
}

@Composable
private fun OpenUiNodeView(
    node: OpenUiNode,
    session: OpenUiSession,
    onAction: ((OpenUiHostEvent) -> Unit)?,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    when (node) {
        is OpenUiGroup -> GroupView(node, session, onAction, onChanged, modifier)
        is OpenUiHeading -> HeadingView(node, modifier)
        is OpenUiText -> TextView(node, modifier)
        is OpenUiMetric -> MetricView(node, modifier)
        is OpenUiBadge -> BadgeView(node, modifier)
        is OpenUiButton -> ButtonView(node, session, onAction, onChanged, modifier)
        is OpenUiButtonRow -> ButtonRowView(node, session, onAction, onChanged, modifier)
        is OpenUiTable -> TableView(node, modifier)
        is OpenUiChart -> ChartView(node, modifier)
        is OpenUiProgress -> ProgressView(node, modifier)
        is OpenUiField -> FieldView(node, session, onChanged, modifier)
        is OpenUiSelect -> SelectView(node, session, onChanged, modifier)
        is OpenUiCallout -> CalloutView(node, modifier)
        is OpenUiDivider -> DividerView(modifier)
        is OpenUiTabs -> TabsView(node, session, onAction, onChanged, modifier)
        is OpenUiFallback -> FallbackView(node, modifier)
    }
}

@Composable
private fun GroupView(
    node: OpenUiGroup,
    session: OpenUiSession,
    onAction: ((OpenUiHostEvent) -> Unit)?,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    if (node.children.isEmpty() && !node.card) return
    val palette = LocalSpatialPalette.current
    val shape = RoundedCornerShape(if (node.card) SpatialTokens.CardRadius else SpatialTokens.ControlRadius)
    val body: @Composable () -> Unit = {
        if (node.axis == OpenUiAxis.Horizontal) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
                verticalAlignment = Alignment.Top,
            ) {
                node.children.forEach { child ->
                    Box(modifier = Modifier.weight(1f)) {
                        OpenUiNodeView(child, session, onAction, onChanged)
                    }
                }
            }
        } else if (node.axis == OpenUiAxis.Grid) {
            val columns = node.columns.coerceIn(1, 4)
            Column(verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin)) {
                node.children.chunked(columns).forEach { row ->
                    Row(horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin), modifier = Modifier.fillMaxWidth()) {
                        row.forEach { child ->
                            Box(modifier = Modifier.weight(1f)) {
                                OpenUiNodeView(child, session, onAction, onChanged)
                            }
                        }
                    }
                }
            }
        } else {
            Column(verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapCozy)) {
                node.children.forEach { child ->
                    OpenUiNodeView(child, session, onAction, onChanged)
                }
            }
        }
    }
    if (node.card) {
        Column(
            modifier = modifier
                .fillMaxWidth()
                .clip(shape)
                .background(palette.cardSurface)
                .border(1.dp, palette.subtleBorder, shape)
                .padding(SpatialTokens.GapMin),
            verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapCozy),
        ) { body() }
    } else {
        Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapCozy)) { body() }
    }
}

@Composable
private fun HeadingView(node: OpenUiHeading, modifier: Modifier = Modifier) {
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        if (node.title.isNotBlank()) {
            Text(text = node.title, style = spatialTitleStyle(), color = PicoTheme.colorScheme.labelPrimary)
        }
        if (node.subtitle.isNotBlank()) {
            Text(text = node.subtitle, style = spatialBodyStyle(), color = PicoTheme.colorScheme.labelSecondary)
        }
    }
}

@Composable
private fun TextView(node: OpenUiText, modifier: Modifier = Modifier) {
    if (node.text.isBlank()) return
    val style = when (node.role) {
        OpenUiTextRole.Title -> spatialTitleStyle()
        OpenUiTextRole.Emphasis -> spatialSubtitleStyle()
        OpenUiTextRole.Caption -> spatialMetaStyle()
        OpenUiTextRole.Code -> spatialMetaStyle().copy(fontFamily = FontFamily.Monospace)
        OpenUiTextRole.Body -> spatialBodyStyle()
    }
    val color = if (node.role == OpenUiTextRole.Caption) PicoTheme.colorScheme.labelSecondary else PicoTheme.colorScheme.labelPrimary
    Text(text = node.text, style = style, color = color, modifier = modifier.fillMaxWidth())
}

@Composable
private fun MetricView(node: OpenUiMetric, modifier: Modifier = Modifier) {
    val palette = LocalSpatialPalette.current
    Column(
        modifier = modifier
            .widthIn(min = SpatialTokens.HitMin)
            .clip(RoundedCornerShape(SpatialTokens.ControlRadius))
            .background(palette.readingInset)
            .padding(horizontal = SpatialTokens.GapMin, vertical = SpatialTokens.GapCozy),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (node.label.isNotBlank()) {
            Text(text = node.label, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Text(text = node.value.ifBlank { "0" }, style = spatialTitleStyle(), color = palette.accent, maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (node.hint.isNotBlank()) {
            Text(text = node.hint, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelTertiary, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun BadgeView(node: OpenUiBadge, modifier: Modifier = Modifier) {
    if (node.label.isBlank()) return
    val palette = LocalSpatialPalette.current
    val tone = node.tone.lowercase()
    val bg = when {
        tone.contains("danger") || tone.contains("error") -> palette.dangerContainer
        tone.contains("warn") || tone.contains("caution") -> palette.cautionContainer
        else -> palette.controlFill
    }
    val ink = when {
        tone.contains("danger") || tone.contains("error") -> palette.dangerAccent
        tone.contains("warn") || tone.contains("caution") -> palette.cautionText
        else -> palette.accent
    }
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(SpatialTokens.PillRadius))
            .background(bg)
            .padding(horizontal = 12.dp, vertical = 6.dp),
    ) {
        Text(text = node.label, style = spatialMetaStyle().copy(fontWeight = FontWeight.SemiBold), color = ink, maxLines = 1)
    }
}

@Composable
private fun ButtonView(
    node: OpenUiButton,
    session: OpenUiSession,
    onAction: ((OpenUiHostEvent) -> Unit)?,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = LocalSpatialPalette.current
    val confirm = rememberSpatialConfirmHaptic()
    val context = LocalContext.current
    val uriHandler = LocalUriHandler.current
    val colors = if (node.destructive) {
        ButtonDefaults.buttonColors(containerColor = palette.dangerContainer, contentColor = palette.dangerAccent)
    } else if (node.variant.equals("secondary", true) || node.variant.equals("ghost", true)) {
        ButtonDefaults.buttonColors(containerColor = palette.controlFill, contentColor = palette.primaryInk)
    } else {
        ButtonDefaults.buttonColors()
    }
    Button(
        onClick = {
            confirm()
            session.press(node.id).forEach { event ->
                if (event is OpenUiHostEvent.OpenUrl) {
                    val opened = runCatching {
                        uriHandler.openUri(event.url)
                        true
                    }.getOrDefault(false)
                    if (!opened) {
                        val _ = runCatching {
                            context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(event.url)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                        }
                    }
                }
                onAction?.invoke(event)
            }
            onChanged()
        },
        modifier = modifier.spatialHitTarget().spatialHoverEffect().semantics { contentDescription = node.label },
        colors = colors,
    ) {
        Text(text = node.label.ifBlank { stringResource(R.string.spacepro_send) }, style = spatialBodyStyle(), maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun ButtonRowView(
    node: OpenUiButtonRow,
    session: OpenUiSession,
    onAction: ((OpenUiHostEvent) -> Unit)?,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val mixed = node.buttons.any { it.destructive } && node.buttons.any { !it.destructive }
    val gap = if (mixed) SpatialTokens.DestructiveGap else SpatialTokens.GapMin
    if (node.vertical) {
        Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(gap)) {
            node.buttons.forEach { ButtonView(it, session, onAction, onChanged) }
        }
    } else {
        Row(modifier = modifier, horizontalArrangement = Arrangement.spacedBy(gap), verticalAlignment = Alignment.CenterVertically) {
            node.buttons.forEach { ButtonView(it, session, onAction, onChanged) }
        }
    }
}

@Composable
private fun TableView(node: OpenUiTable, modifier: Modifier = Modifier) {
    if (node.columns.isEmpty() && node.rows.isEmpty()) return
    val palette = LocalSpatialPalette.current
    val shape = RoundedCornerShape(SpatialTokens.ControlRadius)
    Box(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(palette.codeCardBg)
            .border(1.dp, palette.subtleBorder, shape)
            .horizontalScroll(rememberScrollState()),
    ) {
        Column {
            if (node.columns.isNotEmpty()) {
                Row(
                    modifier = Modifier.background(palette.readingInset).padding(horizontal = 12.dp, vertical = 10.dp),
                    horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
                ) {
                    node.columns.forEach { cell ->
                        Text(text = cell, style = spatialMetaStyle().copy(fontWeight = FontWeight.SemiBold), color = palette.primaryInk, modifier = Modifier.widthIn(min = 96.dp, max = 220.dp), maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
            node.rows.forEach { row ->
                Box(modifier = Modifier.fillMaxWidth().height(1.dp).background(palette.subtleBorder))
                Row(modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp), horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin)) {
                    row.forEach { cell ->
                        Text(text = cell, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelPrimary, modifier = Modifier.widthIn(min = 96.dp, max = 220.dp))
                    }
                }
            }
        }
    }
}

@Composable
private fun ChartView(node: OpenUiChart, modifier: Modifier = Modifier) {
    if (node.values.isEmpty()) return
    val palette = LocalSpatialPalette.current
    val max = node.values.maxOrNull()?.coerceAtLeast(1.0) ?: 1.0
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (node.line) {
            Canvas(modifier = Modifier.fillMaxWidth().height(96.dp)) {
                val step = if (node.values.size <= 1) 0f else size.width / (node.values.size - 1)
                var previous: Offset? = null
                node.values.forEachIndexed { index, value ->
                    val point = Offset(
                        x = step * index,
                        y = size.height - ((value / max).toFloat().coerceIn(0f, 1f) * size.height),
                    )
                    val last = previous
                    if (last != null) {
                        drawLine(color = palette.accent, start = last, end = point, strokeWidth = 4f, cap = StrokeCap.Round)
                    }
                    previous = point
                }
            }
        } else {
            Row(
                modifier = Modifier.fillMaxWidth().height(120.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.Bottom,
            ) {
                node.values.forEach { value ->
                    val fraction = (value / max).toFloat().coerceIn(0.04f, 1f)
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .height(120.dp * fraction)
                            .clip(RoundedCornerShape(SpatialTokens.ControlRadius))
                            .background(palette.accent),
                    )
                }
            }
        }
        if (node.labels.isNotEmpty()) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                node.labels.take(node.values.size.coerceAtLeast(node.labels.size)).forEach { label ->
                    Text(text = label, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
private fun ProgressView(node: OpenUiProgress, modifier: Modifier = Modifier) {
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (node.label.isNotBlank()) {
            Text(text = node.label, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary)
        }
        LinearProgressIndicator(
            progress = { node.fraction.toFloat().coerceIn(0f, 1f) },
            modifier = Modifier.fillMaxWidth().height(8.dp).clip(RoundedCornerShape(SpatialTokens.PillRadius)),
        )
    }
}

@Composable
private fun FieldView(
    node: OpenUiField,
    session: OpenUiSession,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    var local by remember(node.id) { mutableStateOf(node.value) }
    val shown = if (node.state != null) node.value else local
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (node.label.isNotBlank()) {
            Text(text = node.label, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary)
        }
        TextField(
            value = shown,
            onValueChange = { next ->
                if (node.state != null) {
                    session.edit(node.state, next)
                    onChanged()
                } else {
                    local = next
                }
            },
            modifier = Modifier.fillMaxWidth().defaultMinSize(minHeight = SpatialTokens.HitMin),
            placeholder = { Text(text = node.placeholder, style = spatialMetaStyle()) },
            visualTransformation = if (node.secret) PasswordVisualTransformation() else VisualTransformation.None,
            singleLine = true,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SelectView(
    node: OpenUiSelect,
    session: OpenUiSession,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = LocalSpatialPalette.current
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (node.label.isNotBlank()) {
            Text(text = node.label, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary)
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            node.options.take(8).forEach { option ->
                val selected = option == node.value
                Button(
                    onClick = {
                        if (node.state != null) {
                            session.edit(node.state, option)
                            onChanged()
                        }
                    },
                    modifier = Modifier.spatialHitTarget(),
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (selected) palette.accent else palette.controlFill,
                        contentColor = if (selected) Color.White else palette.primaryInk,
                    ),
                ) {
                    Text(text = option, style = spatialMetaStyle(), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
private fun CalloutView(node: OpenUiCallout, modifier: Modifier = Modifier) {
    val palette = LocalSpatialPalette.current
    val tone = node.tone.lowercase()
    val bg = when {
        tone.contains("danger") || tone.contains("error") -> palette.dangerContainer
        tone.contains("warn") || tone.contains("caution") -> palette.cautionContainer
        else -> palette.readingInset
    }
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(SpatialTokens.ControlRadius))
            .background(bg)
            .padding(SpatialTokens.GapMin),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (node.title.isNotBlank()) {
            Text(text = node.title, style = spatialSubtitleStyle(), color = PicoTheme.colorScheme.labelPrimary)
        }
        if (node.body.isNotBlank()) {
            Text(text = node.body, style = spatialBodyStyle(), color = PicoTheme.colorScheme.labelSecondary)
        }
    }
}

@Composable
private fun DividerView(modifier: Modifier = Modifier) {
    val palette = LocalSpatialPalette.current
    Box(modifier = modifier.fillMaxWidth().padding(vertical = 4.dp).height(1.dp).background(palette.subtleBorder))
}

@Composable
private fun TabsView(
    node: OpenUiTabs,
    session: OpenUiSession,
    onAction: ((OpenUiHostEvent) -> Unit)?,
    onChanged: () -> Unit,
    modifier: Modifier = Modifier,
) {
    if (node.tabs.isEmpty()) return
    var selected by remember(node.id, node.tabs.size) { mutableIntStateOf(0) }
    val index = selected.coerceIn(0, node.tabs.lastIndex)
    val palette = LocalSpatialPalette.current
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapCozy)) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            node.tabs.forEachIndexed { tabIndex, tab ->
                val active = tabIndex == index
                Button(
                    onClick = { selected = tabIndex },
                    modifier = Modifier.spatialHitTarget(),
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (active) palette.accent else palette.controlFill,
                        contentColor = if (active) Color.White else palette.primaryInk,
                    ),
                ) {
                    Text(text = tab.label, style = spatialMetaStyle(), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
        node.tabs.getOrNull(index)?.child?.let { child ->
            OpenUiNodeView(child, session, onAction, onChanged)
        }
    }
}

@Composable
private fun FallbackView(node: OpenUiFallback, modifier: Modifier = Modifier) {
    val palette = LocalSpatialPalette.current
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(SpatialTokens.ControlRadius))
            .background(palette.readingInset)
            .padding(SpatialTokens.GapMin),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(
            text = stringResource(R.string.spacepro_openui_unavailable),
            style = spatialBodyStyle(),
            color = PicoTheme.colorScheme.labelSecondary,
        )
        if (node.text.isNotBlank()) {
            Text(text = node.text, style = spatialBodyStyle(), color = PicoTheme.colorScheme.labelPrimary)
        }
    }
}
