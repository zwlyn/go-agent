import { indexNote, rootOf, titleOf, useConversationHistory } from "./useConversationHistory";
import { t } from "../i18n";
import type { HubPort, TreeWorkspace } from "../port/hub";
import { useRailQuery } from "./railsearch";

/** Conversations whose words, not names, match what the rail is searching for.
 *  The name filter still answers instantly; this adds what was said once the
 *  reader has paused. */
export function ContentMatches({ hub, tree, onOpen, onError, onReference }: {
  hub: Pick<HubPort, "searchHistory">;
  tree: TreeWorkspace[];
  onOpen: (req: { root?: string; sessionPath?: string }) => Promise<void>;
  onError: (e: unknown) => void;
  onReference?: (id: string, title: string) => void;
}) {
  const needle = useRailQuery();
  const answer = useConversationHistory(hub, needle);
  if (answer === undefined) return null;
  if (answer === null) return <div className="content-matches" role="status" data-state="reading">{t("chat.searching_conversation_text")}</div>;
  if (answer === "failed") return <div className="content-matches" role="status" data-state="failed">{t("chat.conversation_text_cannot_be_searched")}</div>;
  const note = indexNote(answer.index);
  if (answer.hits.length === 0) {
    return note
      ? <div className="content-matches" role="status" data-state="incomplete" data-reason={note.reason}>{note.note}</div>
      : null;
  }
  return (
    <section className="content-matches" aria-label={t("chat.matches_in_conversation_text")}>
      <h3>{t("chat.matches_in_conversation_text")}</h3>
      {note && <p className="content-matches-note" role="status" data-state="incomplete" data-reason={note.reason}>{note.note}</p>}
      <ul>
        {answer.hits.map((hit) => (
          <li key={hit.path}>
            <button
              type="button"
              data-action="session.open-match"
              data-target={hit.path}
              onClick={() => void onOpen({ root: rootOf(hit, tree), sessionPath: hit.path }).catch(onError)}
            >
              <b>{titleOf(hit, tree)}</b>
              <span>{hit.snippet}</span>
            </button>
            {onReference && (
              <button type="button" className="content-match-ref" data-action="session.reference-match" data-target={hit.path}
                aria-label={t("chat.reference_title_in_the_message", { title: titleOf(hit, tree) })} title={t("chat.quote_into_the_composer")}
                onClick={() => onReference(hit.id, titleOf(hit, tree))}>#</button>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}
