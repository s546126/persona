// @vitest-environment jsdom
// MeetingsPage UI tests: verifies browser/Chrome-shell hub gating stays unchanged when no desktop meeting bridge
// exists, and verifies the Mac on-device transcription selector, mic-only constraint, hub-unready bypass, and live view.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DesktopBridge, DesktopMeetingTranscriptionEvent } from "../../../lib/desktop-types";

const apiMock = vi.hoisted(() => ({
  ready: false as boolean | undefined,
  uploads: [] as Array<{ path: string; body: Record<string, unknown> }>,
  livePosts: [] as Array<{ path: string; body: Record<string, unknown> }>,
}));

vi.mock("../../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../../lib/api")>()),
  api: vi.fn(async (path: string, init?: { method?: string; json?: Record<string, unknown> }) => {
    if (path === "/assistant") return { meeting_transcription_ready: apiMock.ready };
    if (path === "/kb/recordings") return { items: [] };
    if (path === "/recordings") return { now: [] };
    if (path.startsWith("/recordings/") && path.endsWith("/live") && init?.method === "POST") {
      apiMock.livePosts.push({ path, body: init.json ?? {} });
      const segs = Array.isArray(init.json?.segments) ? init.json.segments : [];
      const from = typeof init.json?.from === "number" ? init.json.from : 0;
      return { next: from + segs.length, attendance: "notes", fed: 0 };
    }
    if (path.startsWith("/recordings/") && init?.method === "PUT") {
      apiMock.uploads.push({ path, body: init.json ?? {} });
      return { transcription: init.json?.transcription ?? "device" };
    }
    return {};
  }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

function stubDesktopBridge(supported: boolean) {
  let listener: ((event: DesktopMeetingTranscriptionEvent) => void) | null = null;
  const startFn = vi.fn(async () => ({ ok: true as const }));
  const cancelFn = vi.fn();
  const bridge: Partial<DesktopBridge> = {
    version: 1,
    platform: "darwin",
    deviceName: "Persona desktop",
    meetingTranscribeSupported: () => supported,
    startMeetingTranscription: startFn,
    pauseMeetingTranscription: vi.fn(),
    stopMeetingTranscription: vi.fn(),
    cancelMeetingTranscription: cancelFn,
    onMeetingTranscriptionEvent: vi.fn((cb: (event: DesktopMeetingTranscriptionEvent) => void) => {
      listener = cb;
      return () => {
        if (listener === cb) listener = null;
      };
    }),
    setLive: vi.fn(),
    onLiveAction: vi.fn(() => () => {}),
  };
  Object.defineProperty(window, "personaDesktop", { value: bridge, configurable: true, writable: true });
  return {
    startFn,
    cancelFn,
    emit: (event: DesktopMeetingTranscriptionEvent) => listener?.(event),
  };
}

beforeEach(() => {
  vi.resetModules();
  localStorage.clear();
  apiMock.ready = false;
  apiMock.uploads = [];
  apiMock.livePosts = [];
  delete (window as { personaDesktop?: unknown }).personaDesktop;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  delete (window as { personaDesktop?: unknown }).personaDesktop;
});

describe("MeetingsPage on-device transcription gating and UI", () => {
  it("keeps hub-only gating unchanged when no desktop bridge is present (browser / Chrome app)", async () => {
    apiMock.ready = false;
    const { MeetingsPage } = await import("./MeetingsPage");
    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    expect(host.querySelector('[data-testid="meeting-transcribe-mode"]')).toBeNull();
    const startBtn = host.querySelector('[data-testid="meeting-start"]') as HTMLButtonElement;
    expect(startBtn).not.toBeNull();
    expect(startBtn.disabled).toBe(true);
    expect(host.textContent).toContain("hub");
  });

  it("offers Mac on-device mode when desktop bridge is available, allows starting even when hub is not ready, and shows live lines", async () => {
    apiMock.ready = false;
    localStorage.setItem("persona.meetings.consented.device", "1");
    const bridge = stubDesktopBridge(true);
    const { MeetingsPage } = await import("./MeetingsPage");
    const { clearRecording } = await import("./recorder");

    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    const modeBtn = host.querySelector('[data-testid="meeting-transcribe-mode"]') as HTMLButtonElement;
    expect(modeBtn).not.toBeNull();
    const startBtn = host.querySelector('[data-testid="meeting-start"]') as HTMLButtonElement;
    expect(startBtn.disabled).toBe(false);

    // Start meeting in device mode
    await act(async () => {
      startBtn.click();
    });
    await act(async () => {});

    expect(apiMock.uploads).toHaveLength(1);
    expect(apiMock.uploads[0].body).toMatchObject({
      device: "computer",
      kind: "meeting",
      transcription: "device",
      room: { attendance: "notes" },
      complete: false,
    });
    expect(bridge.startFn).toHaveBeenCalledOnce();

    // Helper emits ready, interim, and finalized line -> rendered in LiveMeeting and posted to /live
    await act(async () => {
      bridge.emit({ type: "ready" });
      bridge.emit({ type: "interim", start: 0.5, end: 1.2, text: "正在识别" });
    });
    expect(host.querySelector('[data-testid="meeting-live"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="meeting-captions"]')?.textContent).toContain("正在识别");

    await act(async () => {
      bridge.emit({ type: "line", start: 0.5, end: 2.3, text: "这是本机端上转写测试。" });
    });
    await act(async () => {});
    expect(host.querySelector('[data-testid="meeting-captions"]')?.textContent).toContain("这是本机端上转写测试。");
    expect(apiMock.livePosts).toHaveLength(1);
    expect(apiMock.livePosts[0].body).toEqual({
      from: 0,
      segments: [{ start: 0.5, end: 2.3, text: "这是本机端上转写测试。" }],
    });

    // Clean up active session
    await act(async () => {
      bridge.emit({ type: "error", code: "failed" });
    });
    clearRecording();
  });

  it("disables Start when user switches back to hub mode while hub is not ready", async () => {
    apiMock.ready = false;
    localStorage.setItem("persona.meetings.transcribe", "hub");
    stubDesktopBridge(true);
    const { MeetingsPage } = await import("./MeetingsPage");

    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    const startBtn = host.querySelector('[data-testid="meeting-start"]') as HTMLButtonElement;
    expect(startBtn.disabled).toBe(true);
  });

  it("asks for the on-device consent when only the legacy hub consent key exists, then remembers the device key", async () => {
    apiMock.ready = false;
    // A returning user consented to the old hub/cloud copy; the new device privacy copy needs its own agreement.
    localStorage.setItem("persona.meetings.consented", "1");
    const bridge = stubDesktopBridge(true);
    const { MeetingsPage } = await import("./MeetingsPage");

    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    const startBtn = host.querySelector('[data-testid="meeting-start"]') as HTMLButtonElement;
    await act(async () => {
      startBtn.click();
    });
    await act(async () => {});

    // The consent dialog is portaled to document.body; nothing must have started yet.
    const consentOk = document.body.querySelector('[data-testid="meeting-consent-ok"]') as HTMLButtonElement | null;
    expect(consentOk).not.toBeNull();
    expect(apiMock.uploads).toHaveLength(0);
    expect(bridge.startFn).not.toHaveBeenCalled();

    await act(async () => {
      consentOk!.click();
    });
    await act(async () => {});

    expect(localStorage.getItem("persona.meetings.consented.device")).toBe("1");
    expect(apiMock.uploads).toHaveLength(1);
    expect(bridge.startFn).toHaveBeenCalledOnce();
  });

  it("offers a Cancel action while the device helper is starting and returns to Quick Start", async () => {
    apiMock.ready = false;
    localStorage.setItem("persona.meetings.consented.device", "1");
    const bridge = stubDesktopBridge(true);
    const { MeetingsPage } = await import("./MeetingsPage");

    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    const startBtn = host.querySelector('[data-testid="meeting-start"]') as HTMLButtonElement;
    await act(async () => {
      startBtn.click();
    });
    await act(async () => {});

    expect(host.querySelector('[data-testid="meeting-live"]')).not.toBeNull();
    const cancelStart = host.querySelector('[data-testid="meeting-cancel-start"]') as HTMLButtonElement | null;
    expect(cancelStart).not.toBeNull();
    // During device starting the blocked Stop button is replaced by the explicit Cancel action.
    expect(host.querySelector('[data-testid="meeting-stop"]')).toBeNull();

    await act(async () => {
      cancelStart!.click();
    });
    await act(async () => {});

    expect(bridge.cancelFn).toHaveBeenCalledOnce();
    expect(host.querySelector('[data-testid="meeting-quick-start"]')).not.toBeNull();
    expect(host.querySelector('[data-testid="meeting-live"]')).toBeNull();
  });
});
