package persona.core.domain.navigation

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.api.OverviewCardSpan
import persona.core.contracts.api.OverviewEntry

class OverviewArrangementTest {
    private data class FakeCard(val extension: String, val id: String)

    private val cards = listOf(
        FakeCard("colab-pool", "status"),
        FakeCard("finance", "summary"),
    )

    @Test fun defaultOrderPlacesBuiltInSectionsFirstThenExtensionCards() {
        val arranged = arrangeOverview(cards, emptyList(), FakeCard::extension, FakeCard::id)
        assertEquals(
            listOf("section:needs_you", "section:unread", "section:working", "colab-pool/status", "finance/summary"),
            arranged.map { it.key },
        )
        assertTrue(arranged.none { it.hidden })
        val runs = overviewRuns(arranged)
        assertEquals(4, runs.size)
        assertTrue(runs[3] is OverviewRun.Cards)
        assertTrue(halvesPaired((runs[3] as OverviewRun.Cards).cards))
    }

    @Test fun alwaysShownSectionCannotBeHiddenAndNewCardsFollowLastPlacedCard() {
        val prefs = listOf(
            OverviewEntry.Card("colab-pool", "status", span = OverviewCardSpan.Full),
            OverviewEntry.Section("needs_you", hidden = true),
            OverviewEntry.Section("unread", hidden = true),
        )
        val arranged = arrangeOverview(cards, prefs, FakeCard::extension, FakeCard::id)
        assertEquals(
            listOf("colab-pool/status", "finance/summary", "section:needs_you", "section:unread", "section:working"),
            arranged.map { it.key },
        )
        val needs = arranged.first { it.key == "section:needs_you" }
        assertFalse(needs.hidden)
        assertTrue(arranged.first { it.key == "section:unread" }.hidden)
        val firstCard = arranged.first() as ArrangedOverviewItem.Card
        assertEquals(OverviewCardSpan.Full, firstCard.span)
        assertFalse(halvesPaired(listOf(firstCard)))
    }

    @Test fun writtenPreservesWebOnlySectionsAndOtherAssistantsCards() {
        val previous = listOf(
            OverviewEntry.Section("computers"),
            OverviewEntry.Section("tokens", hidden = true),
            OverviewEntry.Card("other-ext", "hidden-card"),
            OverviewEntry.Card("colab-pool", "status"),
        )
        val arranged = arrangeOverview(cards, previous, FakeCard::extension, FakeCard::id)
        val edited = moveOverviewEntry(entriesOf(arranged), "colab-pool/status", -1)
        val result = writtenOverviewPrefs(arranged, edited, previous)
        assertTrue(result.any { it == OverviewEntry.Section("computers") })
        assertTrue(result.any { it == OverviewEntry.Section("tokens", hidden = true) })
        assertTrue(result.any { it == OverviewEntry.Card("other-ext", "hidden-card") })
        val colabIndex = result.indexOfFirst { it.key == "colab-pool/status" }
        val workingIndex = result.indexOfFirst { it.key == "section:working" }
        assertTrue(colabIndex < workingIndex)
    }

    @Test fun cardsOnlyEditStaysCardsOnlyWhenSectionsWereNotTouched() {
        val previous = listOf(
            OverviewEntry.Card("finance", "summary"),
            OverviewEntry.Card("colab-pool", "status"),
        )
        val arranged = arrangeOverview(cards, previous, FakeCard::extension, FakeCard::id)
        val edited = changeOverviewEntry(entriesOf(arranged), "finance/summary", span = OverviewCardSpan.Full)
        val result = writtenOverviewPrefs(arranged, edited, previous)
        assertTrue(result.none { it is OverviewEntry.Section })
        assertEquals(
            listOf(
                OverviewEntry.Card("finance", "summary", span = OverviewCardSpan.Full),
                OverviewEntry.Card("colab-pool", "status", span = OverviewCardSpan.Half),
            ),
            result,
        )
    }

    @Test fun keepOverviewSectionsOverlaysCardsOnlyRemoteUpdate() {
        val stored = listOf(
            OverviewEntry.Section("needs_you"),
            OverviewEntry.Card("colab-pool", "status"),
            OverviewEntry.Section("working", hidden = true),
            OverviewEntry.Card("finance", "summary"),
        )
        val remoteCardsOnly = listOf(
            OverviewEntry.Card("finance", "summary", span = OverviewCardSpan.Full),
            OverviewEntry.Card("colab-pool", "status"),
            OverviewEntry.Card("new-ext", "card"),
        )
        val merged = keepOverviewSections(stored, remoteCardsOnly)
        assertEquals(
            listOf(
                "section:needs_you",
                "finance/summary",
                "section:working",
                "colab-pool/status",
                "new-ext/card",
            ),
            merged.map { it.key },
        )
        assertEquals(emptyList<OverviewEntry>(), keepOverviewSections(stored, emptyList()))
    }

    @Test fun dropAndChangeHelpersEnforceBoundsAndAlwaysShown() {
        val base = listOf(
            OverviewEntry.Section("needs_you"),
            OverviewEntry.Section("unread"),
            OverviewEntry.Card("colab-pool", "status"),
        )
        val dropped = dropOverviewEntry(base, "colab-pool/status", "section:needs_you")
        assertEquals(listOf("colab-pool/status", "section:needs_you", "section:unread"), dropped.map { it.key })

        val attemptedHide = changeOverviewEntry(base, "section:needs_you", hidden = true)
        assertFalse(attemptedHide.first().hidden)

        val hiddenUnread = changeOverviewEntry(base, "section:unread", hidden = true)
        assertTrue(hiddenUnread[1].hidden)
    }
}
