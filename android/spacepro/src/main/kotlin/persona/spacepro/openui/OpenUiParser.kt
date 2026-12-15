package persona.spacepro.openui

/**
 * Incremental OpenUI Lang 1.0 parser.
 *
 * A chunk is parsed again from the full text so far. Statements that ended on a newline stay
 * as written. The unfinished tail is closed just enough to draw (an open quote, then open
 * brackets) and, while the reply is still streaming, does not replace a finished statement
 * of the same name. Nothing the model writes is allowed to throw.
 */
object OpenUiSources {
    fun isOpenUiLanguage(language: String): Boolean {
        val tag = language.trim().lowercase()
        return tag == "openui" || tag == "openui-lang"
    }

    /**
     * Pulls `openui` / `openui-lang` fences out of an assistant message.
     * `openui-js` and `persona-view` fences stay out of the program. With no OpenUI fence,
     * the text itself is the program so callers can parse a bare block.
     */
    fun extractMessage(text: String): OpenUiExtraction {
        val body = lastContentSection(normalize(text))
        if (!body.contains("```")) {
            return OpenUiExtraction(program = body.trim(), sawFence = false, fenceClosed = true)
        }
        val blocks = ArrayList<String>()
        var saw = false
        var closed = true
        val lines = body.split('\n')
        var i = 0
        while (i < lines.size) {
            val trimmed = lines[i].trim()
            val opened = fenceTag(trimmed)
            if (opened == null) {
                i++
                continue
            }
            val (tag, sameLine) = opened
            i++
            val code = ArrayList<String>()
            if (sameLine.isNotEmpty()) code += sameLine
            var fenceClosed = false
            while (i < lines.size) {
                if (lines[i].trim().startsWith("```")) {
                    fenceClosed = true
                    i++
                    break
                }
                code += lines[i]
                i++
            }
            if (!isOpenUiLanguage(tag)) continue
            saw = true
            if (!fenceClosed) closed = false
            blocks += code.joinToString("\n")
        }
        if (!saw) {
            return OpenUiExtraction(program = body.trim(), sawFence = false, fenceClosed = true)
        }
        return OpenUiExtraction(
            program = blocks.joinToString("\n").trim(),
            sawFence = true,
            fenceClosed = closed,
        )
    }

    private fun fenceTag(trimmed: String): Pair<String, String>? {
        if (!trimmed.startsWith("```")) return null
        val rest = trimmed.removePrefix("```")
        if (rest.contains("```")) return null
        val tag = rest.takeWhile { it.isLetterOrDigit() || it == '_' || it == '-' || it == '+' || it == '.' || it == '#' }
        val sameLine = rest.drop(tag.length).trim()
        return tag to sameLine
    }

    private fun lastContentSection(text: String): String {
        if (!text.contains("]]>openui:")) return text
        val lines = text.replace("]]>openui:content", "\n]]>openui:content").split('\n')
        val sections = ArrayList<StringBuilder>()
        var current: StringBuilder? = null
        for (line in lines) {
            val trimmed = line.trim()
            when {
                trimmed.startsWith("]]>openui:content") -> {
                    current = StringBuilder()
                    sections += current
                }
                trimmed.startsWith("]]>openui:context") || trimmed.startsWith("]]>openui:end") -> current = null
                current != null -> {
                    if (current.isNotEmpty()) current.append('\n')
                    current.append(line)
                }
            }
        }
        return sections.lastOrNull()?.toString() ?: text
    }

    private fun normalize(text: String): String = text.replace("\r\n", "\n").replace('\r', '\n')
}

data class OpenUiExtraction(
    val program: String,
    val sawFence: Boolean,
    val fenceClosed: Boolean,
)

object OpenUiLang {
    const val MAX_SOURCE_CHARS = 200_000

    fun parse(source: String, streaming: Boolean = false): OpenUiDocument {
        val program = program(source, streaming)
        return OpenUiRuntime.evaluate(program)
    }

    fun program(source: String, streaming: Boolean = false): OpenUiProgram {
        return try {
            if (source.length > MAX_SOURCE_CHARS) {
                return OpenUiProgram(emptyList(), listOf(OpenUiError("limit", detail = "source")), incomplete = true, streaming = streaming)
            }
            val extracted = OpenUiSources.extractMessage(source)
            val text = extracted.program
            if (text.isBlank()) {
                return OpenUiProgram(emptyList(), emptyList(), incomplete = false, streaming = streaming)
            }
            val pieces = splitStatements(text)
            val completed = ArrayList<OpenUiStmt>()
            var incomplete = false
            pieces.forEachIndexed { index, piece ->
                val pending = streaming && index == pieces.lastIndex && !piece.terminated
                val (body, implicit) = if (pending || !piece.terminated) implicitClose(piece.text) else piece.text to false
                if (implicit) incomplete = true
                val stmt = parseStatement(body, implicit) ?: return@forEachIndexed
                val collides = completed.any { it.name == stmt.name }
                if (pending && implicit && collides) return@forEachIndexed
                val existing = completed.indexOfFirst { it.name == stmt.name }
                if (existing >= 0) completed.removeAt(existing)
                completed += stmt
            }
            if (!streaming && !extracted.fenceClosed && extracted.sawFence) incomplete = true
            val errors = ArrayList<OpenUiError>()
            if (completed.isEmpty() && text.isNotBlank() && !streaming) {
                errors += OpenUiError("parse-failed")
            }
            OpenUiProgram(completed, errors, incomplete = incomplete, streaming = streaming)
        } catch (_: Throwable) {
            OpenUiProgram(
                statements = emptyList(),
                errors = listOf(OpenUiError("parse-exception")),
                incomplete = true,
                streaming = streaming,
            )
        }
    }

    private data class Piece(val text: String, val terminated: Boolean)

    private fun splitStatements(source: String): List<Piece> {
        val out = ArrayList<Piece>()
        val n = source.length
        var i = 0
        while (i < n) {
            while (i < n && source[i].isWhitespace()) i++
            if (i >= n) break
            val start = i
            val brackets = ArrayDeque<Char>()
            var quote: Char? = null
            var escape = false
            var terminated = false
            var end = n
            while (i < n) {
                val c = source[i]
                if (quote != null) {
                    if (escape) {
                        escape = false
                    } else if (c == '\\') {
                        escape = true
                    } else if (c == quote) {
                        quote = null
                    }
                    i++
                    continue
                }
                if (c == '/' && i + 1 < n && source[i + 1] == '/') {
                    while (i < n && source[i] != '\n') i++
                    continue
                }
                if (c == '#') {
                    while (i < n && source[i] != '\n') i++
                    continue
                }
                when (c) {
                    '"', '\'' -> quote = c
                    '(', '[', '{' -> {
                        if (brackets.size >= 48) {
                            return listOf(Piece(source.substring(start).take(MAX_SOURCE_CHARS), terminated = false))
                        }
                        brackets.addLast(c)
                    }
                    ')', ']', '}' -> {
                        val open = brackets.lastOrNull()
                        val match = (c == ')' && open == '(') || (c == ']' && open == '[') || (c == '}' && open == '{')
                        if (match) brackets.removeLast()
                    }
                    '\n' -> if (brackets.isEmpty()) {
                        val soFar = source.substring(start, i)
                        val continueLine = ternaryOpen(soFar) || nextLineStartsWithQuestion(source, i + 1)
                        if (!continueLine) {
                            end = i
                            terminated = true
                            i++
                            break
                        }
                    }
                }
                i++
            }
            if (!terminated) end = n
            val text = source.substring(start, end)
            if (text.isNotBlank()) out += Piece(text, terminated)
        }
        return out
    }

    private fun nextLineStartsWithQuestion(source: String, from: Int): Boolean {
        var i = from
        val n = source.length
        while (i < n && (source[i] == ' ' || source[i] == '\t')) i++
        return i < n && source[i] == '?'
    }

    private fun ternaryOpen(source: String): Boolean {
        val tokens = lex(source)
        if (tokens.isEmpty()) return false
        var depth = 0
        var questions = 0
        var colons = 0
        var lastColon = -1
        for (index in tokens.indices) {
            when (tokens[index].kind) {
                Kind.LP, Kind.LB, Kind.LC -> depth++
                Kind.RP, Kind.RB, Kind.RC -> if (depth > 0) depth--
                Kind.QMARK -> if (depth == 0) questions++
                Kind.COLON -> if (depth == 0) {
                    colons++
                    lastColon = index
                }
                else -> Unit
            }
        }
        if (questions == 0) return false
        if (questions > colons) return true
        return ExprParser(tokens, lastColon + 1).parseTernary() == null
    }

    private fun implicitClose(source: String): Pair<String, Boolean> {
        val stack = ArrayDeque<Char>()
        var quote: Char? = null
        var escape = false
        var i = 0
        val n = source.length
        while (i < n) {
            val c = source[i]
            if (quote != null) {
                if (escape) {
                    escape = false
                } else if (c == '\\') {
                    escape = true
                } else if (c == quote) {
                    quote = null
                }
                i++
                continue
            }
            if (c == '/' && i + 1 < n && source[i + 1] == '/') {
                while (i < n && source[i] != '\n') i++
                continue
            }
            if (c == '#') {
                while (i < n && source[i] != '\n') i++
                continue
            }
            when (c) {
                '"', '\'' -> quote = c
                '(', '[', '{' -> if (stack.size < 48) stack.addLast(c)
                ')', ']', '}' -> {
                    val open = stack.lastOrNull()
                    val match = (c == ')' && open == '(') || (c == ']' && open == '[') || (c == '}' && open == '{')
                    if (match) stack.removeLast()
                }
            }
            i++
        }
        if (quote == null && stack.isEmpty()) return source to false
        val closed = StringBuilder(source)
        if (quote != null) {
            var slashes = 0
            var k = closed.length - 1
            while (k >= 0 && closed[k] == '\\') {
                slashes++
                k--
            }
            if (slashes % 2 == 1) closed.append('\\')
            closed.append(quote)
        }
        while (stack.isNotEmpty()) {
            closed.append(
                when (stack.removeLast()) {
                    '(' -> ')'
                    '[' -> ']'
                    '{' -> '}'
                    else -> ')'
                },
            )
        }
        return closed.toString() to true
    }

    private fun parseStatement(text: String, implicit: Boolean): OpenUiStmt? {
        val tokens = lex(text)
        if (tokens.isEmpty()) return null
        val nameTok = tokens[0]
        if (nameTok.kind != Kind.ID && nameTok.kind != Kind.STATE) return null
        if (tokens.size < 3 || tokens[1].kind != Kind.EQ) return null
        val expr = ExprParser(tokens, 2).parseTernary() ?: return null
        val name = if (nameTok.kind == Kind.STATE) "\$${nameTok.text}" else nameTok.text
        return OpenUiStmt(name = name, state = nameTok.kind == Kind.STATE, expr = expr, implicit = implicit)
    }
}

/** Feeds the full text so far. After [finish], a later [append] starts a new stream. */
class OpenUiStream {
    private val buffer = StringBuilder()
    private var finished = false

    fun append(chunk: String): OpenUiDocument {
        if (finished) {
            buffer.clear()
            finished = false
        }
        buffer.append(chunk)
        return OpenUiLang.parse(buffer.toString(), streaming = true)
    }

    fun finish(): OpenUiDocument {
        finished = true
        return OpenUiLang.parse(buffer.toString(), streaming = false)
    }

    fun source(): String = buffer.toString()
}

private enum class Kind {
    ID, STATE, AT, STR, NUM, BADNUM, TRUE, FALSE, NULL,
    LP, RP, LB, RB, LC, RC, COMMA, EQ, COLON, QMARK, DOT,
    PLUS, MINUS, STAR, SLASH, PCT, AND, OR, NOT, EQEQ, NE, LT, GT, LE, GE,
}

private data class Tok(val kind: Kind, val text: String = "", val num: Double = 0.0)

private fun lex(source: String): List<Tok> {
    val out = ArrayList<Tok>()
    val n = source.length
    var i = 0
    fun prevIsValue(): Boolean {
        val previous = out.lastOrNull() ?: return false
        return previous.kind == Kind.ID ||
            previous.kind == Kind.STATE ||
            previous.kind == Kind.STR ||
            previous.kind == Kind.NUM ||
            previous.kind == Kind.BADNUM ||
            previous.kind == Kind.TRUE ||
            previous.kind == Kind.FALSE ||
            previous.kind == Kind.NULL ||
            previous.kind == Kind.RP ||
            previous.kind == Kind.RB
    }
    while (i < n) {
        val c = source[i]
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
            i++
            continue
        }
        if (c == '/' && i + 1 < n && source[i + 1] == '/') {
            while (i < n && source[i] != '\n') i++
            continue
        }
        if (c == '#') {
            while (i < n && source[i] != '\n') i++
            continue
        }
        if (c == '"' || c == '\'') {
            val read = readString(source, i, c)
            out += Tok(Kind.STR, read.first)
            i = read.second
            continue
        }
        if (c == '$' && i + 1 < n && isIdentStart(source[i + 1])) {
            i++
            val name = readIdent(source, i)
            out += Tok(Kind.STATE, name.first)
            i = name.second
            continue
        }
        if (c == '@' && i + 1 < n && isIdentStart(source[i + 1])) {
            i++
            val name = readIdent(source, i)
            out += Tok(Kind.AT, name.first)
            i = name.second
            continue
        }
        if (isIdentStart(c)) {
            val name = readIdent(source, i)
            val kind = when (name.first) {
                "true" -> Kind.TRUE
                "false" -> Kind.FALSE
                "null" -> Kind.NULL
                else -> Kind.ID
            }
            out += Tok(kind, name.first)
            i = name.second
            continue
        }
        if (c == '-' && i + 1 < n && source[i + 1].isDigit() && !prevIsValue()) {
            val num = readNumber(source, i)
            out += num.first
            i = num.second
            continue
        }
        if (c.isDigit()) {
            val num = readNumber(source, i)
            out += num.first
            i = num.second
            continue
        }
        val two = if (i + 1 < n) source.substring(i, i + 2) else ""
        val op = when (two) {
            "==" -> Kind.EQEQ
            "!=" -> Kind.NE
            ">=" -> Kind.GE
            "<=" -> Kind.LE
            "&&" -> Kind.AND
            "||" -> Kind.OR
            else -> null
        }
        if (op != null) {
            out += Tok(op, two)
            i += 2
            continue
        }
        val single = when (c) {
            '(' -> Kind.LP
            ')' -> Kind.RP
            '[' -> Kind.LB
            ']' -> Kind.RB
            '{' -> Kind.LC
            '}' -> Kind.RC
            ',' -> Kind.COMMA
            '=' -> Kind.EQ
            ':' -> Kind.COLON
            '?' -> Kind.QMARK
            '.' -> Kind.DOT
            '+' -> Kind.PLUS
            '-' -> Kind.MINUS
            '*' -> Kind.STAR
            '/' -> Kind.SLASH
            '%' -> Kind.PCT
            '!' -> Kind.NOT
            '&' -> Kind.AND
            '|' -> Kind.OR
            '<' -> Kind.LT
            '>' -> Kind.GT
            else -> null
        }
        if (single != null) {
            val text = if (c == '&') "&&" else if (c == '|') "||" else c.toString()
            out += Tok(single, text)
        }
        i++
    }
    return out
}

private fun isIdentStart(c: Char): Boolean = c == '_' || c.isLetter()

private fun readIdent(source: String, start: Int): Pair<String, Int> {
    var i = start + 1
    while (i < source.length && (source[i].isLetterOrDigit() || source[i] == '_')) i++
    return source.substring(start, i) to i
}

private fun readString(source: String, start: Int, quote: Char): Pair<String, Int> {
    val sb = StringBuilder()
    var i = start + 1
    while (i < source.length) {
        val c = source[i]
        if (c == '\\') {
            if (i + 1 >= source.length) {
                sb.append('\\')
                i++
                break
            }
            when (val escaped = source[i + 1]) {
                'n' -> sb.append('\n')
                't' -> sb.append('\t')
                '\\', '\'', '"' -> sb.append(escaped)
                'u' -> if (quote == '"' && i + 5 < source.length && isHex4(source, i + 2)) {
                    sb.append(source.substring(i + 2, i + 6).toInt(16).toChar())
                    i += 6
                    continue
                } else {
                    sb.append('u')
                }
                else -> sb.append(escaped)
            }
            i += 2
            continue
        }
        if (c == quote) return sb.toString() to (i + 1)
        sb.append(c)
        i++
    }
    return sb.toString() to i
}

private fun isHex4(source: String, start: Int): Boolean {
    for (offset in 0 until 4) {
        val c = source[start + offset]
        val hex = c.isDigit() || c.lowercaseChar() in 'a'..'f'
        if (!hex) return false
    }
    return true
}

private fun readNumber(source: String, start: Int): Pair<Tok, Int> {
    var i = start
    if (source[i] == '-') i++
    while (i < source.length && source[i].isDigit()) i++
    if (i < source.length && source[i] == '.' && i + 1 < source.length && source[i + 1].isDigit()) {
        i++
        while (i < source.length && source[i].isDigit()) i++
    }
    if (i < source.length && (source[i] == 'e' || source[i] == 'E')) {
        i++
        if (i < source.length && (source[i] == '+' || source[i] == '-')) i++
        val digits = i
        while (i < source.length && source[i].isDigit()) i++
        if (i == digits) return Tok(Kind.BADNUM, source.substring(start, i)) to i
    }
    val raw = source.substring(start, i)
    val num = raw.toDoubleOrNull()
    val tok = if (num == null || num.isNaN() || num.isInfinite()) Tok(Kind.BADNUM, raw) else Tok(Kind.NUM, raw, num)
    return tok to i
}

private class ExprParser(private val tokens: List<Tok>, private var i: Int) {
    private var depth = 0

    fun parseTernary(): OpenUiExpr? {
        val cond = parseOr() ?: return null
        if (!peek(Kind.QMARK)) return cond
        if (!nest()) return null
        i++
        val yes = parseTernary()
        depth--
        if (yes == null || !peek(Kind.COLON)) return null
        i++
        val no = parseTernary() ?: return null
        return OpenUiExpr.Ternary(cond, yes, no)
    }

    private fun parseOr(): OpenUiExpr? = parseBinary(::parseAnd, Kind.OR)
    private fun parseAnd(): OpenUiExpr? = parseBinary(::parseEq, Kind.AND)
    private fun parseEq(): OpenUiExpr? = parseBinary(::parseCmp, Kind.EQEQ, Kind.NE)
    private fun parseCmp(): OpenUiExpr? = parseBinary(::parseAdd, Kind.LT, Kind.GT, Kind.LE, Kind.GE)
    private fun parseAdd(): OpenUiExpr? = parseBinary(::parseMul, Kind.PLUS, Kind.MINUS)
    private fun parseMul(): OpenUiExpr? = parseBinary(::parseUnary, Kind.STAR, Kind.SLASH, Kind.PCT)

    private fun parseBinary(next: () -> OpenUiExpr?, vararg ops: Kind): OpenUiExpr? {
        var left = next() ?: return null
        while (true) {
            val op = ops.firstOrNull { peek(it) } ?: break
            val text = tokens[i].text
            i++
            val right = next() ?: return null
            left = OpenUiExpr.Binary(text, left, right)
        }
        return left
    }

    private fun parseUnary(): OpenUiExpr? {
        if (peek(Kind.NOT) || peek(Kind.MINUS)) {
            val op = tokens[i].text
            i++
            if (!nest()) return null
            val inner = parseUnary()
            depth--
            return inner?.let { OpenUiExpr.Unary(op, it) }
        }
        return parsePostfix()
    }

    private fun parsePostfix(): OpenUiExpr? {
        var expr = parsePrimary() ?: return null
        while (true) {
            when {
                peek(Kind.DOT) -> {
                    i++
                    expr = OpenUiExpr.Member(expr, readField())
                }
                peek(Kind.LB) -> {
                    i++
                    val index = parseTernary() ?: return expr
                    if (peek(Kind.RB)) i++
                    expr = OpenUiExpr.Index(expr, index)
                }
                else -> return expr
            }
        }
    }

    private fun parsePrimary(): OpenUiExpr? {
        if (i >= tokens.size || !nest()) return null
        depth--
        val tok = tokens[i]
        when (tok.kind) {
            Kind.STR -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Str(tok.text))
            }
            Kind.NUM -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Num(tok.num))
            }
            Kind.BADNUM -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Num(0.0))
            }
            Kind.TRUE -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Bool(true))
            }
            Kind.FALSE -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Bool(false))
            }
            Kind.NULL -> {
                i++
                return OpenUiExpr.Lit(OpenUiValue.Null)
            }
            Kind.STATE -> {
                i++
                return OpenUiExpr.State("\$${tok.text}")
            }
            Kind.AT -> {
                val name = tok.text
                i++
                return if (peek(Kind.LP)) parseCall(name, function = true) else OpenUiExpr.Lit(OpenUiValue.Null)
            }
            Kind.ID -> {
                val name = tok.text
                i++
                val call = peek(Kind.LP) && (name.firstOrNull()?.isUpperCase() == true || name == "Action")
                return if (call) parseCall(name, function = false) else OpenUiExpr.Ref(name)
            }
            Kind.LB -> return parseArray()
            Kind.LC -> return parseObject()
            Kind.LP -> {
                i++
                val inner = parseTernary() ?: return null
                if (peek(Kind.RP)) i++
                return inner
            }
            else -> return null
        }
    }

    private fun parseCall(name: String, function: Boolean): OpenUiExpr {
        if (!peek(Kind.LP)) return OpenUiExpr.Call(name, emptyList(), function)
        i++
        val args = ArrayList<OpenUiExpr>()
        if (peek(Kind.RP)) {
            i++
            return OpenUiExpr.Call(name, args, function)
        }
        while (i < tokens.size && args.size < 32) {
            if (peek(Kind.RP)) break
            if (peek(Kind.COMMA)) {
                i++
                continue
            }
            val before = i
            val arg = parseTernary()
            if (arg == null || i == before) break
            args += arg
            if (peek(Kind.COMMA)) {
                i++
                continue
            }
            if (peek(Kind.RP)) break
        }
        if (peek(Kind.RP)) i++
        return OpenUiExpr.Call(name, args, function)
    }

    private fun parseArray(): OpenUiExpr {
        i++
        val items = ArrayList<OpenUiExpr>()
        if (peek(Kind.RB)) {
            i++
            return OpenUiExpr.ArrExpr(items)
        }
        while (i < tokens.size && items.size < 64) {
            if (peek(Kind.RB)) break
            if (peek(Kind.COMMA)) {
                i++
                continue
            }
            val before = i
            val item = parseTernary()
            if (item == null || i == before) break
            items += item
            if (peek(Kind.COMMA)) i++
        }
        if (peek(Kind.RB)) i++
        return OpenUiExpr.ArrExpr(items)
    }

    private fun parseObject(): OpenUiExpr {
        i++
        val fields = ArrayList<Pair<String, OpenUiExpr>>()
        if (peek(Kind.RC)) {
            i++
            return OpenUiExpr.MapExpr(fields)
        }
        while (i < tokens.size && fields.size < 32) {
            if (peek(Kind.RC)) break
            if (peek(Kind.COMMA)) {
                i++
                continue
            }
            val key = readField()
            if (peek(Kind.COLON)) i++
            val value = parseTernary() ?: OpenUiExpr.Lit(OpenUiValue.Null)
            fields += key to value
            if (peek(Kind.COMMA)) i++
        }
        if (peek(Kind.RC)) i++
        return OpenUiExpr.MapExpr(fields)
    }

    private fun readField(): String {
        if (i >= tokens.size) return "?"
        val tok = tokens[i]
        i++
        return when (tok.kind) {
            Kind.ID, Kind.STR, Kind.NUM, Kind.STATE -> tok.text
            else -> "?"
        }
    }

    private fun peek(kind: Kind): Boolean = i < tokens.size && tokens[i].kind == kind

    private fun nest(): Boolean {
        depth++
        return depth <= 48
    }
}
