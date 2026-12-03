// @vitest-environment jsdom
// Settings › Labs "keep the sidebar in place" (#21604): off by default, kept per browser, updates checked.
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { parseDocument, type ConfigurationDocument } from "./configuration/contract";
import { SIDEBAR_KEEP_PLACE_KEY, sidebarKeepPlace, sidebarKeepPlaceLabsSource } from "./labs-sidebar-keep-place";

const source = sidebarKeepPlaceLabsSource();
const read = async () => (await source.read()) as ConfigurationDocument;
beforeEach(() => localStorage.clear());
afterEach(() => localStorage.clear());

describe("the keep-place lab", () => {
  it("is a valid toggle document, off by default", async () => {
    const doc = await read();
    expect(parseDocument(doc).writable).toBe(true);
    expect(doc.groups[0].fields[0]).toMatchObject({ id: "keep_place", kind: "toggle", default: false });
    expect(doc.values).toEqual({ keep_place: false });
    expect(sidebarKeepPlace()).toBe(false);
  });

  it("turns on and off, storing nothing when off", async () => {
    const doc = await read();
    const on = (await source.update({ schema_version: 1, id: doc.id, revision: doc.revision, changes: { keep_place: true } })) as ConfigurationDocument;
    expect(sidebarKeepPlace()).toBe(true);
    expect(localStorage.getItem(SIDEBAR_KEEP_PLACE_KEY)).toBe("1");
    const off = (await source.update({ schema_version: 1, id: on.id, revision: on.revision, reset: ["keep_place"] })) as ConfigurationDocument;
    expect(off.values).toEqual({ keep_place: false });
    expect(localStorage.getItem(SIDEBAR_KEEP_PLACE_KEY)).toBeNull();
  });
});
