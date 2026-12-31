import { useEffect, useRef, useState } from "react";
import type { ContextBreakdown } from "../port/shell";
import { t } from "../i18n";
import { StudioIcon } from "./StudioIcon";

export function RolloverOffer({ context, active = true, running = false, blocked, onContinue }: {
  context: ContextBreakdown | null;
  active?: boolean;
  running?: boolean;
  blocked: boolean;
  onContinue: (automatic: boolean) => Promise<unknown>;
}) {
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const observedRun = useRef(false);
  const latest = useRef({ onContinue, active, running, blocked });
  latest.current = { onContinue, active, running, blocked };
  const mode = context?.rollover_mode ?? "off";

  async function continueSession(automatic: boolean) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    try { await latest.current.onContinue(automatic); }
    finally { inFlight.current = false; setBusy(false); }
  }

  useEffect(() => {
    if (running) {
      observedRun.current = active;
      return;
    }
    if (!observedRun.current || !active || blocked || mode !== "auto") {
      observedRun.current = false;
      return;
    }
    observedRun.current = false;
    // TurnDone delivery and the controller's idle admission are distinct.
    // The server rechecks its budget and rotation gate; a new run cancels this.
    const timer = setTimeout(() => {
      const now = latest.current;
      if (now.active && !now.running && !now.blocked) void continueSession(true);
    }, 350);
    return () => clearTimeout(timer);
  }, [active, running, blocked, mode]);

  if (!context || mode === "off" || context.window <= 0 || blocked || running) return null;
  const at = context.rollover_at ?? 0;
  if (at <= 0 || context.used < at || context.user + context.reply + context.output === 0) return null;
  return (
    <div className="rtbar posturenote" role="group" aria-label={t("app.rollover_offer")}>
      <StudioIcon name="info" />
      <span className="t">{t("app.rollover_offer")}</span>
      <button disabled={busy} onClick={() => void continueSession(false)}>{t("app.rollover_continue")}</button>
    </div>
  );
}
