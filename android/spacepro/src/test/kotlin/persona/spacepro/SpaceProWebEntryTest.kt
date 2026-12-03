package persona.spacepro

import java.net.URI
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import persona.spacepro.state.HubWebAccess
import persona.spacepro.state.HubWebDestination
import persona.spacepro.state.SpatialAppController

class SpaceProWebEntryTest {
    private val hub = HubWebAccess(hubUrl = "https://hub.example.com:8443", bearerToken = "example value")

    @Test
    fun onlyWorkspaceEntriesReceiveTheSignInFragment() {
        val route = HubWebDestination.Extensions.routePath
        val uri = URI(requireNotNull(SpatialAppController.buildAuthenticatedWebUrl(hub, route)))
        assertEquals("hub.example.com:8443", uri.rawAuthority)
        assertEquals("/settings", uri.path)
        assertEquals("tab=extensions", uri.query)
        assertEquals("token=example+value", uri.rawFragment)
    }

    @Test
    fun ambiguousOrCallerSuppliedRoutesReceiveNoCredential() {
        val invalid = listOf("/bad\\segment", "/%2ftodos", "/todos\n", "/todos#extra", "/unregistered")
        invalid.forEach { assertNull(SpatialAppController.buildAuthenticatedWebUrl(hub, it)) }
        assertNull(SpatialAppController.buildAuthenticatedWebUrl(hub.copy(hubUrl = hub.hubUrl + "?x=1"), "/todos"))
        assertNull(SpatialAppController.buildAuthenticatedWebUrl(hub.copy(hubUrl = hub.hubUrl + "#bookmark"), "/todos"))
    }
}
