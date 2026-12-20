// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { HistoryHit, HistorySearch } from "../port/hub";
import "./testkit";
import { Palette } from "./Palette";

const hit: HistoryHit = { path: "/old/log", id: "log", workspace: "/old", title: "月度汇总", role: "assistant", snippet: "多代表，存在纯销为0", messageIndex: 12, score: 1 };
const result = (hits = [hit]): HistorySearch => ({ hits, index: { state: "ready", partial: false, indexed: 4, total: 4, failed: 0 } });
const change = (value: string) => fireEvent.change(screen.getByRole("textbox"), { target: { value } });
const settle = () => act(async () => { await vi.advanceTimersByTimeAsync(400); });
function draw(searchHistory = vi.fn(async (_query: string) => result())) {
  const onMatch = vi.fn();
  const props = { open: true, onClose: vi.fn(), tree: [], commands: [], onOpenSession: vi.fn(), hub: { searchHistory }, onMatch };
  const view = render(<Palette {...props} />);
  return { ...props, ...view };
}
beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); localStorage.clear(); vi.useRealTimers(); });

it("finds text outside the loaded tree in # sessions, then opens the matching message", async () => {
  const { onMatch, hub } = draw();
  change("#");
  change("纯销");
  expect(document.querySelector(".palette-empty")).toBeNull();
  await settle();
  expect(hub.searchHistory).toHaveBeenCalledWith("纯销");
  expect(screen.getByText("月度汇总")).toBeTruthy();
  expect(document.querySelector("mark")?.textContent).toBe("纯销");
  fireEvent.keyDown(screen.getByRole("textbox"), { key: "Enter" });
  expect(onMatch).toHaveBeenCalledWith(expect.objectContaining({ path: hit.path, messageIndex: 12, query: "纯销", root: "/old" }));
  expect(localStorage.getItem("palette.recent") ?? "").not.toContain("纯销");
});

it("ignores a late answer after a newer query and reports incomplete results", async () => {
  let resolve!: (value: HistorySearch) => void;
  const first = new Promise<HistorySearch>((done) => { resolve = done; });
  const next = result([]);
  next.index = { ...next.index, partial: true, reason: "building", total: 8 };
  draw(vi.fn(async (q: string) => q === "纯销" ? first : next));
  change("纯销");
  await settle();
  change("账单");
  await settle();
  await act(async () => resolve(result()));
  expect(screen.queryByText("月度汇总")).toBeNull();
  expect(screen.getByRole("status").textContent).toMatch(/4.*8/);
  expect(document.querySelector(".palette-empty")).toBeNull();
});

it("does not ask history under actions or settings, and distinguishes failure from zero", async () => {
  const search = vi.fn(async (_q: string): Promise<HistorySearch> => { throw Error("offline"); });
  draw(search);
  change(">");
  change("纯销");
  await settle();
  fireEvent.click(document.querySelector('[data-value="settings"]')!);
  await settle();
  expect(search).not.toHaveBeenCalled();
  fireEvent.click(document.querySelector('[data-value="sessions"]')!);
  await settle();
  expect(screen.getByRole("status").textContent).toMatch(/稍后再试/);
  expect(document.querySelector(".palette-empty")).toBeNull();
});

it("keeps keyboard selection when history arrives and never retains a stale preview after closing", async () => {
  const { hub, onMatch, rerender } = draw();
  const run = vi.fn();
  const props = { hub, onMatch, open: true, onClose: vi.fn(), onOpenSession: vi.fn(), tree: [],
    commands: ["one", "two"].map((id) => ({ id, label: id, icon: "clock" as const, keywords: "纯销", run })) };
  rerender(<Palette {...props} />);
  change("纯销");
  fireEvent.keyDown(screen.getByRole("textbox"), { key: "ArrowDown" });
  await settle();
  expect(document.querySelector('[aria-selected="true"]')?.textContent).toContain("two");
  fireEvent.keyDown(screen.getByRole("textbox"), { key: "Enter" });
  expect(run).toHaveBeenCalledOnce();
  expect(onMatch).not.toHaveBeenCalled();
  rerender(<Palette {...props} open={false} />);
  rerender(<Palette {...props} />);
  expect(document.querySelector("[data-passage]")).toBeNull();
});

it("explains the history minimum for a single character without asking the index", async () => {
  const { hub } = draw();
  change("销");
  await settle();
  expect(hub.searchHistory).not.toHaveBeenCalled();
  expect(screen.getByRole("status").textContent).toMatch(/两个字符/);
});
