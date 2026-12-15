package persona.spacepro.openui

/**
 * Evaluates an OpenUI program into a render tree and runs button actions.
 *
 * Queries are not fetched: Space Pro has no OpenUI tool host, so a query stays at its default
 * and `@Run` is a no-op. `@ToAssistant` becomes a normal chat message. Unknown components keep
 * any words and nested parts they contain instead of dropping the page.
 */
object OpenUiRuntime {
    fun evaluate(program: OpenUiProgram, state: MutableMap<String, OpenUiValue> = LinkedHashMap(), userSet: Set<String> = emptySet()): OpenUiDocument {
        return Evaluator(program, state, userSet).document()
    }
}

class OpenUiSession {
    private val state = LinkedHashMap<String, OpenUiValue>()
    private val userSet = LinkedHashSet<String>()
    private val eventLog = ArrayList<OpenUiHostEvent>()
    private var source: String = ""
    private var streaming: Boolean = false
    var document: OpenUiDocument = OpenUiDocument.Empty
        private set

    fun sync(source: String, streaming: Boolean): OpenUiDocument {
        this.source = source
        this.streaming = streaming
        document = rebuild()
        return document
    }

    fun press(nodeId: String): List<OpenUiHostEvent> {
        val button = document.root?.collect()?.filterIsInstance<OpenUiButton>()?.firstOrNull { it.id == nodeId }
            ?: return emptyList()
        val steps = button.steps.ifEmpty {
            if (button.label.isBlank()) {
                emptyList()
            } else {
                listOf(
                    OpenUiStep.ToAssistant(
                        message = OpenUiExpr.Lit(OpenUiValue.Str(button.label)),
                        context = null,
                        captured = emptyMap(),
                    ),
                )
            }
        }
        val produced = dispatch(steps)
        document = rebuild()
        return produced
    }

    fun edit(stateName: String, text: String) {
        state[stateName] = OpenUiValue.Str(text.take(4_000))
        userSet += stateName
        document = rebuild()
    }

    fun state(): Map<String, OpenUiValue> = state.toMap()

    fun events(): List<OpenUiHostEvent> = eventLog.toList()

    private fun rebuild(): OpenUiDocument {
        val program = OpenUiLang.program(source, streaming)
        val doc = OpenUiRuntime.evaluate(program, state, userSet)
        return doc.copy(state = state.toMap())
    }

    private fun dispatch(steps: List<OpenUiStep>): List<OpenUiHostEvent> {
        val produced = ArrayList<OpenUiHostEvent>()
        val program = OpenUiLang.program(source, streaming = false)
        val evaluator = Evaluator(program, state, userSet)
        evaluator.prepare()
        for (step in steps) {
            when (step) {
                is OpenUiStep.Set -> {
                    val value = evaluator.evalWith(step.captured, step.value)
                    state[step.state] = if (value is OpenUiValue.Unresolved) OpenUiValue.Null else value
                    userSet += step.state
                }
                is OpenUiStep.Reset -> {
                    step.states.forEach { name ->
                        state[name] = evaluator.defaultOf(name)
                        userSet.remove(name)
                    }
                }
                is OpenUiStep.Run -> Unit
                is OpenUiStep.ToAssistant -> {
                    val message = evaluator.evalWith(step.captured, step.message).asText().trim()
                    val context = step.context?.let { evaluator.evalWith(step.captured, it) }
                    if (message.isNotEmpty()) {
                        produced += OpenUiHostEvent.ContinueConversation(message, context)
                    }
                }
                is OpenUiStep.OpenUrl -> {
                    val url = sanitizeOpenUiUrl(evaluator.evalWith(step.captured, step.url).asText())
                    if (url != null) produced += OpenUiHostEvent.OpenUrl(url)
                }
                is OpenUiStep.Custom -> {
                    val args = step.args.map { evaluator.evalWith(step.captured, it) }
                    val human = args.firstOrNull { it.asText().isNotBlank() }?.asText()?.trim().orEmpty().ifBlank { step.name }
                    produced += OpenUiHostEvent.Custom(step.name, human)
                }
            }
        }
        eventLog += produced
        if (eventLog.size > 100) {
            repeat(eventLog.size - 100) { eventLog.removeAt(0) }
        }
        return produced
    }
}

private class Evaluator(
    private val program: OpenUiProgram,
    private val state: MutableMap<String, OpenUiValue>,
    private val userSet: Set<String>,
) {
    private val byName = LinkedHashMap<String, OpenUiStmt>().apply {
        program.statements.forEach { this[it.name] = it }
    }
    private val errors = ArrayList<OpenUiError>().apply { addAll(program.errors) }
    private val unresolved = LinkedHashSet<String>()
    private val stack = HashSet<String>()
    private val locals = ArrayDeque<Pair<String, OpenUiValue>>()
    private var depth = 0
    private var nodes = 0
    private val defaults = LinkedHashMap<String, OpenUiValue>()

    fun document(): OpenUiDocument {
        applyDefaults()
        val root = entryNode()
        if (!program.streaming && root == null && program.statements.isNotEmpty() && errors.none { it.code == "no-root" }) {
            errors += OpenUiError("no-root")
        }
        return OpenUiDocument(
            root = root,
            errors = errors,
            unresolved = unresolved.toList(),
            orphans = orphans(root),
            incomplete = program.incomplete,
            state = state.toMap(),
        )
    }

    fun prepare() {
        applyDefaults()
    }

    fun defaultOf(name: String): OpenUiValue = defaults[name] ?: OpenUiValue.Null

    fun evalWith(captured: Map<String, OpenUiValue>, expr: OpenUiExpr): OpenUiValue {
        captured.forEach { (key, value) -> locals.addLast(key to value) }
        val value = try {
            eval(expr)
        } finally {
            repeat(captured.size) { if (locals.isNotEmpty()) locals.removeLast() }
        }
        return value
    }

    private fun applyDefaults() {
        for (stmt in program.statements) {
            if (!stmt.state) continue
            val value = eval(stmt.expr).let { if (it is OpenUiValue.Unresolved) OpenUiValue.Null else it }
            defaults[stmt.name] = value
            if (stmt.name !in userSet) state[stmt.name] = value
        }
    }

    private fun entryNode(): OpenUiNode? {
        val named = byName["root"]
        if (named != null && !named.state) {
            val node = evalStatement(named)
            if (node != null) return node
            if (!program.streaming) errors += OpenUiError("no-root", "root")
            return null
        }
        val fallback = program.statements.firstOrNull { stmt ->
            val call = stmt.expr as? OpenUiExpr.Call ?: return@firstOrNull false
            stmt.state.not() && call.function.not() && call.name in ROOTS
        } ?: return null
        if (!program.streaming) errors += OpenUiError("no-root", fallback.name, detail = "fallback")
        return evalStatement(fallback)
    }

    private fun orphans(root: OpenUiNode?): List<String> {
        val hasFallbackRoot = program.statements.any { stmt ->
            val call = stmt.expr as? OpenUiExpr.Call
            call != null && call.name in ROOTS
        }
        if (root == null || byName["root"] == null && hasFallbackRoot.not()) {
            return emptyList()
        }
        val entry = byName["root"] ?: program.statements.firstOrNull { stmt ->
            val call = stmt.expr as? OpenUiExpr.Call ?: return@firstOrNull false
            stmt.state.not() && call.name in ROOTS
        } ?: return emptyList()
        val reach = LinkedHashSet<String>()
        fun walk(expr: OpenUiExpr) {
            when (expr) {
                is OpenUiExpr.Ref -> if (reach.add(expr.name)) byName[expr.name]?.let { walk(it.expr) }
                is OpenUiExpr.ArrExpr -> expr.items.forEach(::walk)
                is OpenUiExpr.MapExpr -> expr.fields.forEach { walk(it.second) }
                is OpenUiExpr.Call -> expr.args.forEach(::walk)
                is OpenUiExpr.Unary -> walk(expr.target)
                is OpenUiExpr.Binary -> {
                    walk(expr.left)
                    walk(expr.right)
                }
                is OpenUiExpr.Ternary -> {
                    walk(expr.cond)
                    walk(expr.yes)
                    walk(expr.no)
                }
                is OpenUiExpr.Member -> walk(expr.target)
                is OpenUiExpr.Index -> {
                    walk(expr.target)
                    walk(expr.index)
                }
                else -> Unit
            }
        }
        reach += entry.name
        walk(entry.expr)
        return program.statements.map { it.name }.filter { name ->
            val stmt = byName[name] ?: return@filter false
            !stmt.state && !isQuery(stmt) && name !in reach
        }
    }

    private fun isQuery(stmt: OpenUiStmt): Boolean {
        val call = stmt.expr as? OpenUiExpr.Call ?: return false
        return call.name == "Query" || call.name == "Mutation"
    }

    private fun evalStatement(stmt: OpenUiStmt): OpenUiNode? {
        if (!stack.add(stmt.name)) return null
        return try {
            evalNode(stmt.expr, stmt.name)
        } finally {
            stack.remove(stmt.name)
        }
    }

    private fun evalNode(expr: OpenUiExpr, id: String): OpenUiNode? {
        if (nodes > MAX_NODES) return null
        depth++
        if (depth > 32) {
            depth--
            return null
        }
        val node = try {
            when (expr) {
                is OpenUiExpr.Ref -> {
                    if (!stack.add(expr.name)) {
                        null
                    } else {
                        try {
                            val stmt = byName[expr.name]
                            if (stmt == null) {
                                unresolved += expr.name
                                null
                            } else {
                                evalNode(stmt.expr, stmt.name)
                            }
                        } finally {
                            stack.remove(expr.name)
                        }
                    }
                }
                is OpenUiExpr.Call -> if (expr.function && expr.name.equals("Each", true)) {
                    eachNodes(expr, id)
                } else {
                    component(expr, id)
                }
                is OpenUiExpr.Ternary -> {
                    val cond = eval(expr.cond)
                    evalNode(if (truthy(cond)) expr.yes else expr.no, id)
                }
                else -> textFrom(eval(expr), id)
            }
        } finally {
            depth--
        }
        if (node != null) nodes++
        return node
    }

    private fun eachNodes(call: OpenUiExpr.Call, id: String): OpenUiNode? {
        val items = (call.args.getOrNull(0)?.let { eval(it) } as? OpenUiValue.Arr)?.items ?: return null
        val name = call.args.getOrNull(1)?.let { eval(it) }?.asText().orEmpty()
        val template = call.args.getOrNull(2) ?: return null
        if (name.isBlank()) return null
        val children = items.take(40).mapIndexedNotNull { index, item ->
            locals.addLast(name to item)
            try {
                evalNode(template, "$id.$index")
            } finally {
                locals.removeLast()
            }
        }
        return OpenUiGroup(id, OpenUiAxis.Vertical, children, card = false)
    }

    private fun component(call: OpenUiExpr.Call, id: String): OpenUiNode? {
        if (call.function) return textFrom(eval(call), id)
        if (call.name == "Series" || call.name == "Col") return null
        if (call.name in KNOWN) return build(call, id)
        errors += OpenUiError("unknown-component", id, call.name)
        val children = ArrayList<OpenUiNode>()
        call.args.forEachIndexed { index, arg ->
            children += childrenOf(OpenUiExpr.ArrExpr(listOf(arg)), "$id.$index")
        }
        val text = children.filterIsInstance<OpenUiText>().joinToString("\n") { it.text }.trim()
        val nested = children.filter { it !is OpenUiText || it.text.isNotBlank() }
        return if (nested.isEmpty()) {
            OpenUiFallback(id, "")
        } else if (nested.all { it is OpenUiText }) {
            OpenUiFallback(id, text)
        } else {
            OpenUiGroup(id, OpenUiAxis.Vertical, nested, card = true)
        }
    }

    private fun build(call: OpenUiExpr.Call, id: String): OpenUiNode? {
        val args = call.args
        return when (call.name) {
            "Stack", "Column" -> group(id, args, card = false, directionIndex = 1, columns = 1)
            "Row" -> group(id, args, card = false, directionIndex = -1, columns = 1, force = OpenUiAxis.Horizontal)
            "Card" -> group(id, args, card = true, directionIndex = 2, columns = 1)
            "Grid" -> {
                val columns = args.getOrNull(1)?.let { eval(it) }?.let { toNumber(it).toInt() }?.coerceIn(1, 6) ?: 2
                group(id, args, card = false, directionIndex = -1, columns = columns, force = OpenUiAxis.Grid)
            }
            "CardHeader", "Header", "InlineHeader" -> OpenUiHeading(
                id,
                textAt(args, 0),
                textAt(args, 1),
            )
            "TextContent" -> OpenUiText(id, textAt(args, 0), roleFor(textAt(args, 1)))
            "Text" -> OpenUiText(id, textAt(args, 0), OpenUiTextRole.Body)
            "BoldText" -> OpenUiText(id, textAt(args, 0), OpenUiTextRole.Emphasis)
            "MarkDownRenderer", "CodeBlock" -> OpenUiText(
                id,
                textAt(args, 0),
                if (call.name == "CodeBlock") OpenUiTextRole.Code else OpenUiTextRole.Body,
            )
            "Metric", "Stat", "MetricIndicatorInline" -> OpenUiMetric(id, textAt(args, 0), textAt(args, 1), textAt(args, 2))
            "Badge", "Tag" -> OpenUiBadge(id, textAt(args, 0), textAt(args, 1))
            "Button" -> button(id, args)
            "Buttons" -> {
                val buttons = childrenOf(args.getOrNull(0), id).filterIsInstance<OpenUiButton>()
                val vertical = textAt(args, 1).equals("column", ignoreCase = true)
                if (buttons.isEmpty()) null else OpenUiButtonRow(id, buttons, vertical)
            }
            "ListBlock", "List" -> OpenUiGroup(id, OpenUiAxis.Vertical, childrenOf(args.getOrNull(0), id), card = false)
            "ListItem" -> OpenUiHeading(id, textAt(args, 0), textAt(args, 1))
            "Table" -> table(id, args)
            "BarChart" -> chart(id, args, line = false)
            "LineChart" -> chart(id, args, line = true)
            "Progress" -> {
                val value = args.getOrNull(0)?.let { toNumber(eval(it)) } ?: 0.0
                val max = args.getOrNull(1)?.let { toNumber(eval(it)) } ?: 0.0
                val fraction = when {
                    max > 0.0 -> value / max
                    value in 0.0..1.0 -> value
                    else -> value / 100.0
                }.coerceIn(0.0, 1.0)
                OpenUiProgress(id, textAt(args, 2).ifBlank { textAt(args, 1).takeIf { max > 0 } ?: "" }, fraction)
            }
            "Form" -> OpenUiGroup(
                id,
                OpenUiAxis.Vertical,
                childrenOf(args.getOrNull(2), id) + childrenOf(args.getOrNull(1), id),
                card = true,
            )
            "FormControl" -> {
                val label = textAt(args, 0)
                val input = args.getOrNull(1)?.let { evalNode(it, "$id.input") }
                when (input) {
                    is OpenUiField -> input.copy(id = id, label = label.ifBlank { input.label })
                    is OpenUiSelect -> input.copy(id = id, label = label.ifBlank { input.label })
                    null -> OpenUiText(id, label, OpenUiTextRole.Body).takeIf { label.isNotBlank() }
                    else -> OpenUiGroup(
                        id,
                        OpenUiAxis.Vertical,
                        listOfNotNull(label.takeIf { it.isNotBlank() }?.let { OpenUiText("$id.label", it, OpenUiTextRole.Caption) }, input),
                        card = false,
                    )
                }
            }
            "Input" -> field(id, args)
            "Select" -> select(id, args)
            "Callout", "TextCallout" -> OpenUiCallout(id, textAt(args, 0), textAt(args, 1), textAt(args, 2))
            "Separator" -> OpenUiDivider(id)
            "Image", "ImageBlock" -> textAt(args, 1).ifBlank { textAt(args, 0).takeIf { !it.startsWith("http") }.orEmpty() }
                .takeIf { it.isNotBlank() && !it.startsWith("http") }
                ?.let { OpenUiText(id, it, OpenUiTextRole.Caption) }
            "Tabs" -> tabs(id, args)
            "TabItem" -> {
                val label = textAt(args, 0).ifBlank { textAt(args, 1) }
                val child = (args.getOrNull(2) ?: args.getOrNull(1))?.let { evalNode(it, "$id.body") }
                OpenUiTabs(id, listOf(OpenUiTab(id, label.ifBlank { "Tab" }, child)))
            }
            "Accordion", "Steps", "Carousel" -> OpenUiGroup(id, OpenUiAxis.Vertical, childrenOf(args.getOrNull(0), id), card = false)
            "AccordionItem", "StepsItem" -> OpenUiGroup(
                id,
                OpenUiAxis.Vertical,
                listOfNotNull(
                    textAt(args, 0).takeIf { it.isNotBlank() }?.let { OpenUiHeading("$id.title", it, "") },
                    args.getOrNull(1)?.let { evalNode(it, "$id.body") },
                ),
                card = false,
            )
            else -> null
        }
    }

    private fun group(
        id: String,
        args: List<OpenUiExpr>,
        card: Boolean,
        directionIndex: Int,
        columns: Int,
        force: OpenUiAxis? = null,
    ): OpenUiNode {
        val direction = if (directionIndex >= 0) textAt(args, directionIndex) else ""
        val axis = force ?: if (direction.equals("row", true) || direction.equals("horizontal", true)) {
            OpenUiAxis.Horizontal
        } else {
            OpenUiAxis.Vertical
        }
        return OpenUiGroup(id, axis, childrenOf(args.getOrNull(0), id), card, columns.coerceAtLeast(1))
    }

    private fun button(id: String, args: List<OpenUiExpr>): OpenUiButton {
        val label = textAt(args, 0)
        val steps = args.getOrNull(1)?.let { stepsFrom(it) }.orEmpty()
        val variant = textAt(args, 2)
        val type = textAt(args, 3)
        val blob = "$variant $type ${label.lowercase()}"
        val destructive = blob.contains("danger") || blob.contains("destruct") ||
            label.lowercase() in DESTRUCTIVE_LABELS
        return OpenUiButton(id, label, steps, destructive, variant.ifBlank { type })
    }

    private fun field(id: String, args: List<OpenUiExpr>): OpenUiField {
        val name = textAt(args, 0)
        val placeholder = textAt(args, 1)
        val type = textAt(args, 2)
        val binding = (args.getOrNull(4) as? OpenUiExpr.State)?.name
        val value = when {
            binding != null -> (state[binding] ?: OpenUiValue.Null).asText()
            else -> textAt(args, 4)
        }
        return OpenUiField(id, name, placeholder, binding, type.equals("password", true), value)
    }

    private fun select(id: String, args: List<OpenUiExpr>): OpenUiSelect {
        val name = textAt(args, 0)
        val options = stringList(args.getOrNull(1)?.let { eval(it) } ?: OpenUiValue.Null)
        val binding = (args.getOrNull(4) as? OpenUiExpr.State)?.name
        val value = when {
            binding != null -> (state[binding] ?: OpenUiValue.Null).asText()
            else -> textAt(args, 4)
        }
        return OpenUiSelect(id, name, binding, options, value)
    }

    private fun table(id: String, args: List<OpenUiExpr>): OpenUiNode {
        val first = args.getOrNull(0)?.let { eval(it) }
        if (first is OpenUiValue.Arr && first.items.all { it is OpenUiValue.Obj && it.fields.containsKey("label") }) {
            val cols = first.items.filterIsInstance<OpenUiValue.Obj>()
            val headers = cols.map { it.fields["label"]?.asText().orEmpty() }
            val data = cols.map { stringList(it.fields["data"] ?: OpenUiValue.Null) }
            val height = data.maxOfOrNull { it.size } ?: 0
            val rows = List(height.coerceAtMost(40)) { row -> data.map { it.getOrElse(row) { "" } } }
            return OpenUiTable(id, headers, rows)
        }
        val headers = stringList(first ?: OpenUiValue.Null)
        val rows = when (val second = args.getOrNull(1)?.let { eval(it) }) {
            is OpenUiValue.Arr -> second.items.map { stringList(it) }
            else -> emptyList()
        }
        return OpenUiTable(id, headers, rows.take(40))
    }

    private fun chart(id: String, args: List<OpenUiExpr>, line: Boolean): OpenUiChart {
        val labels = stringList(args.getOrNull(0)?.let { eval(it) } ?: OpenUiValue.Null).take(24)
        val series = args.getOrNull(1)?.let { eval(it) } ?: OpenUiValue.Null
        val values = numberList(series).ifEmpty {
            when (series) {
                is OpenUiValue.Obj -> numberList(series.fields["data"] ?: OpenUiValue.Null)
                is OpenUiValue.Arr -> series.items.firstNotNullOfOrNull { item ->
                    (item as? OpenUiValue.Obj)?.fields?.get("data")?.let { numberList(it).takeIf { nums -> nums.isNotEmpty() } }
                }.orEmpty()
                else -> emptyList()
            }
        }.take(24)
        return OpenUiChart(id, labels, values, line)
    }

    private fun tabs(id: String, args: List<OpenUiExpr>): OpenUiNode {
        val items = (args.getOrNull(0) as? OpenUiExpr.ArrExpr)?.items.orEmpty()
        val tabs = items.mapIndexed { index, item ->
            val call = item as? OpenUiExpr.Call
            if (call != null && call.name == "TabItem") {
                val label = textAt(call.args, 0).ifBlank { textAt(call.args, 1) }.ifBlank { "Tab ${index + 1}" }
                val child = (call.args.getOrNull(2) ?: call.args.getOrNull(1))?.let { evalNode(it, "$id.$index") }
                OpenUiTab("$id.$index", label, child)
            } else {
                OpenUiTab("$id.$index", "Tab ${index + 1}", evalNode(item, "$id.$index"))
            }
        }
        return OpenUiTabs(id, tabs)
    }

    private fun childrenOf(expr: OpenUiExpr?, parentId: String): List<OpenUiNode> {
        if (expr == null || nodes > MAX_NODES) return emptyList()
        val items = when (expr) {
            is OpenUiExpr.ArrExpr -> expr.items
            else -> listOf(expr)
        }
        val out = ArrayList<OpenUiNode>()
        items.forEachIndexed { index, child ->
            if (nodes > MAX_NODES) return out
            val id = if (child is OpenUiExpr.Ref) child.name else "$parentId.$index"
            evalNode(child, id)?.let { out += it }
        }
        return out
    }

    private fun textAt(args: List<OpenUiExpr>, index: Int): String {
        val expr = args.getOrNull(index) ?: return ""
        return eval(expr).asText()
    }

    private fun textFrom(value: OpenUiValue, id: String): OpenUiNode? {
        val text = value.asText()
        if (text.isBlank() || value is OpenUiValue.Unresolved || value is OpenUiValue.Null) return null
        return OpenUiText(id, text, OpenUiTextRole.Body)
    }

    private fun stepsFrom(expr: OpenUiExpr): List<OpenUiStep> {
        return when (expr) {
            is OpenUiExpr.Call if expr.name == "Action" -> {
                val inner = expr.args.firstOrNull()
                if (inner is OpenUiExpr.ArrExpr) inner.items.flatMap { stepsFrom(it) } else stepsFrom(inner ?: return emptyList())
            }
            is OpenUiExpr.Call if expr.function && expr.name.equals("Set", true) -> {
                val stateName = (expr.args.getOrNull(0) as? OpenUiExpr.State)?.name ?: return emptyList()
                val value = expr.args.getOrNull(1) ?: return emptyList()
                listOf(OpenUiStep.Set(stateName, value, captured()))
            }
            is OpenUiExpr.Call if expr.function && expr.name.equals("Reset", true) -> {
                val names = expr.args.mapNotNull { (it as? OpenUiExpr.State)?.name }
                if (names.isEmpty()) emptyList() else listOf(OpenUiStep.Reset(names, captured()))
            }
            is OpenUiExpr.Call if expr.function && expr.name.equals("Run", true) -> {
                val target = (expr.args.getOrNull(0) as? OpenUiExpr.Ref)?.name ?: return emptyList()
                listOf(OpenUiStep.Run(target, captured()))
            }
            is OpenUiExpr.Call if expr.function && expr.name.equals("ToAssistant", true) -> listOf(
                OpenUiStep.ToAssistant(expr.args.getOrNull(0) ?: OpenUiExpr.Lit(OpenUiValue.Str("")), expr.args.getOrNull(1), captured()),
            )
            is OpenUiExpr.Call if expr.function && expr.name.equals("OpenUrl", true) -> {
                val url = expr.args.getOrNull(0) ?: return emptyList()
                listOf(OpenUiStep.OpenUrl(url, captured()))
            }
            is OpenUiExpr.Call if expr.function && expr.name !in BUILTINS -> listOf(
                OpenUiStep.Custom(expr.name, expr.args, captured()),
            )
            is OpenUiExpr.Ref -> byName[expr.name]?.let { stepsFrom(it.expr) }.orEmpty()
            else -> emptyList()
        }
    }

    private fun captured(): Map<String, OpenUiValue> = locals.associate { it }

    private fun eval(expr: OpenUiExpr): OpenUiValue {
        depth++
        if (depth > 32) {
            depth--
            return OpenUiValue.Null
        }
        val value = try {
            when (expr) {
                is OpenUiExpr.Lit -> expr.value
                is OpenUiExpr.State -> state[expr.name] ?: OpenUiValue.Null
                is OpenUiExpr.Ref -> {
                    val local = locals.lastOrNull { it.first == expr.name }?.second
                    if (local != null) {
                        local
                    } else if (!stack.add(expr.name)) {
                        unresolved += expr.name
                        OpenUiValue.Unresolved
                    } else {
                        try {
                            val stmt = byName[expr.name]
                            if (stmt == null) {
                                unresolved += expr.name
                                OpenUiValue.Unresolved
                            } else {
                                eval(stmt.expr)
                            }
                        } finally {
                            stack.remove(expr.name)
                        }
                    }
                }
                is OpenUiExpr.ArrExpr -> OpenUiValue.Arr(expr.items.map { eval(it) }.filter { it !is OpenUiValue.Unresolved })
                is OpenUiExpr.MapExpr -> OpenUiValue.Obj(expr.fields.associate { (key, value) -> key to eval(value) })
                is OpenUiExpr.Unary -> evalUnary(expr)
                is OpenUiExpr.Binary -> evalBinary(expr)
                is OpenUiExpr.Ternary -> if (truthy(eval(expr.cond))) eval(expr.yes) else eval(expr.no)
                is OpenUiExpr.Member -> member(eval(expr.target), expr.field)
                is OpenUiExpr.Index -> index(eval(expr.target), eval(expr.index))
                is OpenUiExpr.Call -> evalCall(expr)
            }
        } finally {
            depth--
        }
        return value
    }

    private fun evalCall(call: OpenUiExpr.Call): OpenUiValue {
        if (call.name == "Action" || (call.function && call.name in ACTIONS)) return OpenUiValue.Null
        if (call.function && call.name.equals("Each", true)) return each(call)
        if (call.function && call.name in BUILTINS) return builtin(call)
        if (call.function) {
            errors += OpenUiError("unknown-function", detail = call.name)
            return OpenUiValue.Null
        }
        if (call.name == "Series") {
            return OpenUiValue.Obj(
                mapOf(
                    "name" to (call.args.getOrNull(0)?.let { eval(it) } ?: OpenUiValue.Null),
                    "data" to (call.args.getOrNull(1)?.let { eval(it) } ?: OpenUiValue.Null),
                ),
            )
        }
        if (call.name == "Col") {
            return OpenUiValue.Obj(
                mapOf(
                    "label" to (call.args.getOrNull(0)?.let { eval(it) } ?: OpenUiValue.Null),
                    "data" to (call.args.getOrNull(1)?.let { eval(it) } ?: OpenUiValue.Null),
                    "type" to (call.args.getOrNull(2)?.let { eval(it) } ?: OpenUiValue.Null),
                ),
            )
        }
        return OpenUiValue.Null
    }

    private fun each(call: OpenUiExpr.Call): OpenUiValue {
        val items = (call.args.getOrNull(0)?.let { eval(it) } as? OpenUiValue.Arr)?.items ?: return OpenUiValue.Arr(emptyList())
        val name = call.args.getOrNull(1)?.let { eval(it) }?.asText().orEmpty()
        val template = call.args.getOrNull(2) ?: return OpenUiValue.Arr(emptyList())
        if (name.isBlank()) return OpenUiValue.Arr(emptyList())
        return OpenUiValue.Arr(
            items.take(40).map { item ->
                locals.addLast(name to item)
                try {
                    eval(template)
                } finally {
                    locals.removeLast()
                }
            },
        )
    }

    private fun builtin(call: OpenUiExpr.Call): OpenUiValue {
        val args = call.args.map { eval(it) }
        val list = (args.getOrNull(0) as? OpenUiValue.Arr)?.items.orEmpty()
        return when (call.name) {
            "Count" -> OpenUiValue.Num(if (args.getOrNull(0) is OpenUiValue.Arr) list.size.toDouble() else 0.0)
            "First" -> list.firstOrNull() ?: OpenUiValue.Null
            "Last" -> list.lastOrNull() ?: OpenUiValue.Null
            "Sum" -> OpenUiValue.Num(list.sumOf { toNumber(it) })
            "Avg" -> OpenUiValue.Num(if (list.isEmpty()) 0.0 else list.sumOf { toNumber(it) } / list.size)
            "Min" -> OpenUiValue.Num(if (list.isEmpty()) 0.0 else list.minOf { toNumber(it) })
            "Max" -> OpenUiValue.Num(if (list.isEmpty()) 0.0 else list.maxOf { toNumber(it) })
            "Abs" -> OpenUiValue.Num(kotlin.math.abs(toNumber(args.getOrNull(0) ?: OpenUiValue.Null)))
            "Floor" -> OpenUiValue.Num(kotlin.math.floor(toNumber(args.getOrNull(0) ?: OpenUiValue.Null)))
            "Ceil" -> OpenUiValue.Num(kotlin.math.ceil(toNumber(args.getOrNull(0) ?: OpenUiValue.Null)))
            "Filter" -> OpenUiValue.Arr(filter(list, args.getOrNull(1)?.asText().orEmpty(), args.getOrNull(2)?.asText().orEmpty().ifBlank { "==" }, args.getOrNull(3) ?: OpenUiValue.Null))
            else -> OpenUiValue.Null
        }
    }

    private fun filter(items: List<OpenUiValue>, field: String, op: String, expected: OpenUiValue): List<OpenUiValue> {
        return items.filter { item ->
            val left = if (field.isBlank()) item else memberPath(item, field)
            when (op) {
                "==" -> looselyEqual(left, expected)
                "!=" -> !looselyEqual(left, expected)
                ">", "<", ">=", "<=" -> compareNum(toNumber(left), toNumber(expected), op)
                "contains" -> left.asText().contains(expected.asText())
                else -> false
            }
        }
    }

    private fun evalUnary(expr: OpenUiExpr.Unary): OpenUiValue {
        val value = eval(expr.target)
        return if (expr.op == "!") {
            OpenUiValue.Bool(!truthy(value))
        } else {
            OpenUiValue.Num(-toNumber(value))
        }
    }

    private fun evalBinary(expr: OpenUiExpr.Binary): OpenUiValue {
        val left = eval(expr.left)
        if (expr.op == "&&") return if (truthy(left)) eval(expr.right) else left
        if (expr.op == "||") return if (truthy(left)) left else eval(expr.right)
        val right = eval(expr.right)
        return when (expr.op) {
            "+" -> if (left is OpenUiValue.Str || right is OpenUiValue.Str) {
                OpenUiValue.Str(left.asText() + right.asText())
            } else {
                OpenUiValue.Num(toNumber(left) + toNumber(right))
            }
            "-" -> OpenUiValue.Num(toNumber(left) - toNumber(right))
            "*" -> OpenUiValue.Num(toNumber(left) * toNumber(right))
            "/" -> {
                val divisor = toNumber(right)
                OpenUiValue.Num(if (divisor == 0.0) 0.0 else toNumber(left) / divisor)
            }
            "%" -> {
                val divisor = toNumber(right)
                OpenUiValue.Num(if (divisor == 0.0) 0.0 else toNumber(left) % divisor)
            }
            "==" -> OpenUiValue.Bool(looselyEqual(left, right))
            "!=" -> OpenUiValue.Bool(!looselyEqual(left, right))
            ">", "<", ">=", "<=" -> OpenUiValue.Bool(compareNum(toNumber(left), toNumber(right), expr.op))
            else -> OpenUiValue.Null
        }
    }

    private fun member(value: OpenUiValue, field: String): OpenUiValue = when (value) {
        is OpenUiValue.Obj -> value.fields[field] ?: OpenUiValue.Null
        is OpenUiValue.Arr -> if (field == "length") {
            OpenUiValue.Num(value.items.size.toDouble())
        } else {
            OpenUiValue.Arr(value.items.map { member(it, field) })
        }
        else -> OpenUiValue.Null
    }

    private fun memberPath(value: OpenUiValue, path: String): OpenUiValue {
        var current = value
        for (part in path.split('.')) current = member(current, part)
        return current
    }

    private fun index(value: OpenUiValue, key: OpenUiValue): OpenUiValue = when (value) {
        is OpenUiValue.Arr -> value.items.getOrNull(toNumber(key).toInt()) ?: OpenUiValue.Null
        is OpenUiValue.Obj -> value.fields[key.asText()] ?: OpenUiValue.Null
        else -> OpenUiValue.Null
    }

    private fun roleFor(size: String): OpenUiTextRole = when (size.lowercase()) {
        "large", "large-heavy", "title" -> OpenUiTextRole.Title
        "small", "caption" -> OpenUiTextRole.Caption
        "code" -> OpenUiTextRole.Code
        else -> OpenUiTextRole.Body
    }
}

private val ROOTS = setOf("Stack", "Card")
private val KNOWN = setOf(
    "Stack", "Column", "Row", "Card", "Grid",
    "CardHeader", "Header", "InlineHeader",
    "TextContent", "Text", "BoldText", "MarkDownRenderer", "CodeBlock",
    "Metric", "Stat", "MetricIndicatorInline",
    "Badge", "Tag", "Button", "Buttons",
    "ListBlock", "List", "ListItem",
    "Table", "BarChart", "LineChart", "Progress",
    "Form", "FormControl", "Input", "Select",
    "Callout", "TextCallout", "Separator",
    "Image", "ImageBlock", "Tabs", "TabItem",
    "Accordion", "Steps", "Carousel", "AccordionItem", "StepsItem",
)
private val ACTIONS = setOf("Set", "Reset", "Run", "ToAssistant", "OpenUrl", "Action")
private val BUILTINS = setOf("Count", "First", "Last", "Sum", "Avg", "Min", "Max", "Abs", "Floor", "Ceil", "Filter", "Each")
private val DESTRUCTIVE_LABELS = setOf("deny", "delete", "remove", "reject", "disconnect", "decline")
private const val MAX_NODES = 500

private fun truthy(value: OpenUiValue): Boolean = when (value) {
    OpenUiValue.Null, OpenUiValue.Unresolved -> false
    is OpenUiValue.Bool -> value.value
    is OpenUiValue.Num -> value.value != 0.0 && !value.value.isNaN()
    is OpenUiValue.Str -> value.text.isNotEmpty()
    is OpenUiValue.Arr -> true
    is OpenUiValue.Obj -> true
}

private fun toNumber(value: OpenUiValue): Double = when (value) {
    is OpenUiValue.Num -> if (value.value.isNaN() || value.value.isInfinite()) 0.0 else value.value
    is OpenUiValue.Str -> value.text.trim().toDoubleOrNull() ?: 0.0
    is OpenUiValue.Bool -> if (value.value) 1.0 else 0.0
    else -> 0.0
}

private fun looselyEqual(left: OpenUiValue, right: OpenUiValue): Boolean {
    if (left is OpenUiValue.Num || right is OpenUiValue.Num) {
        if (left is OpenUiValue.Str || right is OpenUiValue.Str || left is OpenUiValue.Bool || right is OpenUiValue.Bool || left is OpenUiValue.Num && right is OpenUiValue.Num) {
            return toNumber(left) == toNumber(right)
        }
    }
    return left == right
}

private fun compareNum(left: Double, right: Double, op: String): Boolean = when (op) {
    ">" -> left > right
    "<" -> left < right
    ">=" -> left >= right
    "<=" -> left <= right
    else -> false
}

private fun stringList(value: OpenUiValue): List<String> = when (value) {
    is OpenUiValue.Arr -> value.items.map { it.asText() }
    is OpenUiValue.Str -> listOf(value.text)
    else -> emptyList()
}

private fun numberList(value: OpenUiValue): List<Double> = when (value) {
    is OpenUiValue.Arr -> value.items.mapNotNull { item ->
        when (item) {
            is OpenUiValue.Num -> item.value
            is OpenUiValue.Str -> item.text.toDoubleOrNull()
            else -> null
        }
    }
    is OpenUiValue.Num -> listOf(value.value)
    else -> emptyList()
}
