// @vitest-environment jsdom
// The cloud panel against a fake hub: four facts that never stand in for each other, one leading button per row, the
// same gates as the computer's page, and an uninstalled provider that nothing is asked of.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { resetCloudStore } from "../../lib/cloud-hosts";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  HTMLElement.prototype.scrollTo ??= () => {};
  HTMLElement.prototype.scrollIntoView ??= () => {};
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

const fake = vi.hoisted(() => ({ machines: [] as unknown[] }));
vi.mock("../../lib/current-assistant", async (importOriginal) => ({ ...(await importOriginal<object>()), useScopedMachines: () => fake.machines }));

const { CloudServersPage } = await import("./CloudServersPage");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Call = { method: string; path: string; body?: unknown };
let calls: Call[] = [];
let routes: Record<string, (body: unknown) => Response> = {};
const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
const POINT = "/api/v1/extensions/-/cloud";
const ONE = { extension: "cloud-one", id: "one", name: "One Cloud", vendor: "one" };
const at = { extension: "cloud-one", provider: "one", account: "team" };
const server = (id: string, state: string, mid?: string) => ({
  extension: "cloud-one", provider: "one", provider_name: "One Cloud", vendor: "one", ...(mid ? { machine_id: mid } : {}),
  instance: { account: "team", id, display_name: `box ${id}`, state },
  actions: state === "running" ? [{ action: "stop", safety: "confirm" }, { action: "force_stop", safety: "destructive" }] : [{ action: "start", safety: "confirm" }],
});
const link = (mid: string, id: string, provider = {}) => ({ ...at, machine_id: mid, instance: id, bound_at: "2026-12-01T00:00:00Z", provider_name: "One Cloud", state: "running", ...provider });
const kept = (mid: string, over = {}) => ({ machine_id: mid, on: true, per_hour: 3, per_day: 8, phase: "watching", tries_hour: 0, tries_day: 0, text: "Kept.", ...over });

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 10; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};
const $ = (sel: string) => document.body.querySelector<HTMLElement>(sel);
const row = (id: string) => $(`[data-cloud-server="cloud-one/one/team/${id}"]`)!;
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => { (el as HTMLElement).click(); });
  await flush();
};
const open = async () => {
  act(() => root.render(<CloudServersPage onToggleSidebar={() => {}} />));
  await flush();
};
const writes = () => calls.filter((c) => c.method !== "GET");

beforeEach(() => {
  calls = [];
  resetCloudStore();
  fake.machines = [{ id: "m1", name: "Build", online: false }, { id: "m2", name: "Spare", online: true }];
  routes = {
    [`GET ${POINT}`]: () => json({ providers: [ONE], known: [{ ...ONE, status: "ready" }] }),
    [`GET ${POINT}/bindings`]: () => json({ bindings: [link("m1", "a")] }),
    [`GET ${POINT}/instances`]: () => json({ hosts: [server("a", "stopped", "m1"), server("b", "running")], problems: [] }),
    [`GET ${POINT}/keep`]: () => json({ keeps: [] }),
  };
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://x");
    const method = init?.method ?? "GET";
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, path: url.pathname, body });
    const answer = routes[`${method} ${url.pathname}`];
    return Promise.resolve(answer ? answer(body) : url.pathname === "/api/v1/metrics" ? json({ machines: [] }) : json({ error: "not found" }, 404));
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("the cloud panel", () => {
  it("says power, connection, health and cost side by side, and unknown where nobody said", async () => {
    await open();
    const cells = [...row("a").querySelectorAll<HTMLElement>("[data-testid^=cell-]")].map((c) => c.lastElementChild?.textContent);
    expect(cells.slice(0, 4)).toEqual([t("machines-cloud.state_stopped"), t("machines.offline"), t("machines-cloud.state_unknown"), t("machines-cloud.state_unknown")]);
    expect(row("b").querySelector("[data-testid=cell-connection]")?.textContent).toContain(t("cloud-servers.not_linked"));
  });

  it("asks before it starts a server, and starts nothing on Cancel", async () => {
    await open();
    await click(row("a").querySelector("[data-testid=cloud-start]"));
    expect(writes()).toEqual([]);
    routes["POST /api/v1/machines/m1/cloud/actions"] = () => json({ status: "accepted" }, 202);
    await click($("[data-testid=cloud-confirm]"));
    expect(writes()).toEqual([{ method: "POST", path: "/api/v1/machines/m1/cloud/actions", body: { action: "start", confirm: true, reconnect: true } }]);
  });

  it("acts on a server no computer is linked to, with its id sent back for a destructive action", async () => {
    await open();
    routes[`POST ${POINT}/actions`] = () => json({ status: "accepted" }, 202);
    await click(row("b").querySelector(`[aria-label="${t("cloud-servers.more_for", { server: "box b" })}"]`));
    await click([...document.querySelectorAll('[role="menuitem"]')].find((i) => i.textContent?.includes(t("machines-cloud.action_force_stop"))));
    expect($("[data-testid=cloud-ack]")?.textContent).toBe("b");
    await click($("[data-testid=cloud-confirm]"));
    expect(writes()[0]?.body).toEqual({ ...at, instance: "b", request: { action: "force_stop", confirm: true, acknowledge: "b" } });
  });

  it("turns keeping online on only after its question, with the limits chosen", async () => {
    await open();
    await click(row("a").querySelector("[data-testid=cloud-keep-switch]"));
    expect(writes()).toEqual([]);
    expect($("[data-testid=cloud-keep-cost]")?.textContent).toContain(t("cloud-servers.keep_cost_unknown", { provider: "One Cloud" }));
    routes["PUT /api/v1/machines/m1/cloud/keep"] = () => json(kept("m1"));
    await click($("[data-testid=cloud-keep-confirm]"));
    expect(writes()).toEqual([{ method: "PUT", path: "/api/v1/machines/m1/cloud/keep", body: { on: true, confirm: true, per_hour: 3, per_day: 8 } }]);
    expect($("[data-testid=cloud-keep-dialog]")).toBeNull();
    expect(row("a").querySelector("[data-testid=cloud-keep-line]")?.textContent).toBe("Kept.");
    routes["PUT /api/v1/machines/m1/cloud/keep"] = () => json(kept("m1", { on: false }));
    await click(row("a").querySelector("[data-testid=cloud-keep-switch]"));
    expect(writes()[1]?.body).toEqual({ on: false });
  });

  it("offers only connecting again and unlinking for a server whose extension is gone", async () => {
    routes[`GET ${POINT}`] = () => json({ providers: [], known: [{ ...ONE, status: "not_installed", computers: 1 }] });
    await open();
    expect(calls.some((c) => c.path.endsWith("/instances")), "no program to ask").toBe(false);
    expect(row("a").dataset.needsOwner).toBe("true");
    expect(row("a").querySelector("[data-testid=cloud-connect-again]")?.textContent).toBe(t("cloud-servers.connect_again"));
    expect(row("a").querySelector("[data-testid=cloud-start], [data-testid=cloud-keep-switch]")).toBeNull();
    expect(row("a").querySelector("[data-testid=cell-power]")?.textContent).toContain(t("machines-cloud.state_unknown"));
  });

  it("leaves the switch out on a hub that can't keep a computer online", async () => {
    routes[`GET ${POINT}`] = () => json({ providers: [ONE] });
    delete routes[`GET ${POINT}/keep`];
    await open();
    expect(document.querySelectorAll("[data-cloud-server]")).toHaveLength(2);
    expect($("[data-testid=cloud-keep-switch]")).toBeNull();
    expect($("[data-cloud-provider]")?.dataset.status).toBe("ready");
  });

  it("keeps the list when a refresh fails, and says why", async () => {
    await open();
    routes[`GET ${POINT}/instances`] = () => json({ error: "The provider is slow.", code: "deadline" }, 504);
    await click($(`[aria-label="${t("machines-cloud.refresh")}"]`));
    expect(document.querySelectorAll("[data-cloud-server]")).toHaveLength(2);
    expect($("[role=alert]")?.textContent).toContain("The provider is slow.");
  });

  it("points to the extensions when no provider is there", async () => {
    routes = { [`GET ${POINT}`]: () => json({ providers: [], known: [] }), [`GET ${POINT}/bindings`]: () => json({ bindings: [] }), [`GET ${POINT}/keep`]: () => json({ keeps: [] }) };
    await open();
    expect(document.body.textContent).toContain(t("cloud-servers.empty_title"));
    expect(document.querySelectorAll("[data-testid=cloud-add-provider]")).toHaveLength(1);
  });
});
