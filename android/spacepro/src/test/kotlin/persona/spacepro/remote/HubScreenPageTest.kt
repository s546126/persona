package persona.spacepro.remote

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class HubScreenPageTest {
    @Test
    fun urlKeepsTheTokenInTheFragment() {
        val url = HubScreenPage.url(
            hubBaseUrl = "https://hub.example.com/",
            machineId = "mac-1",
            machineName = "Studio Mac",
            token = "secret+token",
        )
        assertTrue(url.startsWith("https://hub.example.com/screen/mac-1#"))
        assertTrue(url.contains("&embed=1"))
        assertFalse(url.contains("embedded="))
        assertFalse(url.contains("view_only="))
        assertTrue(!url.substringBefore('#').contains("secret"))
    }

    @Test
    fun reconnectChangesMoreThanTheFragment() {
        fun url(reload: Int) = HubScreenPage.url("https://hub.example.com", "mac-1", "Studio Mac", "t", reload)
        // The loaded page strips its fragment, leaving path + query in the address bar.
        val afterFirstLoad = url(0).substringBefore('#')
        assertEquals("https://hub.example.com/screen/mac-1", afterFirstLoad)
        val reconnect = url(1)
        assertTrue(reconnect.substringBefore('#') != afterFirstLoad)
        assertEquals("https://hub.example.com/screen/mac-1?reload=1", reconnect.substringBefore('#'))
        assertTrue(url(2).substringBefore('#') != reconnect.substringBefore('#'))
        assertTrue(reconnect.substringAfter('#').startsWith("token=t&"))
    }

    @Test
    fun allowsHttpsAndPrivateHttpOnly() {
        val lanHost = listOf(192, 168, 1, 50).joinToString(".")
        assertTrue(HubScreenPage.isAllowedHubUrl("https://hub.example.com"))
        // Cleartext only to loopback, as pairing allows (#21352); a LAN hub uses its TLS port.
        assertFalse(HubScreenPage.isAllowedHubUrl("http://$lanHost:18660"))
        assertTrue(HubScreenPage.isAllowedHubUrl("http://127.0.0.1:18660"))
        assertFalse(HubScreenPage.isAllowedHubUrl("http://public.example.com:18660"))
    }

    @Test
    fun sameOriginComparesSchemeHostAndPort() {
        assertTrue(HubScreenPage.isSameHubOrigin("https://hub.example.com/screen/m1", "https://hub.example.com:443"))
        assertFalse(HubScreenPage.isSameHubOrigin("https://evil.example.com/screen/m1", "https://hub.example.com"))
        assertFalse(HubScreenPage.isSameHubOrigin("http://hub.example.com/screen/m1", "https://hub.example.com"))
    }

    @Test
    fun originKeyFillsDefaultPorts() {
        assertEquals("hub.example.com:443", HubScreenPage.originKey("https://Hub.example.com/x"))
        assertEquals("[::1]:18660", HubScreenPage.originKey("http://[::1]:18660"))
        assertNull(HubScreenPage.originKey("ftp://hub.example.com"))
    }
}
