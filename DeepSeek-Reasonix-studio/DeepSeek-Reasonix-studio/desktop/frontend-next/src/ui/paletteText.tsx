import { t } from "../i18n";
import type { HubPort } from "../port/hub";
import { useLiveConversation, type Passage } from "./ConversationSearch";
import type { PaletteWorkspace } from "./Palette";
import { indexNote, rootOf, titleOf, useConversationHistory } from "./useConversationHistory";

interface TextMatch extends Passage {
  title: string;
  snippet: string;
  project: string;
}

export const sessionKey = (path: string, host = "") => `s:${host}:${path}`;

function excerpt(text: string, at: number, length: number) {
  const start = Math.max(0, at - 24);
  const end = at + length + 60;
  return (start ? "…" : "") + text.slice(start, end).replace(/\s+/g, " ") + (end < text.length ? "…" : "");
}

export function Preview({ text, query }: { text: string; query: string }) {
  const at = text.toLocaleLowerCase().indexOf(query.toLocaleLowerCase());
  if (at < 0) return <em>{text}</em>;
  const short = excerpt(text, at, query.length);
  const pos = short.toLocaleLowerCase().indexOf(query.toLocaleLowerCase());
  if (pos < 0) return <em>{short}</em>;
  return <em>{short.slice(0, pos)}<mark>{short.slice(pos, pos + query.length)}</mark>{short.slice(pos + query.length)}</em>;
}

export function usePaletteText(hub: Pick<HubPort, "searchHistory"> | undefined, query: string, tree: PaletteWorkspace[]) {
  const live = useLiveConversation(!!query);
  const history = useConversationHistory(hub, query);
  const matches = new Map<string, TextMatch>();

  if (live && query) {
    const needle = query.toLocaleLowerCase();
    for (let n = live.items.length - 1; n >= 0; n--) {
      const item = live.items[n];
      if (item.t !== "say" && item.t !== "user") continue;
      const at = item.text.toLocaleLowerCase().indexOf(needle);
      if (at < 0) continue;
      const { root, path, host, title } = live;
      matches.set(sessionKey(path, host), {
        query, root, path, host, title, itemId: item.id, role: item.t === "say" ? "assistant" : "user",
        snippet: excerpt(item.text, at, query.length), project: t("app.current_conversation"),
      });
      break;
    }
  }
  const note = hub && query && history === undefined ? t("app.history_min_chars")
    : history === null ? t("chat.searching_conversation_text")
    : history === "failed" ? t("chat.conversation_text_cannot_be_searched")
    : indexNote(history?.index)?.note;
  if (history && history !== "failed") {
    const local = tree.filter((ws) => !ws.host);
    for (const hit of history.hits) {
      const key = sessionKey(hit.path);
      if (matches.has(key)) continue;
      const root = rootOf(hit, local);
      const project = local.find((ws) => ws.root === root)?.name || root?.split(/[\\/]/).pop() || "";
      matches.set(key, { query, path: hit.path, root, title: titleOf(hit, local), project,
        messageIndex: hit.messageIndex, role: hit.role, snippet: hit.snippet });
    }
  }
  return { matches, note };
}
