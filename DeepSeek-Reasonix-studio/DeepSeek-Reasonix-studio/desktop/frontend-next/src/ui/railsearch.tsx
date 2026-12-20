import { StudioIcon } from "./StudioIcon";
import { type ReactNode, createContext, useContext, useEffect, useState } from "react";
import { t } from "../i18n";

// The rail is a list of machines, so the box at the top of it asks the whole
// list. It owns the word and publishes it; both lists read it. Lifting the state
// into App would separate the box from who uses it, and leaving it with the
// local half would make the remote half ask a sibling for it.
const RailQuery = createContext("");

/** What the rail is searching for, trimmed and lowercased. Empty when idle. */
export const useRailQuery = () => useContext(RailQuery).trim().toLowerCase();

export function RailSearch({ children, resetKey }: { children: ReactNode; resetKey?: unknown }) {
  const [q, setQ] = useState("");
  useEffect(() => { setQ(""); }, [resetKey]);

  return (
    <>
      <div className="wsfind" data-query={q ? "" : undefined}>
        <StudioIcon name="search" />
        <input
          type="search"
          value={q}
          onChange={(ev) => setQ(ev.target.value)}
          onKeyDown={(ev) => ev.key === "Escape" && setQ("")}
          placeholder={t("chat.search_sessions_or_projects")}
          aria-label={t("chat.search_sessions_or_projects")}
        />
        <button className="clr" hidden={!q} onClick={() => setQ("")} aria-label={t("common.clear")}>
          <StudioIcon name="close" />
        </button>
      </div>
      <RailQuery.Provider value={q}>{children}</RailQuery.Provider>
    </>
  );
}
