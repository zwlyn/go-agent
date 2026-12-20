// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import "./testkit";
import { App } from "./App";
import { MockHub } from "../port/mock_hub";

afterEach(() => { cleanup(); localStorage.clear(); sessionStorage.clear(); });

async function show(path: string) {
  const hub = new MockHub();
  const portFor = hub.portFor.bind(hub);
  hub.portFor = (rt) => {
    const port = portFor(rt);
    port.providerSetup = async () => null;
    port.welcomeSeen = async () => true;
    port.history = async () => rt.sessionPath === path ? [
      { role: "user", msgIndex: 0, content: "核对数据" },
      { role: "assistant", msgIndex: 1, content: "纯销第一处" },
      { role: "assistant", msgIndex: 4, content: "| 项目 |\n| --- |\n| 多代表，存在纯销为0 |" },
    ] : [{ role: "user", content: "另一段对话" }];
    return port;
  };
  hub.searchHistory = async () => ({
    hits: [{ path, id: "s", title: "核对数据", workspace: "~/projects/my-website", role: "assistant", messageIndex: 4, score: 1, snippet: "存在纯销为0" }],
    index: { state: "ready", indexed: 1, total: 1, failed: 0, partial: false },
  });
  render(<App hub={hub} />);
  await waitFor(() => expect(document.querySelector("[data-item]")).toBeTruthy());
  fireEvent.keyDown(window, { key: "k", ctrlKey: true });
  const box = await screen.findByRole("textbox", { name: "搜索会话或操作" });
  fireEvent.change(box, { target: { value: "#" } });
  fireEvent.change(box, { target: { value: "纯销" } });
  return box;
}

it("finds a visible reply before the index answers, merges duplicates and ignores IME Enter", async () => {
  const box = await show("/sessions/mock.jsonl");
  expect(document.querySelector(".palette-hit mark")?.textContent).toBe("纯销");
  fireEvent.keyDown(box, { key: "Enter", isComposing: true });
  expect(document.querySelector(".palette")).toBeTruthy();
  await waitFor(() => expect(document.querySelector(".palette-status")).toBeNull());
  expect(document.querySelectorAll(".palette-hit")).toHaveLength(1);
  fireEvent.keyDown(box, { key: "Enter" });
  await waitFor(() => expect(document.querySelector(".tfind .n")?.textContent).toBe("2 / 2"));
  fireEvent.keyDown(screen.getByRole("searchbox", { name: "在这段对话里查找" }), { key: "Enter" });
  await waitFor(() => expect(document.querySelector(".tfind .n")?.textContent).toBe("1 / 2"));
});

it("opens a different session with its search anchored to the indexed reply", async () => {
  await show("/sessions/site.jsonl");
  const match = await waitFor(() => {
    const hit = document.querySelector<HTMLElement>(".palette-hit[data-passage]");
    expect(hit).toBeTruthy();
    return hit!;
  }, { timeout: 3000 });
  fireEvent.click(match);
  await waitFor(() => expect(document.querySelector(".pane[data-active] .tfind .n")?.textContent).toBe("2 / 2"), { timeout: 3000 });
});
