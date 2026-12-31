// The cloud panel's rules that need no DOM (docs/design/machine-cloud-ops.md "The panel"): one row for every server of
// every connected provider, linked to a computer or not. Power (the provider's word), connection (whether Persona
// reaches the computer), the computer's health and the provider's notes on cost and credits are four facts: none is
// read from another, and what nobody said is "unknown". Unit-tested on its own (cloud-servers.test.ts).
import { t } from "../i18n";
import { hasAction, hostName, lifecycleNotes, transitional } from "./cloud-hosts";
import type { CloudBinding, CloudHost, CloudHosts, CloudInstance, CloudInstanceState, CloudKeep, CloudProviderProblem, CloudProviderState } from "./extension-wire";
import { alertLabel, machineAlerts } from "./machine-alerts";
import type { Machine, MachineMetrics } from "./types";

export interface CloudPanelData {
  /** null until the providers were asked, or when they could not be. */
  hosts: CloudHosts | null;
  known: readonly CloudProviderState[];
  bindings: readonly CloudBinding[];
  /** null from a hub that can't keep a computer online. */
  keeps: readonly CloudKeep[] | null;
}

export type RowProblem = { code: string; error?: string };

export interface ServerRow {
  key: string;
  /** What the owner calls it: the linked computer's name, else the server's. */
  name: string;
  /** The server's own name, when `name` is the computer's. */
  serverName: string;
  extension: string;
  providerName: string;
  vendor: string;
  /** The linked computer's id; `machine` is missing when this assistant doesn't list it. */
  mid?: string;
  machine?: Machine;
  binding?: CloudBinding;
  host?: CloudHost;
  keep?: CloudKeep;
  /** The provider's last word on its power; undefined when nobody can say now. */
  power?: CloudInstanceState;
  /** Why the provider can't be asked about it. */
  problem?: RowProblem;
}

type Named = Pick<CloudBinding, "extension" | "provider" | "account" | "instance">;
const keyOf = (r: Named) => [r.extension, r.provider, r.account, r.instance].join("/");

export function serverRows(data: CloudPanelData, machines: readonly Machine[]): ServerRow[] {
  const bindings = new Map(data.bindings.map((b) => [keyOf(b), b]));
  const keeps = new Map((data.keeps ?? []).map((k) => [k.machine_id as string, k]));
  const linked = (binding: CloudBinding | undefined, serverName: string) => {
    const mid = binding?.machine_id as string | undefined;
    const machine = mid ? machines.find((m) => m.id === mid) : undefined;
    return { mid, machine, binding, keep: mid ? keeps.get(mid) : undefined, name: machine?.name || mid || serverName, serverName };
  };
  const rows: ServerRow[] = (data.hosts?.hosts ?? []).map((host) => {
    const key = keyOf({ extension: host.extension, provider: host.provider, account: host.instance.account, instance: host.instance.id });
    const binding = bindings.get(key);
    bindings.delete(key);
    return { key, extension: host.extension, providerName: host.provider_name, vendor: host.vendor, host, power: host.instance.state, ...linked(binding, hostName(host.instance)) };
  });
  // a linked server that no provider listed: it stays in the list with the reason, never with a state it had once
  for (const [key, b] of bindings) {
    rows.push({
      key,
      extension: b.extension,
      providerName: b.provider_name?.trim() || b.provider,
      vendor: b.vendor?.trim() || b.provider,
      problem: rowProblem(data, b),
      ...linked(b, b.display_name?.trim() || b.instance),
    });
  }
  return rows.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name) || a.key.localeCompare(b.key));
}

/** The computers a server can be linked to: those with no link, or with one whose provider's extension is gone. */
export function linkable<M extends Pick<Machine, "id">>(data: CloudPanelData, machines: readonly M[]): M[] {
  return machines.filter((m) => data.bindings.every((b) => (b.machine_id as string) !== m.id || rowProblem(data, b)?.code === "not_installed"));
}

function rowProblem(data: CloudPanelData, b: CloudBinding): RowProblem | undefined {
  const state = data.known.find((p) => p.extension === b.extension && p.id === b.provider);
  if (state && state.status !== "ready") return { code: state.status === "off" ? "provider_off" : state.status };
  const said = data.hosts?.problems.find((p) => p.extension === b.extension && p.provider === b.provider);
  if (said) return { code: said.code, error: said.error };
  // asked, and answered in full without it; a partial answer or none proves nothing
  return data.hosts && !data.hosts.partial ? { code: "not_found" } : undefined;
}

/** Whether only the owner can move it on: its provider is gone, or Persona stopped keeping it online. A server shut
 *  down in Persona was the owner's own wish. */
export function needsOwner(r: ServerRow): boolean {
  return r.problem?.code === "not_installed" || (!!r.keep?.on && r.keep.phase === "stopped" && r.keep.reason !== "shut_down");
}

function rank(r: ServerRow): number {
  if (needsOwner(r)) return 0;
  if (r.machine && !r.machine.online) return 1;
  return r.mid ? 2 : 3;
}

export type Tone = "green" | "orange" | "red" | "neutral";
export interface Fact {
  text: string;
  tone: Tone;
}

/** Whether Persona reaches the computer. A server no computer is linked to has no connection to speak of. */
export function connectionFact(r: ServerRow): Fact {
  if (!r.mid) return { text: t("cloud-servers.not_linked"), tone: "neutral" };
  if (!r.machine) return { text: t("machines-cloud.state_unknown"), tone: "neutral" };
  return r.machine.online ? { text: t("machines.online"), tone: "green" } : { text: t("machines.offline"), tone: "orange" };
}

/** What the computer itself reports. Only a computer that is online and was measured can be called fine. */
export function healthFact(r: ServerRow, metrics: readonly MachineMetrics[] | null): Fact {
  const unknown: Fact = { text: t("machines-cloud.state_unknown"), tone: "neutral" };
  if (!r.machine?.online) return unknown;
  const mm = metrics?.find((m) => m.machine_id === r.machine!.id);
  const worst = machineAlerts({ machine: r.machine, metrics: mm })[0];
  if (worst) return { text: alertLabel(worst), tone: worst.severity === "critical" ? "red" : worst.severity === "warning" ? "orange" : "neutral" };
  return mm?.latest ? { text: t("cloud-servers.health_ok"), tone: "green" } : unknown;
}

/** The provider's own words on price, credits and what ends the server, one line each. None: it didn't say. */
export function costNotes(instance: Pick<CloudInstance, "state_detail" | "lifecycle"> | undefined, now = Date.now()): string[] {
  const said = instance?.state_detail?.split(" · ").map((s) => s.trim()).filter(Boolean) ?? [];
  return [...said, ...lifecycleNotes(instance?.lifecycle, now)];
}

/** The one button a row leads with; everything else is in its menu. */
export type RowAction = "connect_again" | "provider_settings" | "link" | "start" | "reconnect" | "none";

export function rowAction(r: ServerRow): RowAction {
  if (r.problem?.code === "not_installed") return "connect_again";
  if (r.problem && ["provider_off", "not_running", "not_signed_in"].includes(r.problem.code)) return "provider_settings";
  if (!r.mid) return r.host && r.power !== "terminated" ? "link" : "none";
  // Persona is on it: a second start by hand would only cross with it
  if (r.keep?.on && r.keep.phase === "acting") return "none";
  if (!r.machine || r.machine.online) return "none";
  if (r.power === "running") return "reconnect";
  return (r.power === "stopped" || r.power === "preempted") && hasAction(r.host, "start") ? "start" : "none";
}

/** Whether something is on its way, so the page reads again soon. */
export function moving(data: CloudPanelData): boolean {
  return !!data.hosts?.hosts.some((h) => transitional(h.instance.state)) || !!data.keeps?.some((k) => k.on && k.phase === "acting");
}

export interface ProviderRow extends CloudProviderState {
  servers?: number;
  problem?: CloudProviderProblem;
}

/** The providers with how many servers each listed; a provider that failed has its reason and no count. */
export function providerRows(data: CloudPanelData): ProviderRow[] {
  return data.known.map((p) => {
    const problem = data.hosts?.problems.find((x) => x.extension === p.extension && x.provider === p.id);
    const listed = data.hosts && p.status === "ready" && !problem;
    return { ...p, problem, servers: listed ? data.hosts!.hosts.filter((h) => h.extension === p.extension && h.provider === p.id).length : undefined };
  });
}

/** The pill of a provider: working only when it answered. */
export function providerFact(p: ProviderRow): Fact {
  if (p.status === "not_installed") return { text: t("cloud-servers.provider_not_installed"), tone: "orange" };
  if (p.status === "off") return { text: t("cloud-servers.provider_off"), tone: "neutral" };
  if (p.status === "not_running") return { text: t("cloud-servers.provider_not_running"), tone: "red" };
  if (p.problem) return { text: t("cloud-servers.provider_problem"), tone: "red" };
  if (p.status !== "ready" || p.servers === undefined) return { text: t("machines-cloud.state_unknown"), tone: "neutral" };
  return { text: t("cloud-servers.provider_ready"), tone: "green" };
}

export type KeepTone = "ink" | "orange";

/** How keeping it online goes, in the hub's words; nothing while it is off. */
export function keepLine(k: CloudKeep | undefined): { text: string; tone: KeepTone } | null {
  if (!k?.on) return null;
  const text = k.text?.trim() || t(k.phase === "stopped" ? "cloud-servers.keep_stopped" : k.phase === "watching" ? "cloud-servers.keep_watching" : "cloud-servers.keep_working");
  return { text, tone: k.phase === "stopped" && k.reason !== "shut_down" ? "orange" : "ink" };
}

export const KEEP_DEFAULTS = { hour: 3, day: 8 } as const;
export const KEEP_HOURS = [1, 2, 3, 6, 12] as const;
export const KEEP_DAYS = [1, 4, 8, 12, 24, 48] as const;

/** `choices` with the value in use, so a limit set elsewhere shows as it is. */
export function limitChoices(choices: readonly number[], now: number): number[] {
  return [...new Set([...choices, now])].sort((a, b) => a - b);
}
