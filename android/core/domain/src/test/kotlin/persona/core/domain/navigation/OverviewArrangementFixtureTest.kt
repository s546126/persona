package persona.core.domain.navigation

import java.io.File
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.JsonCodec
import persona.core.contracts.api.OverviewEntry
import persona.core.contracts.api.OverviewNavigationWire

/**
 * Replays `spec/fixtures/navigation/overview-arrangement.json`: Android draws the cards in the order, and hides the same
 * ones, as the manager resolves (`server/internal/assistant/navprefs/overview.go`) and the web does. Its own sections are
 * other ones than the web's, so only the cards are compared.
 */
class OverviewArrangementFixtureTest {
    private fun fixture(): JsonElement {
        val name = "spec/fixtures/navigation/overview-arrangement.json"
        val file = generateSequence(File("").absoluteFile) { it.parentFile }.map { File(it, name) }.first(File::isFile)
        return JsonCodec.parseToJsonElement(file.readText())
    }

    @Test fun cardsComeAsTheManagerResolvesThem() {
        val cases = fixture().jsonObject.getValue("cases").jsonArray.map { it.jsonObject }
        assertTrue(cases.isNotEmpty())
        for (case in cases) {
            val name = case.getValue("name").jsonPrimitive.content
            val cards = case.getValue("cards").jsonArray.map { it.jsonPrimitive.content }
            val items = OverviewNavigationWire.decodeArrayOrNull(case.getValue("items")).orEmpty()
            val prefs = OverviewNavigationWire.decodeArrayOrNull(case.getValue("prefs")).orEmpty()
            // The wire drops ids no extension can have; the hub offers those cards to no phone either.
            val listed = cards.filter { key -> key.startsWith("-pages/") || !key.startsWith("-") }
            fun drawn(from: List<OverviewEntry>) = arrangeOverview(
                cards = listed, prefs = from,
                extensionOf = { it.substringBefore('/') }, idOf = { it.substringAfter('/') }, isExtensionSlot = { true },
            ).filterIsInstance<ArrangedOverviewItem.Card<String>>().map { Triple(it.key, it.hidden, it.span) }
            val expected = items.filterIsInstance<OverviewEntry.Card>().map { Triple(it.key, it.hidden, it.span) }
            assertEquals(name, expected, drawn(prefs))
            assertEquals("$name, from the resolved items", expected, drawn(items))
        }
    }
}
