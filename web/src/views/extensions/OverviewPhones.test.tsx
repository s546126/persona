// @vitest-environment jsdom
// The switch in Overview's editor that has the user's phones follow the arrangement (lib/overview-phone.ts): offered only
// where the manager keeps it, off until chosen, following other devices, and put back when a change is not saved.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const hub = vi.hoisted(() => ({ answer: {} as unknown, put: vi.fn(), push: null as null | ((msg: Record<string, unknown>) => void) }));
vi.mock("../../lib/api", async (actual) => ({
  ...(await actual<typeof import("../../lib/api")>()),
  api: (path: string, o?: { method?: string; json?: unknown }) => (o?.method === "PUT" ? hub.put(path, o.json) : Promise.resolve(path.includes("overview=1") ? hub.answer : {})),
}));
vi.mock("../../lib/store", async (actual) => {
  const store = await actual<typeof import("../../lib/store")>();
  return { ...store, onHubEvent: (type: string, f: (msg: Record<string, unknown>) => void) => (type === "navigation" && (hub.push = f), store.onHubEvent(type, f)) };
});
vi.mock("../../lib/manager-choice", async (actual) => ({ ...(await actual<typeof import("../../lib/manager-choice")>()), fromDefaultManager: () => true }));

import { t } from "../../i18n";
import { Toasts } from "../../ui/atoms";
import { OverviewArrange } from "./OverviewArrange";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  hub.put.mockReset().mockResolvedValue({});
  hub.push = null;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});
const draw = (answer: unknown) => {
  hub.answer = answer;
  return act(async () => root.render(<><OverviewArrange items={[]} onDone={() => {}} /><Toasts /></>));
};
const toggle = () => host.querySelector<HTMLElement>(`[aria-label="${t("extensions-overviewarrange.phones")}"]`);

describe("Use this layout on my phones", () => {
  it("is not offered by a manager that can't keep it", async () => {
    await draw({ ui: [] });
    expect(toggle()).toBeNull();
  });

  it("is off until chosen, saved on its own, and follows another device", async () => {
    await draw({ ui: [], overview: { phone: false, items: [] } });
    expect(toggle()?.getAttribute("aria-checked")).toBe("false");
    await act(async () => toggle()!.click());
    expect(hub.put).toHaveBeenCalledExactlyOnceWith("/navigation", { overview_phone: true });
    expect(toggle()?.getAttribute("aria-checked")).toBe("true");
    act(() => hub.push!({ type: "navigation", overview: [] }));
    expect(toggle()?.getAttribute("aria-checked")).toBe("true");
    act(() => hub.push!({ type: "navigation", overview_phone: false }));
    expect(toggle()?.getAttribute("aria-checked")).toBe("false");
  });

  it("goes back and says so when the change is not saved", async () => {
    await draw({ ui: [], overview: { phone: false, items: [] } });
    hub.put.mockRejectedValue(new Error("hub unreachable"));
    await act(async () => toggle()!.click());
    expect(toggle()?.getAttribute("aria-checked")).toBe("false");
    expect(document.body.textContent).toContain(t("extensions-overviewarrange.phones_failed", { error: "hub unreachable" }));
  });
});
