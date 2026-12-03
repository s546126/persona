package persona.android.navigation

import androidx.navigation3.runtime.NavKey
import kotlinx.serialization.Serializable

/** Global Overview Home route opened from the sidebar's top-level Overview (`home`) entry. */
@Serializable
internal data object OverviewRoute : NavKey
