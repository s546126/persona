// Keeping a rented computer online (docs/design/machine-cloud-ops.md "Keep online"): the switch, how it goes in the
// hub's words, and the question it asks before it is turned on. That one yes covers starts that may cost money, so the
// dialog says what the provider says of the price and how often Persona may try. Shared by the panel's rows and the
// computer's own page.
import { useCallback, useEffect, useRef, useState } from "react";
import { formatDate, t } from "../../i18n";
import { cloudFailure, fetchCloudKeeps, setCloudKeep, type CloudFailure } from "../../lib/cloud-hosts";
import { KEEP_DAYS, KEEP_DEFAULTS, KEEP_HOURS, keepLine, limitChoices } from "../../lib/cloud-servers";
import type { CloudKeep } from "../../lib/extension-wire";
import { documentPage, visiblePoll } from "../../lib/visible-poll";
import { Button, cx, Dialog, Switch } from "../../ui/atoms";
import { FailureLine } from "../../views/machines/CloudParts";
import { SettingsSelect } from "../../views/settings/SettingsSelect";

export const KEEP_POLL_MS = 15_000;

/** The switch alone, for a row that says the rest elsewhere (KeepStatus). */
export function KeepSwitch({ mid, machine, provider, keep, notes, onChange }: {
  mid: string;
  machine: string;
  provider: string;
  keep: CloudKeep | undefined;
  /** What the provider says of price and credits. */
  notes: readonly string[];
  onChange: (keep: CloudKeep) => void;
}) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<CloudFailure | null>(null);
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const on = !!keep?.on;
  const save = async (next: { on: boolean; hour?: number; day?: number }) => {
    if (busy) return;
    setBusy(true);
    setFailure(null);
    try {
      const saved = await setCloudKeep(mid, next.on ? { on: true, confirm: true, per_hour: next.hour, per_day: next.day } : { on: false });
      if (!live.current) return;
      setAsking(false);
      onChange(saved);
    } catch (e) {
      if (live.current) setFailure(cloudFailure(e));
    } finally {
      if (live.current) setBusy(false);
    }
  };
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-2">
        <Switch
          on={on}
          disabled={busy}
          label={t("cloud-servers.keep_label", { machine })}
          testId="cloud-keep-switch"
          onChange={(next) => {
            setFailure(null);
            if (next) setAsking(true);
            else void save({ on: false });
          }}
        />
        {on && (
          <Button tone="quiet" size="sm" disabled={busy} testId="cloud-keep-limits" aria-label={t("cloud-servers.keep_limits_label", { machine })} onClick={() => { setFailure(null); setAsking(true); }}>
            {t("cloud-servers.keep_limits_short", { hour: keep.per_hour, day: keep.per_day })}
          </Button>
        )}
      </div>
      {!asking && <FailureLine failure={failure} className="mt-1" />}
      {asking && (
        <KeepDialog
          machine={machine}
          provider={provider}
          keep={keep}
          notes={notes}
          busy={busy}
          failure={failure}
          onCancel={() => setAsking(false)}
          onSave={(hour, day) => void save({ on: true, hour, day })}
        />
      )}
    </div>
  );
}

function KeepDialog({ machine, provider, keep, notes, busy, failure, onCancel, onSave }: {
  machine: string;
  provider: string;
  keep: CloudKeep | undefined;
  notes: readonly string[];
  busy: boolean;
  failure: CloudFailure | null;
  onCancel: () => void;
  onSave: (hour: number, day: number) => void;
}) {
  const [hour, setHour] = useState(keep?.per_hour || KEEP_DEFAULTS.hour);
  const [day, setDay] = useState(keep?.per_day || KEEP_DEFAULTS.day);
  const options = (choices: readonly number[], now: number) => limitChoices(choices, now).map((n) => ({ value: String(n), label: t("cloud-servers.keep_times", { count: n }) }));
  const pickHour = (n: number) => {
    setHour(n);
    setDay((d) => Math.max(d, n));
  };
  const pickDay = (n: number) => {
    setDay(n);
    setHour((h) => Math.min(h, n));
  };
  return (
    <Dialog
      open
      onClose={() => !busy && onCancel()}
      title={t("cloud-servers.keep_title", { machine })}
      footer={
        <>
          <Button tone="quiet" disabled={busy} onClick={onCancel}>{t("common.cancel")}</Button>
          <Button tone="primary" busy={busy} onClick={() => onSave(hour, day)} testId="cloud-keep-confirm">{t(keep?.on ? "common.save" : "cloud-servers.keep_confirm")}</Button>
        </>
      }
    >
      <div data-testid="cloud-keep-dialog">
        <p className="text-meta leading-relaxed text-ink-2">{t("cloud-servers.keep_body", { machine })}</p>
        <div className="mt-3 rounded-control bg-field px-3 py-2 text-label leading-relaxed" data-testid="cloud-keep-cost">
          <p className="font-medium text-ink">{t("cloud-servers.keep_cost", { provider })}</p>
          {notes.length > 0
            ? notes.map((n) => <p key={n} className="break-words text-ink-2">{n}</p>)
            : <p className="text-ink-3">{t("cloud-servers.keep_cost_unknown", { provider })}</p>}
        </div>
        <div className="mt-3 flex flex-wrap gap-x-6 gap-y-2">
          <Limit label={t("cloud-servers.keep_per_hour")} value={hour} options={options(KEEP_HOURS, hour)} onChange={pickHour} testId="cloud-keep-hour" />
          <Limit label={t("cloud-servers.keep_per_day")} value={day} options={options(KEEP_DAYS, day)} onChange={pickDay} testId="cloud-keep-day" />
        </div>
        <p className="mt-3 text-label leading-relaxed text-ink-3">{t("cloud-servers.keep_never")}</p>
        <FailureLine failure={failure} className="mt-2" />
      </div>
    </Dialog>
  );
}

function Limit({ label, value, options, onChange, testId }: { label: string; value: number; options: { value: string; label: string }[]; onChange: (n: number) => void; testId: string }) {
  return (
    <div className="min-w-0">
      <p className="mb-1 text-label text-ink-3">{label}</p>
      <SettingsSelect value={String(value)} options={options} ariaLabel={label} align="left" onChange={(v) => onChange(Number(v))} testId={testId} />
    </div>
  );
}

/** "14:30", the time of the next try; "" when there is none. */
function clock(iso: string | undefined): string {
  return iso && !Number.isNaN(Date.parse(iso)) ? formatDate(iso, { hour: "2-digit", minute: "2-digit" }) : "";
}

/** How keeping it online goes, and when Persona tries next. */
export function KeepStatus({ keep, className }: { keep: CloudKeep | undefined; className?: string }) {
  const line = keepLine(keep);
  if (!line || !keep) return null;
  const next = keep.phase === "waiting" || keep.phase === "paused" ? clock(keep.next_at) : "";
  return (
    <p className={cx("break-words text-label", line.tone === "orange" ? "text-orange" : "text-ink-2", className)} data-testid="cloud-keep-line" data-phase={keep.phase} data-reason={keep.reason}>
      {line.text}
      {next && <span className="text-ink-3"> {t("cloud-servers.keep_next", { time: next })}</span>}
    </p>
  );
}

/** The computer page's block: it reads how it goes by itself, and draws nothing on a hub that can't keep one online. */
export function ComputerKeepOnline({ mid, machine, provider, notes }: { mid: string; machine: string; provider: string; notes: readonly string[] }) {
  const [keeps, setKeeps] = useState<readonly CloudKeep[] | null>(null);
  const ctl = useRef<AbortController | null>(null);
  const read = useCallback(() => {
    ctl.current?.abort();
    const c = new AbortController();
    ctl.current = c;
    fetchCloudKeeps(c.signal).then(
      (next) => { if (!c.signal.aborted) setKeeps(next); },
      () => {}, // the last read stays; the next one is a moment away
    );
  }, []);
  useEffect(() => {
    const stop = visiblePoll(read, KEEP_POLL_MS, documentPage);
    return () => {
      stop();
      ctl.current?.abort();
    };
  }, [read]);
  if (keeps === null) return null;
  const keep = keeps.find((k) => k.machine_id === mid);
  return (
    <div className="rounded-control bg-field px-3 py-2.5" data-testid="cloud-keep">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <p className="min-w-0 flex-1 text-meta font-medium text-ink">{t("cloud-servers.keep")}</p>
        <KeepSwitch mid={mid} machine={machine} provider={provider} keep={keep} notes={notes} onChange={(k) => {
          ctl.current?.abort();
          setKeeps((all) => [...(all ?? []).filter((x) => x.machine_id !== k.machine_id), k]);
        }} />
      </div>
      {keep?.on ? <KeepStatus keep={keep} className="mt-1" /> : <p className="mt-1 text-label text-ink-3">{t("cloud-servers.keep_off_line")}</p>}
    </div>
  );
}
