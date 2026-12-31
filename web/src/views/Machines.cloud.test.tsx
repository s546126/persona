// @vitest-environment jsdom
// The computers' list with cloud hosts (docs/design/machine-cloud-ops.md "The web"): a bound computer's card shows a
// small vendor badge with the last state, read from the bindings (no program asked), and a quiet link under the list
// leads to the cloud panel (pages/cloud-servers) once there is a provider or a link to one. The list never asks for the
// instances.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { resetCloudStore } from "../lib/cloud-hosts";
import type { CloudBinding } from "../lib/extension-wire";
import { cloudAccountID, cloudInstanceID, cloudMachineID, cloudProviderID } from "../lib/extension-wire";
import type { Machine } from "../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  HTMLElement.prototype.scrollTo ??= () => {};
  HTMLElement.prototype.scrollIntoView ??= () => {};
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

const fake = vi.hoisted(() => ({ machines: [] as Machine[] }));
vi.mock("../lib/store", async (importOriginal) => {
  const real = await importOriginal<typeof import("../lib/store")>();
  return { ...real, useStore: <T,>(select: (s: ReturnType<typeof real.getState>) => T) => select({ ...real.getState(), loaded: true, machines: fake.machines, features: [] }) };
});

const { Machines } = await import("./Machines");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Call = { method: string; path: string; body?: unknown };
let calls: Call[] = [];
let routes: Record<string, (body: unknown) => Response> = {};
const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), "http://x");
  const method = init?.method ?? "GET";
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, path: url.pathname, body });
  const route = routes[`${method} ${url.pathname}`];
  if (route) return Promise.resolve(route(body));
  if (url.pathname === "/api/v1/metrics") return Promise.resolve(json({ machines: [] }));
  return Promise.resolve(json({ error: "not found" }, 404));
}

const PROVIDER = { extension: "example-cloud", id: "main", name: "Example Cloud", vendor: "examplecloud" };
const binding: CloudBinding = { machine_id: cloudMachineID("build"), extension: "example-cloud", provider: cloudProviderID("main"), account: cloudAccountID("team"), instance: cloudInstanceID("i-0abc"), bound_at: "2026-11-01T00:00:00Z", provider_name: "Example Cloud", vendor: "examplecloud", state: "preempted" };

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 10; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};
const $ = (sel: string) => document.body.querySelector<HTMLElement>(sel);

beforeEach(() => {
  calls = [];
  routes = {};
  resetCloudStore();
  fake.machines = [{ id: "build", name: "Build server", online: false }, { id: "nas", name: "NAS", online: true }];
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  vi.stubGlobal("fetch", vi.fn(hub));
  history.replaceState(null, "", "/machines");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
  resetCloudStore();
});

describe("Machines with cloud hosts", () => {
  it("draws no badge and asks for no instances on a hub without cloud hosts", async () => {
    act(() => root.render(<Machines onToggleSidebar={() => {}} />));
    await flush();
    expect($("[data-testid=cloud-badge]")).toBeNull();
    expect($("[data-testid=cloud-panel-link]")).toBeNull();
    expect(calls.some((c) => c.path.endsWith("/cloud/instances"))).toBe(false);
    expect(calls.some((c) => c.path.startsWith("/api/v1/machines/"))).toBe(false);
  });

  it("badges a bound computer with its vendor and last state from the bindings alone", async () => {
    routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [] });
    routes["GET /api/v1/extensions/-/cloud/bindings"] = () => json({ bindings: [binding] });
    act(() => root.render(<Machines onToggleSidebar={() => {}} />));
    await flush();
    const badges = [...document.querySelectorAll<HTMLElement>("[data-testid=cloud-badge]")];
    expect(badges).toHaveLength(1);
    expect(badges[0]?.dataset.cloudState).toBe("preempted");
    expect(badges[0]?.textContent).toBe(`examplecloud${t("machines-cloud.state_preempted")}`);
    expect(calls.some((c) => c.path.endsWith("/cloud/instances")), "no provider: no instances").toBe(false);
  });

  it("leads to the cloud panel once a provider is there, and asks no program for it", async () => {
    routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [PROVIDER] });
    routes["GET /api/v1/extensions/-/cloud/bindings"] = () => json({ bindings: [] });
    act(() => root.render(<Machines onToggleSidebar={() => {}} />));
    await flush();
    const link = $("[data-testid=cloud-panel-link]");
    expect(link?.textContent).toBe(t("machines-cloud.open_panel"));
    expect(link?.getAttribute("href")).toMatch(/\/cloud$/);
    expect(calls.some((c) => c.path.endsWith("/cloud/instances"))).toBe(false);
  });

  it("still leads there while a computer is linked to a provider whose extension is gone", async () => {
    routes["GET /api/v1/extensions/-/cloud"] = () => json({ providers: [] });
    routes["GET /api/v1/extensions/-/cloud/bindings"] = () => json({ bindings: [binding] });
    act(() => root.render(<Machines onToggleSidebar={() => {}} />));
    await flush();
    expect($("[data-testid=cloud-panel-link]")).toBeTruthy();
  });
});
