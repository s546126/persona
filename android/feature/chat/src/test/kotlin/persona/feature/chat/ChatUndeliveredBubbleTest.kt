package persona.feature.chat

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.UndeliveredMessage
import persona.core.designsystem.AppStyle
import persona.core.designsystem.PersonaTheme

@RunWith(AndroidJUnit4::class)
class ChatUndeliveredBubbleTest {
    @get:Rule val rule = createComposeRule()

    @Config(sdk = [35], qualifiers = "en-w400dp-h800dp-xhdpi")
    @Test fun queuedMessageShowsCleanCopyWithoutNotDeliveredWrapperAndKeepsDelete() {
        val actions = mutableListOf<DeliveryAction>()
        rule.setContent {
            PersonaTheme(darkTheme = false, reduceMotion = true, style = AppStyle.Glass) {
                UndeliveredBubble(
                    UndeliveredMessage(
                        id = "q1",
                        text = "Follow up after current work",
                        at = "2026-12-03T12:00:00Z",
                        state = "waiting",
                        queued = true,
                        error = "Queued — will send when the current work finishes",
                    ),
                    glass = false,
                    busy = false,
                    canSend = true,
                    onAction = { actions += it },
                )
            }
        }
        rule.onNodeWithText("Queued — will send when the current work finishes").assertExists()
        rule.onNodeWithText("Delete").assertExists().performClick()
        assertEquals(listOf(DeliveryAction.Delete), actions)
    }

    @Config(sdk = [35], qualifiers = "en-w400dp-h800dp-xhdpi")
    @Test fun queuedMessageFallsBackToLocalizedDefaultWhenErrorEmpty() {
        rule.setContent {
            PersonaTheme(darkTheme = false, reduceMotion = true, style = AppStyle.Glass) {
                UndeliveredBubble(
                    UndeliveredMessage(
                        id = "q2",
                        text = "Waiting",
                        at = "2026-12-03T12:00:00Z",
                        state = "waiting",
                        queued = true,
                    ),
                    glass = false,
                    busy = false,
                    canSend = true,
                    onAction = null,
                )
            }
        }
        rule.onNodeWithText("Queued — will send when the current work finishes").assertExists()
    }

    @Config(sdk = [35], qualifiers = "en-w400dp-h800dp-xhdpi")
    @Test fun legacyOfflineWaitingRetainsNotDeliveredWarningCopy() {
        rule.setContent {
            PersonaTheme(darkTheme = false, reduceMotion = true, style = AppStyle.Glass) {
                UndeliveredBubble(
                    UndeliveredMessage(
                        id = "off1",
                        text = "Offline message",
                        at = "2026-12-03T12:00:00Z",
                        state = "waiting",
                        error = "The assistant's computer is not connected",
                    ),
                    glass = false,
                    busy = false,
                    canSend = true,
                    onAction = null,
                )
            }
        }
        rule.onNodeWithText("Not delivered: The assistant's computer is not connected. It will be sent automatically.").assertExists()
    }
}
