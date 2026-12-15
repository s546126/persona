package persona.spacepro.openui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.spacepro.ui.SpatialMarkdownBlock
import persona.spacepro.ui.SpatialMarkdownParser

class OpenUiLangTest {
    @Test
    fun fullProgramBuildsCardHeaderMetricAndButton() {
        val doc = OpenUiLang.parse(
            """
            root = Card([header, open, save])
            header = CardHeader("Orders", "Today")
            open = Metric("Open", 12, "live")
            save = Button("Save", @ToAssistant("Save order"), "primary")
            old = TextContent("unused")
            """.trimIndent(),
        )
        val card = doc.root as OpenUiGroup
        assertTrue(card.card)
        assertEquals(3, card.children.size)
        val heading = card.children[0] as OpenUiHeading
        assertEquals("Orders", heading.title)
        assertEquals("Today", heading.subtitle)
        val metric = card.children[1] as OpenUiMetric
        assertEquals("Open", metric.label)
        assertEquals("12", metric.value)
        assertEquals("live", metric.hint)
        val button = card.children[2] as OpenUiButton
        assertEquals("Save", button.label)
        assertEquals(listOf("old"), doc.orphans)
        assertTrue(doc.errors.none { it.code == "no-root" })
    }

    @Test
    fun stackRowGridListTableAndChartShapes() {
        val doc = OpenUiLang.parse(
            """
            root = Stack([row, grid, list, table, bars, line, progress], "column")
            row = Row([left, right])
            left = TextContent("Left", "small")
            right = Badge("New", "info")
            grid = Grid([left, right], 2)
            list = ListBlock([item])
            item = ListItem("Milk", "2")
            table = Table([Col("Name", names), Col("Qty", qtys)])
            names = ["Milk", "Tea"]
            qtys = [2, 1]
            bars = BarChart(["Mon", "Tue"], [3, 5])
            line = LineChart(labels, Series("Rev", [1, 4]))
            labels = ["A", "B"]
            progress = Progress(40, 100, "Loading")
            """.trimIndent(),
        )
        val root = doc.root as OpenUiGroup
        assertEquals(OpenUiAxis.Vertical, root.axis)
        val row = root.children[0] as OpenUiGroup
        assertEquals(OpenUiAxis.Horizontal, row.axis)
        val grid = root.children[1] as OpenUiGroup
        assertEquals(OpenUiAxis.Grid, grid.axis)
        assertEquals(2, grid.columns)
        val list = root.children[2] as OpenUiGroup
        assertTrue(list.children.first() is OpenUiHeading)
        val table = root.children[3] as OpenUiTable
        assertEquals(listOf("Name", "Qty"), table.columns)
        assertEquals(listOf(listOf("Milk", "2"), listOf("Tea", "1")), table.rows)
        val bars = root.children[4] as OpenUiChart
        assertEquals(listOf(3.0, 5.0), bars.values)
        assertFalse(bars.line)
        val line = root.children[5] as OpenUiChart
        assertEquals(listOf(1.0, 4.0), line.values)
        assertTrue(line.line)
        val progress = root.children[6] as OpenUiProgress
        assertEquals(0.4, progress.fraction, 0.001)
    }

    @Test
    fun streamingChunksGrowThePageAndMatchAFinishedParse() {
        val stream = OpenUiStream()
        val first = stream.append("root = Card([header, kpis])\nheader = Head")
        assertTrue(first.root is OpenUiGroup)
        assertTrue((first.root as OpenUiGroup).children.isEmpty())
        assertTrue("Head" in first.unresolved || "header" in first.collectIds() || first.unresolved.isNotEmpty())

        val second = stream.append("er(\"Tickets\", \"Today\")\nkpis = Stack([open")
        val card = second.root as OpenUiGroup
        assertTrue(card.children.first() is OpenUiHeading)
        assertEquals("Tickets", (card.children.first() as OpenUiHeading).title)
        val stack = card.children[1] as OpenUiGroup
        assertTrue(stack.children.isEmpty())

        val third = stream.append(", closed])\nopen = Metric(\"Open\", @Count(rows))\n")
        assertNotNull(third.root?.collect()?.filterIsInstance<OpenUiMetric>()?.singleOrNull())
        assertEquals("0", third.root?.collect()?.filterIsInstance<OpenUiMetric>()?.single()?.value)

        val done = stream.finish()
        val batch = OpenUiLang.parse(stream.source(), streaming = false)
        assertEquals(done.root?.collect()?.map { it::class }, batch.root?.collect()?.map { it::class })
        assertEquals(done.errors.map { it.code }, batch.errors.map { it.code })
    }

    @Test
    fun partialStringFillsInAndPendingRewriteDoesNotReplaceAFinishedStatement() {
        val partial = OpenUiLang.parse(
            "root = Card([header])\nheader = Header(\"Monthly Rev",
            streaming = true,
        )
        val heading = partial.root?.collect()?.filterIsInstance<OpenUiHeading>()?.singleOrNull()
        assertNotNull(heading)
        assertEquals("Monthly Rev", heading!!.title)

        val grown = OpenUiLang.parse(
            "root = Card([header])\nheader = Header(\"Monthly Revenue\", \"Last 6 months\")\n",
            streaming = true,
        )
        val full = grown.root?.collect()?.filterIsInstance<OpenUiHeading>()?.singleOrNull()
        assertNotNull(full)
        assertEquals("Monthly Revenue", full!!.title)
        assertEquals("Last 6 months", full.subtitle)

        val held = OpenUiLang.parse(
            "root = Card([title])\ntitle = TextContent(\"Kept\")\nroot = Card([tit",
            streaming = true,
        )
        val texts = held.root?.collect()?.filterIsInstance<OpenUiText>().orEmpty()
        assertEquals(listOf("Kept"), texts.map { it.text })

        val replaced = OpenUiLang.parse(
            "root = Card([title])\ntitle = TextContent(\"Kept\")\nroot = Card([tit",
            streaming = false,
        )
        assertTrue(replaced.root?.collect()?.filterIsInstance<OpenUiText>().isNullOrEmpty())
    }

    @Test
    fun forwardReferenceAndMultilineTernaryResolve() {
        val doc = OpenUiLang.parse(
            """
            root = Stack([status, later])
            status = ${'$'}count > 0
              ? "Has items"
              : "Empty"
            ${'$'}count = 2
            later = TextContent("After")
            """.trimIndent(),
        )
        val texts = doc.root?.collect()?.filterIsInstance<OpenUiText>().orEmpty().map { it.text }
        assertEquals(listOf("Has items", "After"), texts)
        assertTrue(doc.unresolved.isEmpty())
    }

    @Test
    fun unknownComponentKeepsSiblingsAndReadableText() {
        val doc = OpenUiLang.parse(
            """
            root = Stack([known, mystery, empty])
            known = TextContent("Visible")
            mystery = WeirdWidget("Secret note", known)
            empty = NotACard()
            """.trimIndent(),
        )
        val group = doc.root as OpenUiGroup
        assertEquals("Visible", (group.children.first() as OpenUiText).text)
        assertTrue(group.children.any { node -> node.collect().any { it is OpenUiText && it.text == "Secret note" } || node is OpenUiFallback && node.text.contains("Secret") })
        assertTrue(doc.errors.any { it.code == "unknown-component" && it.detail == "WeirdWidget" })
        assertTrue(doc.errors.any { it.code == "unknown-component" && it.detail == "NotACard" })
        assertTrue(group.children.any { it is OpenUiFallback || it.collect().isNotEmpty() })
    }

    @Test
    fun malformedInputNeverThrows() {
        val samples = listOf(
            "",
            "   ",
            "{{{{",
            "root = ",
            "root = Card([",
            "not a program !!!",
            "root = Card([title])\ntitle = Header(\"unterminated",
            "/* \u0000 \u0001 */ root = Stack([])",
            "root = Card([a])\na = Button(\"Go\", @Nope(1, 2))",
            "\uD83D\uDE00".repeat(50) + "\nroot = TextContent(\"ok\")",
            "a".repeat(20_000),
        )
        samples.forEach { sample ->
            val doc = OpenUiLang.parse(sample)
            assertNotNull(doc)
            val streaming = OpenUiLang.parse(sample, streaming = true)
            assertNotNull(streaming)
        }
        val huge = "root = Card([" + "x,".repeat(5_000) + "])"
        assertNotNull(OpenUiLang.parse(huge))
        assertNull(OpenUiLang.parse("x".repeat(OpenUiLang.MAX_SOURCE_CHARS + 1)).root)
        assertEquals("limit", OpenUiLang.parse("y".repeat(OpenUiLang.MAX_SOURCE_CHARS + 1)).errors.first().code)
    }

    @Test
    fun messageExtractsOpenUiFencesAndLeavesPersonaViewAlone() {
        val message = """
            Hello

            ```persona-view
            {"type":"metric","label":"Open"}
            ```

            ```openui-lang
            root = Card([title])
            title = TextContent("From fence")
            ```

            ```openui-js
            console.log("skip")
            ```
        """.trimIndent()
        val extracted = OpenUiSources.extractMessage(message)
        assertTrue(extracted.sawFence)
        assertTrue(extracted.fenceClosed)
        assertFalse(extracted.program.contains("persona-view"))
        assertFalse(extracted.program.contains("console.log"))
        val doc = OpenUiLang.parse(extracted.program)
        assertEquals("From fence", doc.root?.collect()?.filterIsInstance<OpenUiText>()?.single()?.text)

        val partial = OpenUiSources.extractMessage("```openui\nroot = Stack([title])\ntitle = TextContent(\"Part\"")
        assertTrue(partial.sawFence)
        assertFalse(partial.fenceClosed)
        assertEquals("Part", OpenUiLang.parse(partial.program, streaming = true).root?.collect()?.filterIsInstance<OpenUiText>()?.single()?.text)

        val blocks = SpatialMarkdownParser.parse(message)
        val persona = blocks.filterIsInstance<SpatialMarkdownBlock.CodeBlock>().first { it.language == "persona-view" }
        val openui = blocks.filterIsInstance<SpatialMarkdownBlock.CodeBlock>().first { it.language == "openui-lang" }
        assertTrue(persona.closed)
        assertFalse(OpenUiSources.isOpenUiLanguage(persona.language))
        assertTrue(openui.closed)
        assertTrue(OpenUiSources.isOpenUiLanguage(openui.language))
        assertTrue(openui.code.contains("From fence"))

        val unclosed = SpatialMarkdownParser.parse("See\n\n```openui\nroot = Card([])")
        val fence = unclosed.filterIsInstance<SpatialMarkdownBlock.CodeBlock>().single()
        assertEquals("openui", fence.language)
        assertFalse(fence.closed)
    }

    @Test
    fun actionsDispatchInOrderAndRejectUnsafeUrls() {
        val session = OpenUiSession()
        session.sync(
            """
            ${'$'}saved = false
            ${'$'}note = "draft"
            root = Card([save, plain, link, bad, setOnly])
            save = Button("Save", Action([@Set(${'$'}saved, true), @ToAssistant("Save order", ${'$'}note)]))
            plain = Button("Refresh")
            link = Button("Docs", @OpenUrl("https://example.com/docs"))
            bad = Button("Bad", @OpenUrl("javascript:alert(1)"))
            setOnly = Button("Rename", @Set(${'$'}note, "final"))
            """.trimIndent(),
            streaming = false,
        )
        val buttons = session.document.root?.collect()?.filterIsInstance<OpenUiButton>().orEmpty()
        val save = buttons.first { it.label == "Save" }
        val events = session.press(save.id)
        assertEquals(listOf("Save order"), events.filterIsInstance<OpenUiHostEvent.ContinueConversation>().map { it.message })
        assertEquals(OpenUiValue.Str("draft"), events.filterIsInstance<OpenUiHostEvent.ContinueConversation>().single().context)
        assertEquals(OpenUiValue.Bool(true), session.state()["\$saved"])

        val plain = session.document.root?.collect()?.filterIsInstance<OpenUiButton>()?.first { it.label == "Refresh" }
        assertNotNull(plain)
        val plainEvents = session.press(plain!!.id)
        assertEquals("Refresh", (plainEvents.single() as OpenUiHostEvent.ContinueConversation).message)

        val link = session.document.root?.collect()?.filterIsInstance<OpenUiButton>()?.first { it.label == "Docs" }
        val linkEvents = session.press(link!!.id)
        assertEquals("https://example.com/docs", (linkEvents.single() as OpenUiHostEvent.OpenUrl).url)

        val bad = session.document.root?.collect()?.filterIsInstance<OpenUiButton>()?.first { it.label == "Bad" }
        assertTrue(session.press(bad!!.id).isEmpty())

        val rename = session.document.root?.collect()?.filterIsInstance<OpenUiButton>()?.first { it.label == "Rename" }
        assertTrue(session.press(rename!!.id).isEmpty())
        assertEquals(OpenUiValue.Str("final"), session.state()["\$note"])

        session.edit("\$note", "typed")
        assertEquals(OpenUiValue.Str("typed"), session.state()["\$note"])
        val again = OpenUiLang.parse(
            """
            ${'$'}note = "draft"
            root = TextContent(${'$'}note)
            """.trimIndent(),
        )
        assertEquals("draft", (again.root as OpenUiText).text)
    }

    @Test
    fun commentsDuplicatesAndCountStayStable() {
        val doc = OpenUiLang.parse(
            """
            // lead comment
            root = Card([title]) # trailing
            title = TextContent("First")
            title = TextContent("Second")
            rows = ["a", "b", "c"]
            count = TextContent("" + @Count(rows))
            root = Stack([title, count])
            """.trimIndent(),
        )
        val root = doc.root
        val texts = root?.collect()?.filterIsInstance<OpenUiText>().orEmpty().map { it.text }
        assertEquals(listOf("Second", "3"), texts)
        require(root is OpenUiGroup)
        assertFalse(root.card)
    }

    @Test
    fun missingPressAndEmptyActionDoNotThrow() {
        val session = OpenUiSession()
        session.sync("root = Card([])\n", streaming = false)
        assertTrue(session.press("missing").isEmpty())
        session.sync("root = Button(\"\", @OpenUrl(\"file:///tmp/x\"))", streaming = false)
        assertTrue(session.press("root").isEmpty())
    }

    private fun OpenUiDocument.collectIds(): List<String> = root?.collect()?.map { it.id }.orEmpty()
}
