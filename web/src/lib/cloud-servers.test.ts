// @vitest-environment node
import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { connectionFact, costNotes, healthFact, keepLine, limitChoices, linkable, moving, needsOwner, providerFact, providerRows, rowAction, serverRows, type CloudPanelData } from "./cloud-servers";
import { cloudAccountID, cloudInstanceID, cloudMachineID, cloudProviderID, type CloudBinding, type CloudHost, type CloudInstanceState, type CloudKeep, type CloudProviderState } from "./extension-wire";
import type { Machine, MachineMetrics } from "./types";

const provider = (id: string, status: CloudProviderState["status"] = "ready"): CloudProviderState => ({ extension: `cloud-${id}`, id: cloudProviderID(id), name: id.toUpperCase(), vendor: id, status });
const host = (id: string, state: CloudInstanceState, p = "one"): CloudHost => ({
  extension: `cloud-${p}`, provider: cloudProviderID(p), provider_name: p.toUpperCase(), vendor: p,
  instance: { account: cloudAccountID("team"), id: cloudInstanceID(id), display_name: `box ${id}`, state }, actions: [{ action: "start", safety: "confirm" }],
});
const bind = (mid: string, id: string, p = "one"): CloudBinding => ({ machine_id: cloudMachineID(mid), extension: `cloud-${p}`, provider: cloudProviderID(p), account: cloudAccountID("team"), instance: cloudInstanceID(id), bound_at: "2026-12-01T00:00:00Z", provider_name: p.toUpperCase(), state: "running" });
const keep = (mid: string, k: Partial<CloudKeep> = {}): CloudKeep => ({ machine_id: cloudMachineID(mid), on: true, per_hour: 3, per_day: 8, phase: "watching", tries_hour: 0, tries_day: 0, ...k });
const machine = (id: string, online: boolean): Machine => ({ id, name: `Computer ${id}`, online });
const data = (d: Partial<CloudPanelData>): CloudPanelData => ({ hosts: { hosts: [], problems: [] }, known: [provider("one")], bindings: [], keeps: [], ...d });

describe("serverRows", () => {
  it("has one row per server, named after its computer when one is linked", () => {
    const rows = serverRows(data({ hosts: { hosts: [host("a", "running"), host("b", "stopped")], problems: [] }, bindings: [bind("m1", "a")] }), [machine("m1", true)]);
    expect(rows.map((r) => [r.name, r.serverName, r.mid, r.power])).toEqual([["Computer m1", "box a", "m1", "running"], ["box b", "box b", undefined, "stopped"]]);
  });

  it("never shows a state it once had for a server nobody can ask about", () => {
    const cases: [Partial<CloudPanelData>, string | undefined][] = [
      [{ known: [provider("one", "not_installed")] }, "not_installed"],
      [{ known: [provider("one", "off")] }, "provider_off"],
      [{ known: [provider("one", "not_running")] }, "not_running"],
      [{ hosts: { hosts: [], problems: [{ extension: "cloud-one", provider: cloudProviderID("one"), provider_name: "ONE", code: "not_signed_in", error: "sign in" }] } }, "not_signed_in"],
      [{}, "not_found"],
      [{ hosts: { hosts: [], problems: [], partial: true } }, undefined], // a partial answer proves nothing
      [{ hosts: null }, undefined],
    ];
    for (const [d, code] of cases) {
      const [row] = serverRows(data({ bindings: [bind("m1", "a")], ...d }), [machine("m1", false)]);
      expect([row?.power, row?.problem?.code]).toEqual([undefined, code]);
    }
  });

  it("puts what needs the owner first, then computers that are away", () => {
    const rows = serverRows(data({
      hosts: { hosts: [host("free", "stopped"), host("fine", "running"), host("away", "stopped"), host("gave-up", "stopped")], problems: [] },
      bindings: [bind("fine", "fine"), bind("away", "away"), bind("gave-up", "gave-up")],
      keeps: [keep("gave-up", { phase: "stopped", reason: "limit" })],
    }), [machine("fine", true), machine("away", false), machine("gave-up", false)]);
    expect(rows.map((r) => r.host?.instance.id)).toEqual(["gave-up", "away", "fine", "free"]);
    expect(rows.filter(needsOwner)).toHaveLength(1);
  });

  it("does not call a server the owner shut down in Persona a problem", () => {
    const [row] = serverRows(data({ hosts: { hosts: [host("a", "stopped")], problems: [] }, bindings: [bind("m1", "a")], keeps: [keep("m1", { phase: "stopped", reason: "shut_down" })] }), [machine("m1", false)]);
    expect(needsOwner(row!)).toBe(false);
  });
});

describe("linkable", () => {
  it("offers a computer again once its provider's extension is gone, and never one that is linked", () => {
    const d = data({ known: [provider("one"), provider("old", "not_installed")], bindings: [bind("m1", "a"), bind("m2", "b", "old")] });
    expect(linkable(d, [machine("m1", true), machine("m2", false), machine("m3", true)]).map((m) => m.id)).toEqual(["m2", "m3"]);
  });
});

describe("the facts of a row", () => {
  const row = (online: boolean | null, state: CloudInstanceState = "running") =>
    serverRows(data({ hosts: { hosts: [host("a", state)], problems: [] }, bindings: online === null ? [] : [bind("m1", "a")] }), online === null ? [] : [machine("m1", online)])[0]!;
  const metrics = (mem: number) => [{ machine_id: "m1", online: true, latest: { mem_used: mem, mem_total: 100 } } as unknown as MachineMetrics];

  it("keeps a running server apart from a connected computer", () => {
    expect(connectionFact(row(false)).text).toBe(t("machines.offline"));
    expect(connectionFact(row(null)).text).toBe(t("cloud-servers.not_linked"));
  });

  it("calls a computer good only when it is online and was measured", () => {
    const unknown = t("machines-cloud.state_unknown");
    expect(healthFact(row(null), metrics(10)).text).toBe(unknown);
    expect(healthFact(row(false), metrics(10)).text).toBe(unknown);
    expect(healthFact(row(true), null).text).toBe(unknown);
    expect(healthFact(row(true), metrics(10))).toEqual({ text: t("cloud-servers.health_ok"), tone: "green" });
    expect(healthFact(row(true), metrics(95)).tone).toBe("red");
  });

  it("passes on the provider's notes and invents none", () => {
    expect(costNotes(undefined)).toEqual([]);
    expect(costNotes({ state_detail: "Balance reported: 11.5 · storage 6 GB", lifecycle: { spot: true } })).toEqual(["Balance reported: 11.5", "storage 6 GB", t("machines-cloud.note_spot")]);
  });

  it("leads with the one thing that helps", () => {
    expect(rowAction(row(null))).toBe("link");
    expect(rowAction(row(true))).toBe("none");
    expect(rowAction(row(false, "running"))).toBe("reconnect");
    expect(rowAction(row(false, "preempted"))).toBe("start");
    expect(rowAction(row(false, "unknown"))).toBe("none");
    expect(rowAction({ ...row(false, "stopped"), keep: keep("m1", { phase: "acting" }) })).toBe("none");
    expect(rowAction({ ...row(false), problem: { code: "not_installed" } })).toBe("connect_again");
  });
});

describe("providers and keeping online", () => {
  it("counts servers only for a provider that answered", () => {
    const problem = { extension: "cloud-two", provider: cloudProviderID("two"), provider_name: "TWO", code: "deadline", error: "late" };
    const rows = providerRows(data({ known: [provider("one"), provider("two"), provider("three", "off")], hosts: { hosts: [host("a", "running")], problems: [problem] } }));
    expect(rows.map((p) => [p.servers, providerFact(p).tone])).toEqual([[1, "green"], [undefined, "red"], [undefined, "neutral"]]);
    expect(providerFact(providerRows(data({ hosts: null }))[0]!).text).toBe(t("machines-cloud.state_unknown"));
  });

  it("says nothing while it is off and marks only a stop the owner didn't ask for", () => {
    expect(keepLine(undefined)).toBeNull();
    expect(keepLine(keep("m1", { on: false }))).toBeNull();
    expect(keepLine(keep("m1", { phase: "stopped", reason: "limit", text: "Used up." }))).toEqual({ text: "Used up.", tone: "orange" });
    expect(keepLine(keep("m1", { phase: "stopped", reason: "shut_down" }))?.tone).toBe("ink");
  });

  it("offers a limit set elsewhere as it is, and follows what is on its way", () => {
    expect(limitChoices([1, 3, 6], 5)).toEqual([1, 3, 5, 6]);
    expect(moving(data({ hosts: { hosts: [host("a", "starting")], problems: [] } }))).toBe(true);
    expect(moving(data({ keeps: [keep("m1", { phase: "acting" })] }))).toBe(true);
    expect(moving(data({ keeps: [keep("m1", { phase: "waiting" })] }))).toBe(false);
  });
});
