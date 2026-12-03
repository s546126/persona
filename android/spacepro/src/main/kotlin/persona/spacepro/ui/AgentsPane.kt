package persona.spacepro.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.pico.spatial.ui.design.Button
import com.pico.spatial.ui.design.ButtonDefaults
import com.pico.spatial.ui.design.Divider
import com.pico.spatial.ui.design.PicoTheme
import com.pico.spatial.ui.design.Text
import com.pico.spatial.ui.foundation.hover.spatialHoverEffect
import kotlinx.coroutines.CancellationException
import persona.core.contracts.AgentState
import persona.core.contracts.Session
import persona.core.contracts.SessionKey
import persona.core.contracts.api.AgentLauncher
import persona.core.contracts.api.ConnectionState
import persona.spacepro.R
import persona.spacepro.state.AgentQuickFilter
import persona.spacepro.state.SpatialUiState
import persona.spacepro.state.WorkspaceMode

@Composable
fun AgentsPane(
    state: SpatialUiState,
    onSelectFilter: (AgentQuickFilter) -> Unit,
    onInspectSession: (SessionKey) -> Unit,
    loadLaunchers: suspend (String) -> List<AgentLauncher>,
    onStartQuickAgent: (String, AgentLauncher) -> Unit,
    onOpenConnectionSettings: () -> Unit,
) {
    val sessions = remember(state.sessions, state.selectedMachineFilterId, state.agentFilter) {
        state.filteredAgentSessions
    }
    val machines = remember(state.machines) { state.machines.associateBy { it.id } }
    val target = if (state.selectedMachineFilterId == null) state.machines.firstOrNull { it.online } else machines[state.selectedMachineFilterId]
    val live = state.workspaceMode as? WorkspaceMode.Live
    var choosingLauncher by remember(live?.hubId, target?.id, live?.connectionState) { mutableStateOf(false) }

    Column(
        modifier = Modifier.fillMaxSize().padding(horizontal = 24.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
        ) {
            Row(
                modifier = Modifier.glassCardSurface(radius = SpatialTokens.PillRadius).padding(3.dp),
            ) {
                AgentQuickFilter.entries.forEach { filter ->
                    val title = when (filter) {
                        AgentQuickFilter.All -> R.string.spacepro_filter_all
                        AgentQuickFilter.NeedsYou -> R.string.spacepro_filter_needs_you
                        AgentQuickFilter.Working -> R.string.spacepro_filter_working
                    }
                    SpatialSegment(stringResource(title), selected = state.agentFilter == filter) {
                        onSelectFilter(filter)
                    }
                }
            }
            Spacer(modifier = Modifier.weight(1f))
            if (live?.connectionState == ConnectionState.Online && target?.online == true) {
                Button(
                    onClick = { choosingLauncher = !choosingLauncher },
                    enabled = !state.startingQuickAgent,
                    size = ButtonDefaults.Regular,
                    modifier = Modifier.spatialHitTarget(),
                    leadingIcon = { SpatialLeadingIcon(R.drawable.ic_spacepro_add) },
                ) {
                    Text(stringResource(
                        if (state.startingQuickAgent) R.string.spacepro_starting_agent_session
                        else R.string.spacepro_new_agent_session,
                    ), style = spatialBodyStyle(), maxLines = 1)
                }
            }
        }

        if (choosingLauncher && target != null) {
            LauncherPicker(target.id, target.displayName, loadLaunchers) { launcher ->
                choosingLauncher = false
                onStartQuickAgent(target.id, launcher)
            }
        } else if (sessions.isEmpty()) {
            Box(modifier = Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
                ) {
                    val message = when {
                        live != null && live.connectionState == ConnectionState.Connecting -> R.string.spacepro_connecting_badge
                        live != null && live.connectionState != ConnectionState.Online -> R.string.spacepro_sessions_offline
                        state.agentFilter != AgentQuickFilter.All -> R.string.spacepro_no_agents
                        else -> R.string.spacepro_no_sessions_yet
                    }
                    SessionMark(R.drawable.ic_lucide_messages_square)
                    Text(stringResource(message), style = spatialSubtitleStyle(), color = PicoTheme.colorScheme.labelPrimary)
                    if (live != null && live.connectionState != ConnectionState.Online) {
                        Button(onClick = onOpenConnectionSettings, modifier = Modifier.spatialHitTarget()) {
                            Text(stringResource(R.string.spacepro_settings_connection), maxLines = 1)
                        }
                    } else if (state.agentFilter != AgentQuickFilter.All) {
                        Button(onClick = { onSelectFilter(AgentQuickFilter.All) }, modifier = Modifier.spatialHitTarget()) {
                            Text(stringResource(R.string.spacepro_all_sessions), maxLines = 1)
                        }
                    }
                }
            }
        } else {
            val waiting = sessions.count { it.foldedState == AgentState.NeedsYou }
            val split = state.agentFilter == AgentQuickFilter.All && waiting in 1 until sessions.size
            LazyColumn(modifier = Modifier.weight(1f).fillMaxWidth()) {
                itemsIndexed(sessions, key = { _, session -> session.key.path }) { index, session ->
                    if (split && (index == 0 || index == waiting)) {
                        val label = if (session.foldedState == AgentState.NeedsYou) R.string.spacepro_filter_needs_you
                            else R.string.spacepro_more_sessions
                        Text(stringResource(label), style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary,
                            modifier = Modifier.padding(horizontal = SpatialTokens.GapCozy, vertical = SpatialTokens.GapCozy))
                    }
                    AgentSessionRow(session, machines[session.machineId]?.displayName) { onInspectSession(session.key) }
                    Divider(modifier = Modifier.fillMaxWidth())
                }
            }
        }
    }
}

@Composable
private fun AgentSessionRow(session: Session, machineName: String?, onOpen: () -> Unit) {
    Row(
        modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(SpatialTokens.ControlRadius))
            .spatialControlFocus().spatialHoverEffect().clickable(role = Role.Button, onClick = onOpen)
            .padding(horizontal = SpatialTokens.GapCozy, vertical = SpatialTokens.GapMin),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(SpatialTokens.GapMin),
    ) {
        SessionMark(R.drawable.ic_lucide_terminal)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(session.displayTitle, style = spatialSubtitleStyle(), maxLines = 1, overflow = TextOverflow.Ellipsis)
            val context = listOfNotNull(
                session.agentLabel.takeIf(String::isNotBlank),
                machineName,
                session.folderName.takeIf(String::isNotBlank),
                session.branch?.takeIf(String::isNotBlank),
            ).distinct().joinToString(" · ")
            if (context.isNotBlank()) {
                Text(context, style = spatialMetaStyle(), color = PicoTheme.colorScheme.labelSecondary,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        StatusDot(color = agentStateColor(session.foldedState), size = 7.dp)
        Text(stringResource(agentStateLabelRes(session.foldedState)), style = spatialMetaStyle(),
            color = PicoTheme.colorScheme.labelSecondary, maxLines = 1)
        SpatialLeadingIcon(R.drawable.ic_spacepro_arrow_right, tint = PicoTheme.colorScheme.labelTertiary)
    }
}

@Composable
private fun LauncherPicker(
    machineId: String,
    machineName: String,
    loadLaunchers: suspend (String) -> List<AgentLauncher>,
    onSelect: (AgentLauncher) -> Unit,
) {
    var launchers by remember(machineId) { mutableStateOf<List<AgentLauncher>?>(null) }
    var failed by remember(machineId) { mutableStateOf(false) }
    var attempt by remember(machineId) { mutableStateOf(0) }

    LaunchedEffect(machineId, attempt) {
        try {
            failed = false
            launchers = null
            launchers = loadLaunchers(machineId).distinctBy { it.name }
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            failed = true
        }
    }

    LazyColumn(modifier = Modifier.fillMaxSize()) {
        item {
            Text(stringResource(R.string.spacepro_choose_launcher, machineName), style = spatialSubtitleStyle(),
                modifier = Modifier.padding(vertical = SpatialTokens.GapMin))
        }
        val available = launchers
        when {
            failed -> item {
                Button(onClick = { attempt++ }, modifier = Modifier.spatialHitTarget()) {
                    Text(stringResource(R.string.spacepro_retry_launchers), maxLines = 1)
                }
            }
            available == null || available.isEmpty() -> item {
                Text(stringResource(if (available == null) R.string.spacepro_loading_launchers else R.string.spacepro_no_launchers),
                    style = spatialBodyStyle(), color = PicoTheme.colorScheme.labelSecondary)
            }
            else -> items(available, key = { it.name }) { launcher ->
                Row(
                    modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(SpatialTokens.ControlRadius))
                        .spatialControlFocus().spatialHoverEffect().clickable(role = Role.Button) { onSelect(launcher) }
                        .padding(SpatialTokens.GapRelaxed),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(launcher.title, style = spatialBodyStyle(), modifier = Modifier.weight(1f),
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                    SpatialLeadingIcon(R.drawable.ic_spacepro_arrow_right, tint = PicoTheme.colorScheme.labelTertiary)
                }
                Divider(modifier = Modifier.fillMaxWidth())
            }
        }
    }
}
