// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { RolloverOffer } from "./RolloverOffer";
import type { ContextBreakdown } from "../port/shell";

const context: ContextBreakdown = {
  used: 80000, window: 131072, system: 5000, tools: 4000,
  user: 20000, reply: 20000, output: 31000,
  compact_at: 91750, boundary: "capacity", capacity_at: 91750,
};

it("offers rollover only at a safe idle threshold", async () => {
  const onContinue = vi.fn(async () => {});
  const { rerender } = render(<RolloverOffer context={{ ...context, used: 10000 }} blocked={false} onContinue={onContinue} />);
  expect(screen.queryByRole("button")).toBeNull();
  rerender(<RolloverOffer context={context} blocked onContinue={onContinue} />);
  expect(screen.queryByRole("button")).toBeNull();
  rerender(<RolloverOffer context={context} blocked={false} onContinue={onContinue} />);
  fireEvent.click(screen.getByRole("button"));
  await waitFor(() => expect(onContinue).toHaveBeenCalledTimes(1));
});
