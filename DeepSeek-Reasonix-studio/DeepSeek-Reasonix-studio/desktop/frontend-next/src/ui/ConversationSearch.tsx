import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from "react";
import type { Item } from "../state/session";

export interface Passage {
  query: string;
  path: string;
  root?: string;
  host?: string;
  itemId?: string;
  messageIndex?: number;
  role: string;
}

interface Live {
  path: string;
  host?: string;
  root: string;
  title: string;
  items: Item[];
}

// Streaming updates must not rerender the window, or even the closed palette.
function liveSource() {
  let value: Live | null = null;
  const listeners = new Set<() => void>();
  return {
    get: () => value,
    put(next: Live | null) {
      value = next;
      listeners.forEach((fn) => fn());
    },
    subscribe(fn: () => void) {
      listeners.add(fn);
      return () => { listeners.delete(fn); };
    },
  };
}

const LiveContext = createContext<ReturnType<typeof liveSource> | null>(null);
const Destination = createContext<Passage | null>(null);
export const LocatePassage = createContext<(match: Passage | null) => void>(() => {});
const idle = () => null;
const ignore = () => () => {};

export function ConversationSearch({ active, children }: { active?: string; children: ReactNode }) {
  const [source] = useState(liveSource);
  const [target, locate] = useState<Passage | null>(null);
  // A resumed pane reports its path asynchronously. Drop requests on a
  // subsequent pane switch or if the host never confirms the destination.
  useEffect(() => {
    if (!target) return;
    const timer = window.setTimeout(() => locate(null), 10000);
    return () => {
      window.clearTimeout(timer);
      locate((current) => current === target ? null : current);
    };
  }, [target, active]);
  return <LiveContext.Provider value={source}>
    <LocatePassage.Provider value={locate}>
      <Destination.Provider value={target}>{children}</Destination.Provider>
    </LocatePassage.Provider>
  </LiveContext.Provider>;
}

export function useLiveConversation(enabled: boolean) {
  const source = useContext(LiveContext);
  return useSyncExternalStore(enabled && source ? source.subscribe : ignore, enabled && source ? source.get : idle);
}

export function useConversationPane(active: boolean, { path, root, host, title, items }: Live, find: (target: Passage) => void) {
  const source = useContext(LiveContext);
  const target = useContext(Destination);
  const locate = useContext(LocatePassage);
  const live = useMemo(() => ({ path, root, host, title, items }), [path, root, host, title, items]);
  useLayoutEffect(() => {
    if (!active || !source) return;
    source.put(live);
    return () => { if (source.get() === live) source.put(null); };
  }, [active, source, live]);
  useEffect(() => {
    if (!active || !target || target.path !== path || (target.host ?? "") !== (host ?? "")) return;
    locate(null);
    find(target);
  }, [active, target, path, host, find, locate]);
}
