import { useState } from "react";
import type { ContextBreakdown } from "../port/shell";
import { t } from "../i18n";
import { StudioIcon } from "./StudioIcon";

export function RolloverOffer({ context, blocked, onContinue }: {
  context: ContextBreakdown | null;
  blocked: boolean;
  onContinue: () => Promise<unknown>;
}) {
  const [busy, setBusy] = useState(false);
  if (!context || context.window <= 0 || blocked) return null;
  const at = Math.min(context.window * 0.6, context.compact_at > 0 ? context.compact_at : Infinity);
  if (context.used < at || context.user + context.reply + context.output === 0) return null;
  return (
    <div className="rtbar posturenote" role="group" aria-label={t("app.rollover_offer")}>
      <StudioIcon name="info" />
      <span className="t">{t("app.rollover_offer")}</span>
      <button disabled={busy} onClick={() => {
        if (busy) return;
        setBusy(true);
        void onContinue().finally(() => setBusy(false));
      }}>{t("app.rollover_continue")}</button>
    </div>
  );
}
