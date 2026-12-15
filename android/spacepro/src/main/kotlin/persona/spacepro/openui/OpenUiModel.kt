package persona.spacepro.openui

/**
 * OpenUI Lang 1.0 values, expressions, and the spatial render tree.
 *
 * The tree is pure data so chat can draw it with the PICO Spatial widgets Space Pro already
 * uses, and so JVM tests can assert structure without a headset.
 */
sealed interface OpenUiValue {
    data class Str(val text: String) : OpenUiValue
    data class Num(val value: Double) : OpenUiValue
    data class Bool(val value: Boolean) : OpenUiValue
    data object Null : OpenUiValue
    data class Arr(val items: List<OpenUiValue>) : OpenUiValue
    data class Obj(val fields: Map<String, OpenUiValue>) : OpenUiValue
    data object Unresolved : OpenUiValue

    fun asText(): String = when (this) {
        is Str -> text
        is Num -> formatOpenUiNumber(value)
        is Bool -> if (value) "true" else "false"
        is Arr -> items.joinToString(", ") { it.asText() }
        is Obj -> fields.entries.joinToString(", ") { (key, value) -> "$key: ${value.asText()}" }
        Null, Unresolved -> ""
    }
}

fun formatOpenUiNumber(value: Double): String {
    if (value.isNaN() || value.isInfinite()) return "0"
    val rounded = value.toLong()
    return if (value == rounded.toDouble() && value in -1.0e15..1.0e15) {
        rounded.toString()
    } else {
        value.toString()
    }
}

sealed interface OpenUiExpr {
    data class Lit(val value: OpenUiValue) : OpenUiExpr
    data class Ref(val name: String) : OpenUiExpr
    data class State(val name: String) : OpenUiExpr
    data class ArrExpr(val items: List<OpenUiExpr>) : OpenUiExpr
    data class MapExpr(val fields: List<Pair<String, OpenUiExpr>>) : OpenUiExpr
    data class Call(val name: String, val args: List<OpenUiExpr>, val function: Boolean) : OpenUiExpr
    data class Unary(val op: String, val target: OpenUiExpr) : OpenUiExpr
    data class Binary(val op: String, val left: OpenUiExpr, val right: OpenUiExpr) : OpenUiExpr
    data class Ternary(val cond: OpenUiExpr, val yes: OpenUiExpr, val no: OpenUiExpr) : OpenUiExpr
    data class Member(val target: OpenUiExpr, val field: String) : OpenUiExpr
    data class Index(val target: OpenUiExpr, val index: OpenUiExpr) : OpenUiExpr
}

/** A step inside `Action([...])` or a lone `@` action. Arguments stay as expressions until the click. */
sealed interface OpenUiStep {
    val captured: Map<String, OpenUiValue>

    data class Set(
        val state: String,
        val value: OpenUiExpr,
        override val captured: Map<String, OpenUiValue>,
    ) : OpenUiStep

    data class Reset(
        val states: List<String>,
        override val captured: Map<String, OpenUiValue> = emptyMap(),
    ) : OpenUiStep

    data class Run(
        val target: String,
        override val captured: Map<String, OpenUiValue> = emptyMap(),
    ) : OpenUiStep

    data class ToAssistant(
        val message: OpenUiExpr,
        val context: OpenUiExpr?,
        override val captured: Map<String, OpenUiValue>,
    ) : OpenUiStep

    data class OpenUrl(
        val url: OpenUiExpr,
        override val captured: Map<String, OpenUiValue>,
    ) : OpenUiStep

    data class Custom(
        val name: String,
        val args: List<OpenUiExpr>,
        override val captured: Map<String, OpenUiValue>,
    ) : OpenUiStep
}

sealed interface OpenUiHostEvent {
    data class ContinueConversation(val message: String, val context: OpenUiValue?) : OpenUiHostEvent
    data class OpenUrl(val url: String) : OpenUiHostEvent
    data class Custom(val name: String, val humanMessage: String) : OpenUiHostEvent
}

data class OpenUiStmt(
    val name: String,
    val state: Boolean,
    val expr: OpenUiExpr,
    val implicit: Boolean,
)

data class OpenUiError(
    val code: String,
    val statementId: String? = null,
    val detail: String = "",
)

data class OpenUiProgram(
    val statements: List<OpenUiStmt>,
    val errors: List<OpenUiError>,
    val incomplete: Boolean,
    val streaming: Boolean,
)

enum class OpenUiAxis { Vertical, Horizontal, Grid }

enum class OpenUiTextRole { Body, Title, Caption, Code, Emphasis }

sealed interface OpenUiNode {
    val id: String
}

data class OpenUiGroup(
    override val id: String,
    val axis: OpenUiAxis,
    val children: List<OpenUiNode>,
    val card: Boolean,
    val columns: Int = 1,
) : OpenUiNode

data class OpenUiHeading(
    override val id: String,
    val title: String,
    val subtitle: String,
) : OpenUiNode

data class OpenUiText(
    override val id: String,
    val text: String,
    val role: OpenUiTextRole,
) : OpenUiNode

data class OpenUiMetric(
    override val id: String,
    val label: String,
    val value: String,
    val hint: String,
) : OpenUiNode

data class OpenUiBadge(
    override val id: String,
    val label: String,
    val tone: String,
) : OpenUiNode

data class OpenUiButton(
    override val id: String,
    val label: String,
    val steps: List<OpenUiStep>,
    val destructive: Boolean,
    val variant: String,
) : OpenUiNode

data class OpenUiButtonRow(
    override val id: String,
    val buttons: List<OpenUiButton>,
    val vertical: Boolean,
) : OpenUiNode

data class OpenUiTable(
    override val id: String,
    val columns: List<String>,
    val rows: List<List<String>>,
) : OpenUiNode

data class OpenUiChart(
    override val id: String,
    val labels: List<String>,
    val values: List<Double>,
    val line: Boolean,
) : OpenUiNode

data class OpenUiProgress(
    override val id: String,
    val label: String,
    val fraction: Double,
) : OpenUiNode

data class OpenUiField(
    override val id: String,
    val label: String,
    val placeholder: String,
    val state: String?,
    val secret: Boolean,
    val value: String,
) : OpenUiNode

data class OpenUiSelect(
    override val id: String,
    val label: String,
    val state: String?,
    val options: List<String>,
    val value: String,
) : OpenUiNode

data class OpenUiCallout(
    override val id: String,
    val tone: String,
    val title: String,
    val body: String,
) : OpenUiNode

data class OpenUiDivider(override val id: String) : OpenUiNode

data class OpenUiTab(val id: String, val label: String, val child: OpenUiNode?)

data class OpenUiTabs(override val id: String, val tabs: List<OpenUiTab>) : OpenUiNode

data class OpenUiFallback(override val id: String, val text: String) : OpenUiNode

data class OpenUiDocument(
    val root: OpenUiNode?,
    val errors: List<OpenUiError>,
    val unresolved: List<String>,
    val orphans: List<String>,
    val incomplete: Boolean,
    val state: Map<String, OpenUiValue> = emptyMap(),
) {
    companion object {
        val Empty = OpenUiDocument(
            root = null,
            errors = emptyList(),
            unresolved = emptyList(),
            orphans = emptyList(),
            incomplete = false,
        )
    }
}

fun OpenUiNode.collect(): List<OpenUiNode> {
    val out = ArrayList<OpenUiNode>()
    fun walk(node: OpenUiNode) {
        out += node
        when (node) {
            is OpenUiGroup -> node.children.forEach(::walk)
            is OpenUiButtonRow -> node.buttons.forEach(::walk)
            is OpenUiTabs -> node.tabs.forEach { tab -> tab.child?.let(::walk) }
            else -> Unit
        }
    }
    walk(this)
    return out
}

/** http and https only, with no whitespace or control characters. */
fun sanitizeOpenUiUrl(raw: String): String? {
    val candidate = raw.trim()
    if (candidate.isEmpty() || candidate.length > 2048) return null
    if (candidate.any { it.isISOControl() || it.isWhitespace() }) return null
    val scheme = candidate.substringBefore(':', missingDelimiterValue = "").lowercase()
    if (scheme != "http" && scheme != "https") return null
    val marker = "$scheme://"
    if (!candidate.startsWith(marker, ignoreCase = true)) return null
    val rest = candidate.substring(marker.length)
    val host = rest.substringBefore('/').substringBefore('?').substringBefore('#')
    if (host.isBlank() || host.startsWith('.')) return null
    return candidate
}
