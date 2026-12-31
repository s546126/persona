// The cloud panel at /cloud (docs/design/machine-cloud-ops.md "The panel"): every connected provider and all of their
// servers in one list. Each server's power, connection, computer health and the provider's notes on cost and credits
// are said side by side and never stand in for each other; what nobody said reads "Unknown". A row leads with the one
// thing that would help (link it, start it, reconnect it, connect its provider again) and keeps the rest in its menu,
// behind the same gates as the computer's page. Below the list, each provider with its state and the way to its
// settings and permissions. The rules are lib/cloud-servers.ts.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { formatDate, t } from "../../i18n";
import { api, credentialOwner, enc, isAbort, subscribeCredentialOwner } from "../../lib/api";
import {
  actionKey, actionLabel, actionRequest, bindMachineCloud, bindRequest, cloudFailure, consoleUrl, fetchCloudBindings, fetchCloudHosts, fetchCloudKeeps,
  fetchCloudProviderStates, gateOf, hasAction, outcomeText, placeLine, primaryAddress, reloadCloud, runCloudAction, runCloudServerAction, specLine,
  splitActions, unbindMachineCloud, type CloudFailure,
} from "../../lib/cloud-hosts";
import {
  connectionFact, costNotes, healthFact, linkable, moving, needsOwner, providerFact, providerRows, rowAction, serverRows,
  type CloudPanelData, type Fact, type ProviderRow, type ServerRow,
} from "../../lib/cloud-servers";
import { useScopedMachines } from "../../lib/current-assistant";
import type { CloudHostAction, CloudKeep } from "../../lib/extension-wire";
import { useMachineMetrics } from "../../lib/machine-metrics";
import { defaultManager, onDefaultManager, onManagerChoice, shownManager } from "../../lib/manager-choice";
import { href, navigate, onLinkClick } from "../../lib/router";
import { integrationHref } from "../../lib/settings-href";
import type { Machine } from "../../lib/types";
import { documentPage, visiblePoll } from "../../lib/visible-poll";
import { Button, cx, IconButton, Loading, Menu, Pill, Spinner, useMenu, type MenuItem } from "../../ui/atoms";
import { DisclosureButton } from "../../ui/Disclosure";
import { Empty } from "../../ui/Empty";
import { Icon } from "../../ui/icons";
import { MACHINES_HEADER_CLASS } from "../../views/machines-atoms";
import { ActionConfirm, FailureLine, StateChip, VendorBadge } from "../../views/machines/CloudParts";
import { KeepStatus, KeepSwitch } from "./KeepOnline";

/** How often how-it-goes is read again while the page is shown. The providers themselves are asked only on opening, on
 *  Refresh, after a press and while something is on its way. */
export const PANEL_POLL_MS = 20_000;
export const MOVING_POLL_MS = 6_000;
/** After the last press or change, how long a server on its way is followed. */
export const MOVING_LIMIT_MS = 15 * 60_000;

export interface CloudServersPageProps {
  onToggleSidebar: () => void;
}

const scopeNow = () => JSON.stringify([credentialOwner(), shownManager()]);
const onScope = (listener: () => void) => {
  const stops = [subscribeCredentialOwner(listener), onManagerChoice(listener), onDefaultManager(listener)];
  return () => stops.forEach((stop) => stop());
};
const ownerParam = () => (shownManager() !== defaultManager() ? shownManager() : undefined);
const openMarket = () => navigate(integrationHref({ kind: "catalog" }, ownerParam()));
const openExtension = (id: string) => navigate(integrationHref({ kind: "extension", id }, ownerParam()));

export function CloudServersPage({ onToggleSidebar }: CloudServersPageProps) {
  // another account or another assistant has other servers: nothing of the last one's may stay on screen
  const scope = useSyncExternalStore(onScope, scopeNow, scopeNow);
  return <Panel key={scope} scope={scope} onToggleSidebar={onToggleSidebar} />;
}

/** The four reads. `scope`: an answer that comes in after the account or the assistant changed is dropped. */
function usePanel(scope: string) {
  const [data, setData] = useState<CloudPanelData | null>(null);
  const [failure, setFailure] = useState<CloudFailure | null>(null);
  const [reading, setReading] = useState(false);
  const [rounds, setRounds] = useState(0);
  const ctl = useRef<AbortController | null>(null);
  const since = useRef(Date.now());

  const read = useCallback(async (hosts: "none" | "cached" | "fresh") => {
    // a light read never cuts off a full one that is still asking the providers
    if (hosts === "none" && ctl.current) return;
    ctl.current?.abort();
    const c = new AbortController();
    ctl.current = c;
    const current = () => ctl.current === c && !c.signal.aborted && scopeNow() === scope;
    if (hosts !== "none") setReading(true);
    try {
      const [known, bindings, keeps] = await Promise.all([fetchCloudProviderStates(c.signal), fetchCloudBindings(c.signal, true), fetchCloudKeeps(c.signal)]);
      if (!current()) return;
      // what the hub knows by itself is drawn before the providers answer
      setData((d) => ({ hosts: d?.hosts ?? null, known, bindings, keeps }));
      if (hosts !== "none" && known.some((p) => p.status === "ready")) {
        const listed = await fetchCloudHosts({ refresh: hosts === "fresh", signal: c.signal });
        if (!current()) return;
        setData((d) => d && { ...d, hosts: listed });
      } else if (hosts !== "none") setData((d) => d && { ...d, hosts: { hosts: [], problems: [] } });
      setFailure(null);
    } catch (e) {
      if (current() && !isAbort(e)) setFailure(cloudFailure(e));
    } finally {
      if (ctl.current === c) {
        ctl.current = null;
        setReading(false);
        setRounds((n) => n + 1);
      }
    }
  }, [scope]);

  useEffect(() => {
    void read("cached");
    return () => {
      ctl.current?.abort();
      ctl.current = null;
    };
  }, [read]);
  useEffect(() => {
    let first = true; // the opening read above covers the poll's own first one
    return visiblePoll(() => { if (first) first = false; else void read("none"); }, PANEL_POLL_MS, documentPage);
  }, [read]);
  // `rounds`: every read, a failed one too, schedules the next while something is on its way
  useEffect(() => {
    if (!data || !moving(data) || !documentPage.visible() || Date.now() - since.current > MOVING_LIMIT_MS) return;
    const timer = setTimeout(() => void read("fresh"), MOVING_POLL_MS);
    return () => clearTimeout(timer);
  }, [data, rounds, read]);

  const pressed = useCallback(() => {
    since.current = Date.now();
    void reloadCloud(); // the computers' list and pages share what changed
    void read("fresh");
  }, [read]);
  const kept = useCallback((k: CloudKeep) => setData((d) => d && { ...d, keeps: [...(d.keeps ?? []).filter((x) => x.machine_id !== k.machine_id), k] }), []);
  return { data, failure, reading, read, pressed, kept };
}

function Panel({ scope, onToggleSidebar }: { scope: string; onToggleSidebar: () => void }) {
  const machines = useScopedMachines();
  const { metrics } = useMachineMetrics();
  const { data, failure, reading, read, pressed, kept } = usePanel(scope);
  const rows = useMemo(() => (data ? serverRows(data, machines) : []), [data, machines]);
  const providers = useMemo(() => (data ? providerRows(data) : []), [data]);
  const free = useMemo(() => (data ? linkable(data, machines) : []), [machines, data]);
  const waiting = rows.filter(needsOwner).length;
  const nothing = !!data && providers.length === 0 && rows.length === 0;
  return (
    <div className="flex h-full flex-col" data-testid="cloud-panel">
      <header className={MACHINES_HEADER_CLASS}>
        <IconButton icon="sidebar" label={t("machines.sidebar")} onClick={onToggleSidebar} className="lg:hidden" />
        <h1 className="text-sm font-semibold text-ink">{t("cloud-servers.title")}</h1>
        <div className="flex-1" />
        {reading && data && <span role="status" aria-label={t("machines-cloud.refreshing")}><Spinner /></span>}
        <IconButton icon="retry" label={t("machines-cloud.refresh")} disabled={reading} onClick={() => void read("fresh")} />
        {!nothing && <Button icon="plus" onClick={openMarket} testId="cloud-add-provider">{t("cloud-servers.add_provider")}</Button>}
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="@container mx-auto max-w-6xl space-y-6 px-4 pt-4 pb-10 sm:px-8">
          <FailureLine failure={failure} />
          {!data && !failure && <Loading />}
          {nothing && (
            <Empty icon="cloud" title={t("cloud-servers.empty_title")} detail={t("cloud-servers.empty_body")}
              action={<Button tone="primary" onClick={openMarket} testId="cloud-add-provider">{t("cloud-servers.empty_action")}</Button>} />
          )}
          {data && !nothing && (
            <>
              <section>
                <div className="mb-2 flex flex-wrap items-baseline gap-x-3">
                  <h2 className="text-card-title font-medium text-ink">{t("cloud-servers.servers")}</h2>
                  <p className="text-label text-ink-3" data-testid="cloud-summary">
                    {data.hosts && t("cloud-servers.summary", { count: rows.length, running: rows.filter((r) => r.power === "running").length })}
                    {waiting > 0 && <span className="text-orange"> {t("cloud-servers.summary_waiting", { count: waiting })}</span>}
                  </p>
                </div>
                <div className="overflow-hidden rounded-card bg-surface shadow-card">
                  {rows.length > 0 && <Heads keeps={data.keeps !== null} />}
                  <ul className="divide-y divide-line" data-testid="cloud-servers">
                    {rows.map((r) => <Row key={r.key} row={r} free={free} health={healthFact(r, metrics)} canKeep={data.keeps !== null} onPressed={pressed} onKeep={kept} />)}
                  </ul>
                  {!data.hosts && !failure && <div className="px-4 py-3"><Loading label={t("cloud-servers.asking")} /></div>}
                  {data.hosts && rows.length === 0 && <p className="px-4 py-6 text-center text-meta text-ink-3" data-testid="cloud-servers-none">{t("cloud-servers.none")}</p>}
                  {data.hosts?.partial && <p className="border-t border-line px-4 py-2 text-label text-ink-3">{t("machines-cloud.partial")}</p>}
                </div>
              </section>
              <section>
                <h2 className="mb-2 text-card-title font-medium text-ink">{t("cloud-servers.providers")}</h2>
                <ul className="divide-y divide-line rounded-card bg-surface shadow-card" data-testid="cloud-providers">
                  {providers.map((p) => <Provider key={`${p.extension}/${p.id}`} p={p} />)}
                </ul>
              </section>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

// ── the list ──

const COLUMNS = "@4xl:grid @4xl:grid-cols-[minmax(0,2.2fr)_minmax(0,0.8fr)_minmax(0,0.8fr)_minmax(0,1fr)_minmax(0,1.8fr)_minmax(0,1.5fr)_auto] @4xl:gap-x-4";

/** The columns' names on a wide page; a narrow one says each beside its value. The last is as wide as a row's button. */
function Heads({ keeps }: { keeps: boolean }) {
  return (
    <div aria-hidden className={cx("hidden border-b border-line px-4 py-2 text-submeta text-ink-3", COLUMNS)}>
      <span>{t("cloud-servers.col_server")}</span>
      <span>{t("machines-cloud.power")}</span>
      <span>{t("cloud-servers.col_connection")}</span>
      <span>{t("cloud-servers.col_health")}</span>
      <span>{t("cloud-servers.col_cost")}</span>
      <span>{keeps && t("cloud-servers.keep")}</span>
      <span className="size-8" />
    </div>
  );
}

function Cell({ label, testId, children }: { label: string; testId: string; children: ReactNode }) {
  return (
    <div className="min-w-0" data-testid={testId}>
      <p className="mb-0.5 text-submeta text-ink-3 @4xl:sr-only">{label}</p>
      {children}
    </div>
  );
}

const PILL = { green: "green", orange: "orange", red: "red", neutral: undefined } as const;
const FactPill = ({ fact }: { fact: Fact }) => <Pill tone={PILL[fact.tone]} wrap>{fact.text}</Pill>;

const SHOWN_NOTES = 2;

function CostNotes({ notes }: { notes: readonly string[] }) {
  const [all, setAll] = useState(false);
  if (!notes.length) return <p className="text-label text-ink-3">{t("machines-cloud.state_unknown")}</p>;
  const shown = all ? notes : notes.slice(0, SHOWN_NOTES);
  return (
    <div className="text-label leading-relaxed text-ink-2">
      {shown.map((n) => <p key={n} className="break-words">{n}</p>)}
      {notes.length > SHOWN_NOTES && <DisclosureButton kind="all" count={notes.length} open={all} onToggle={() => setAll((v) => !v)} className="-ml-1.5" />}
    </div>
  );
}

type Outcome = { tone: "ok" | "info" | "error"; text?: string; failure?: CloudFailure; url?: string };

function Row({ row: r, free, health, canKeep, onPressed, onKeep }: {
  row: ServerRow;
  free: readonly Machine[];
  health: Fact;
  canKeep: boolean;
  onPressed: () => void;
  onKeep: (k: CloudKeep) => void;
}) {
  const [busy, setBusy] = useState("");
  const [asking, setAsking] = useState<{ action: CloudHostAction; reconnect: boolean } | null>(null);
  const [askFailure, setAskFailure] = useState<CloudFailure | null>(null);
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const menu = useMenu();
  const pick = useMenu();
  const live = useRef(true);
  const busyRef = useRef(false);
  useLayoutEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const host = r.host;
  const instance = host?.instance;
  const notes = useMemo(() => costNotes(instance), [instance]);

  /** One write at a time; a failure is said in the row unless `failed` takes it. */
  const run = async (key: string, work: () => Promise<Outcome | null>, failed: (f: CloudFailure) => void = (f) => setOutcome({ tone: "error", failure: f })) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusy(key);
    setOutcome(null);
    try {
      const said = await work();
      if (!live.current) return;
      setOutcome(said);
      onPressed();
    } catch (e) {
      if (live.current) failed(cloudFailure(e));
    } finally {
      busyRef.current = false;
      if (live.current) setBusy("");
    }
  };

  const act = (a: CloudHostAction, reconnect: boolean, dialog: boolean) => {
    if (!host || !instance) return;
    const request = actionRequest(a, instance.id, { reconnect });
    void run(actionKey(a), async () => {
      const out = r.mid
        ? await runCloudAction(r.mid, request)
        : await runCloudServerAction({ extension: host.extension, provider: host.provider, account: instance.account, instance: instance.id, request });
      if (live.current) setAsking(null);
      const url = a.action === "console" ? consoleUrl(out, instance) : "";
      if (url) window.open(url, "_blank", "noopener,noreferrer");
      return { tone: out.status === "accepted" ? "info" : "ok", text: outcomeText(a, out), url };
    }, dialog ? setAskFailure : undefined);
  };
  const press = (a: CloudHostAction, reconnect = false) => {
    if (a.action === "console" && !hasAction(host, "console")) {
      const url = consoleUrl(undefined, instance);
      if (url) window.open(url, "_blank", "noopener,noreferrer");
      return;
    }
    if (gateOf(a) === "read") return act(a, reconnect, false);
    setAskFailure(null);
    setAsking({ action: a, reconnect });
  };
  const link = (mid: string) => void run("link", async () => {
    await bindMachineCloud(mid, bindRequest(host!));
    return null;
  });
  const reconnect = () => void run("reconnect", async () => {
    await api(`/machines/${enc(r.mid!)}/reconnect`, { method: "POST" });
    return { tone: "info", text: t("machines.reconnecting") };
  });

  const lead = rowAction(r);
  const split = host ? splitActions(host) : { row: [], menu: [] };
  // snapshots are a computer's own list: its page has them
  const offered = [...split.row, ...split.menu.filter((a) => a.action !== "snapshot_list")];
  const items: MenuItem[] = [
    ...offered.map((a) => ({
      key: actionKey(a),
      label: actionLabel(a),
      icon: a.action === "console" ? ("external" as const) : undefined,
      danger: gateOf(a) === "destructive",
      disabled: !!busy,
      onSelect: () => press(a),
    })),
    ...(r.mid && r.machine ? [{ key: "computer", label: t("cloud-servers.open_computer"), icon: "machine" as const, divider: offered.length > 0, onSelect: () => navigate({ name: "machine", mid: r.mid! }) }] : []),
    { key: "provider", label: t("cloud-servers.provider_settings"), icon: "extension" as const, divider: !(r.mid && r.machine) && offered.length > 0, onSelect: () => (r.problem?.code === "not_installed" ? openMarket() : openExtension(r.extension)) },
    ...(r.mid ? [{
      key: "unlink", label: t("machines-cloud.unlink"), icon: "x" as const, divider: true, disabled: !!busy, confirm: t("machines-cloud.unlink_confirm"),
      onSelect: () => run("unlink", async () => { await unbindMachineCloud(r.mid!); return null; }),
    }] : []),
  ];
  const facts = instance ? [instance.account, placeLine(instance), specLine(instance.spec) || instance.spec?.size, primaryAddress(instance)].filter(Boolean) : [];
  const start = offered.find((a) => a.action === "start");
  const leadButton =
    lead === "connect_again" ? <Button tone="primary" size="sm" onClick={openMarket} testId="cloud-connect-again">{t("cloud-servers.connect_again")}</Button>
    : lead === "provider_settings" ? <Button size="sm" onClick={() => openExtension(r.extension)} testId="cloud-provider-settings">{t("cloud-servers.provider_settings")}</Button>
    : lead === "link" ? <Button size="sm" icon="link" busy={busy === "link"} disabled={!!busy} onClick={pick.open} aria-label={t("machines-cloud.link_to_label", { instance: r.serverName })} testId="cloud-link-to">{t("machines-cloud.link_to")}</Button>
    : lead === "start" && start ? <Button size="sm" icon="power" busy={busy === "start"} disabled={!!busy} onClick={() => press(start, true)} testId="cloud-start">{t("machines-cloud.start_reconnect")}</Button>
    : lead === "reconnect" ? <Button size="sm" icon="retry" busy={busy === "reconnect"} disabled={!!busy} onClick={reconnect} testId="cloud-reconnect">{t("machines.reconnect")}</Button>
    : null;
  const problem = r.problem && (r.problem.error?.trim() || t(PROBLEM_WORDS[r.problem.code] ?? "cloud-servers.problem_other", { provider: r.providerName }));

  return (
    <li className="px-4 py-3" data-cloud-server={r.key} data-needs-owner={needsOwner(r) || undefined}>
      <div className={cx("grid grid-cols-2 items-start gap-x-4 gap-y-2.5", COLUMNS)}>
        <div className="col-span-2 flex min-w-0 items-start gap-2 @4xl:col-span-1">
          <div className="min-w-0 flex-1">
            <p className="flex min-w-0 items-center gap-2">
              {r.mid && r.machine
                ? <a href={href({ name: "machine", mid: r.mid })} onClick={(e) => onLinkClick(e, { name: "machine", mid: r.mid! })} className="truncate rounded-control text-meta font-medium text-ink hover:underline">{r.name}</a>
                : <span className="truncate text-meta font-medium text-ink">{r.name}</span>}
              <VendorBadge vendor={r.providerName} className="shrink-0" />
            </p>
            <p className="mt-0.5 break-words text-submeta text-ink-3">{[r.name !== r.serverName && r.serverName, ...facts].filter(Boolean).join(" · ")}</p>
          </div>
          <span className="@4xl:hidden"><IconButton icon="more" label={t("cloud-servers.more_for", { server: r.name })} onClick={menu.open} /></span>
        </div>
        <Cell label={t("machines-cloud.power")} testId="cell-power">
          <StateChip state={r.power} />
          {instance?.observed_at && !Number.isNaN(Date.parse(instance.observed_at)) && <p className="mt-0.5 text-submeta text-ink-3">{t("machines-cloud.read_at", { time: formatDate(instance.observed_at, { hour: "2-digit", minute: "2-digit" }) })}</p>}
        </Cell>
        <Cell label={t("cloud-servers.col_connection")} testId="cell-connection"><FactPill fact={connectionFact(r)} /></Cell>
        <Cell label={t("cloud-servers.col_health")} testId="cell-health"><FactPill fact={health} /></Cell>
        <Cell label={t("cloud-servers.col_cost")} testId="cell-cost"><CostNotes notes={notes} /></Cell>
        {canKeep ? (
          <Cell label={t("cloud-servers.keep")} testId="cell-keep">
            {r.mid && r.problem?.code !== "not_installed"
              ? <KeepSwitch mid={r.mid} machine={r.name} provider={r.providerName} keep={r.keep} notes={notes} onChange={onKeep} />
              : <p className="text-label text-ink-3">{t(r.mid ? "cloud-servers.keep_not_now" : "cloud-servers.keep_link_first")}</p>}
          </Cell>
        ) : <span className="hidden @4xl:block" />}
        <span className="hidden @4xl:block"><IconButton icon="more" label={t("cloud-servers.more_for", { server: r.name })} onClick={menu.open} /></span>
      </div>
      {(leadButton || problem || r.keep?.on || outcome) && (
        <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2" data-testid="cloud-row-note">
          <div className="min-w-0 flex-1 basis-56 space-y-0.5">
            {problem && <p className="flex items-start gap-1.5 text-label text-orange" data-cloud-problem={r.problem!.code}><Icon name="warning" size={13} className="mt-0.5 shrink-0" /><span className="min-w-0 break-words">{problem}</span></p>}
            {r.problem?.code !== "not_installed" && <KeepStatus keep={r.keep} />}
            {outcome?.failure && <FailureLine failure={outcome.failure} />}
            {outcome?.text && <p role="status" className={cx("break-words text-label", outcome.tone === "ok" ? "text-green" : "text-ink-2")} data-testid="cloud-outcome">
              {outcome.text}
              {outcome.url && <> <a href={outcome.url} target="_blank" rel="noopener noreferrer" className="text-accent-ink hover:underline">{t("machines-cloud.open_console_again")}</a></>}
            </p>}
          </div>
          {leadButton}
        </div>
      )}
      {menu.anchor && <Menu items={items} anchor={menu.anchor} onClose={menu.close} align="right" width={232} />}
      {pick.anchor && (
        <Menu anchor={pick.anchor} onClose={pick.close} align="right" width={232} header={t("machines-cloud.choose_computer")}
          items={free.length
            ? free.map((m) => ({ key: m.id, label: m.name || m.id, icon: "machine" as const, onSelect: () => link(m.id) }))
            : [{ key: "none", label: t("machines-cloud.no_free_computer"), disabled: true, onSelect: () => {} }]} />
      )}
      {asking && instance && (
        <ActionConfirm action={asking.action} machine={r.mid ? r.name : undefined} instance={instance} busy={busy === actionKey(asking.action)} failure={askFailure}
          onCancel={() => setAsking(null)} onConfirm={() => act(asking.action, asking.reconnect, true)} />
      )}
    </li>
  );
}

const PROBLEM_WORDS: Record<string, string> = {
  not_installed: "cloud-servers.problem_not_installed",
  provider_off: "cloud-servers.problem_off",
  not_running: "cloud-servers.problem_not_running",
  not_found: "cloud-servers.problem_not_found",
};

// ── the providers ──

function Provider({ p }: { p: ProviderRow }) {
  const gone = p.status === "not_installed";
  const counts = [
    p.servers !== undefined && t("cloud-servers.provider_servers", { count: p.servers }),
    !!p.computers && t("cloud-servers.provider_computers", { count: p.computers }),
  ].filter(Boolean).join(" · ");
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3" data-cloud-provider={`${p.extension}/${p.id}`} data-status={p.status}>
      <div className="min-w-0 flex-1 basis-56">
        <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="truncate text-meta font-medium text-ink">{p.name}</span>
          <FactPill fact={providerFact(p)} />
        </p>
        <p className="mt-0.5 break-words text-label text-ink-3">{gone ? t("cloud-servers.provider_gone_body") : p.problem?.error || counts}</p>
      </div>
      {gone
        ? <Button size="sm" onClick={openMarket} testId="cloud-connect-again">{t("cloud-servers.connect_again")}</Button>
        : <Button size="sm" onClick={() => openExtension(p.extension)} testId="cloud-provider-settings">{t("cloud-servers.provider_settings")}</Button>}
    </li>
  );
}
