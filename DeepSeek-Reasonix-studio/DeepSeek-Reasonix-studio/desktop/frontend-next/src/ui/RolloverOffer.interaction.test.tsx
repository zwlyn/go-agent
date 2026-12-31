// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RolloverOffer } from "./RolloverOffer";
import type { ContextBreakdown } from "../port/shell";

afterEach(cleanup);

const context: ContextBreakdown = {
  used: 80000, window: 131072, system: 5000, tools: 4000,
  user: 20000, reply: 20000, output: 31000,
  compact_at: 91750, boundary: "capacity", capacity_at: 91750, rollover_at: 78643, rollover_mode: "suggest",
};

it("offers rollover only at a safe idle threshold", async () => {
  const onContinue = vi.fn(async () => {});
  const { rerender } = render(<RolloverOffer context={{ ...context, used: 10000 }} blocked={false} onContinue={onContinue} />);
  expect(screen.queryByRole("button")).toBeNull();
  rerender(<RolloverOffer context={context} blocked onContinue={onContinue} />);
  expect(screen.queryByRole("button")).toBeNull();
  rerender(<RolloverOffer context={context} blocked={false} onContinue={onContinue} />);
  fireEvent.click(screen.getByRole("button"));
  await waitFor(() => expect(onContinue).toHaveBeenCalledWith(false));
});

it("only requests auto rollover after observing an active turn finish", async () => {
  const onContinue = vi.fn(async (_automatic: boolean) => {});
  const auto = { ...context, rollover_mode: "auto" as const };
  const { rerender } = render(<RolloverOffer context={auto} blocked={false} onContinue={onContinue} />);
  expect(onContinue).not.toHaveBeenCalled();
  rerender(<RolloverOffer context={auto} running blocked={false} onContinue={onContinue} />);
  expect(onContinue).not.toHaveBeenCalled();
  rerender(<RolloverOffer context={auto} blocked={false} onContinue={onContinue} />);
  await waitFor(() => expect(onContinue).toHaveBeenCalledWith(true));
});
