import { useEffect, useState } from "react";
import { t } from "../i18n";
import type { HistoryHit, HistoryIndex, HistorySearch, HubPort, TreeWorkspace } from "../port/hub";

const MIN_CHARS = 2;
const SETTLE_MS = 300;

type Reading = { for: string; answer: HistorySearch | "failed" };

export function titleOf(hit: HistoryHit, tree: TreeWorkspace[]): string {
  const listed = tree.flatMap((w) => w.sessions).find((s) => s.path === hit.path);
  return listed?.title || hit.title || listed?.name || hit.id;
}

export function rootOf(hit: HistoryHit, tree: TreeWorkspace[]): string | undefined {
  for (const workspace of tree) {
    const session = workspace.sessions.find((s) => s.path === hit.path);
    if (session) return session.workspaceRoot || workspace.root;
  }
  return hit.workspace || undefined;
}

/** One line when the index could not answer for every session it knows. Without
 *  it, a source it failed to read and a query that matched nothing reach this
 *  rail as the same empty list. */
export function indexNote(index: HistoryIndex | undefined): { reason: "failed" | "building"; note: string } | null {
  if (!index?.partial) return null;
  if (index.reason === "failed") {
    return { reason: "failed", note: t("chat.some_history_could_not_be") };
  }
  return {
    reason: "building",
    note: index.total > 0
      ? t("chat.the_history_index_is_still_2", { indexed: index.indexed, total: index.total })
      : t("chat.the_history_index_is_still"),
  };
}

export function useConversationHistory(hub: Pick<HubPort, "searchHistory"> | undefined, needle: string) {
  const [read, setRead] = useState<Reading | null>(null);
  const asks = !!hub && [...needle].length >= MIN_CHARS;

  useEffect(() => {
    setRead(null);
    if (!asks || !hub) return;
    let current = true;
    const timer = window.setTimeout(() => {
      Promise.resolve().then(() => hub.searchHistory(needle)).then(
        (answer) => current && setRead({ for: needle, answer }),
        () => current && setRead({ for: needle, answer: "failed" }),
      );
    }, SETTLE_MS);
    return () => {
      current = false;
      window.clearTimeout(timer);
    };
  }, [asks, needle, hub]);

  if (!asks) return undefined;
  return read?.for === needle ? read.answer : null;
}
