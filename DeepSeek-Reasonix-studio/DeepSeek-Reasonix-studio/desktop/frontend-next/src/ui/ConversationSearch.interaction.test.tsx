// @vitest-environment jsdom
import { useContext } from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ConversationSearch, LocatePassage, useConversationPane } from "./ConversationSearch";

afterEach(cleanup);
it("waits for a reused pane to report its new path and delivers the request only once", () => {
  const find = vi.fn();
  function Pane({ path, host }: { path: string; host?: string }) {
    const locate = useContext(LocatePassage);
    useConversationPane(true, { path, host, title: "report", root: "/w", items: [] }, find);
    return <button onClick={() => locate({ query: "amount", path: "/log", role: "user", messageIndex: 0 })}>open</button>;
  }
  const view = (path: string, host?: string) => <ConversationSearch><Pane path={path} host={host} /></ConversationSearch>;
  const { rerender } = render(view(""));
  fireEvent.click(screen.getByRole("button"));
  expect(find).not.toHaveBeenCalled();
  rerender(view("/log", "remote"));
  expect(find).not.toHaveBeenCalled();
  rerender(view("/log"));
  expect(find).toHaveBeenCalledTimes(1);
  rerender(view("/other"));
  rerender(view("/log"));
  expect(find).toHaveBeenCalledTimes(1);
});
