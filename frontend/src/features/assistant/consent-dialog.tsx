"use client";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";

import type { Gate } from "./use-assistant";

// ConsentDialog shows the assistant's notice before its first use (AI-8.3): the notice exactly
// as the API words it, with who receives the text. Agree records the version read; Not now,
// Escape and Close send nothing.
export function ConsentDialog({
  gate,
  onAgree,
  onDecline,
  returnFocusId,
}: {
  gate: Gate;
  onAgree: () => void;
  onDecline: () => void;
  returnFocusId?: string;
}) {
  const { consent, changed, error, busy } = gate;
  return (
    <Dialog title="Before you use the assistant" onClose={onDecline} returnFocusId={returnFocusId} initialFocusId="assistant-consent-agree">
      <div className="flex flex-col gap-4">
        {changed && (
          <p role="status" className="rounded-control border border-rs-warning-line bg-rs-warning-soft px-3 py-2 text-rs-caption text-rs-warning">
            The notice has changed since you last read it. Please read it again.
          </p>
        )}
        {consent.provider && (
          <p className="text-rs-caption text-rs-text-muted">
            Sent to: <strong className="font-medium text-rs-text">{consent.provider}</strong>
          </p>
        )}
        <p data-testid="assistant-notice" className="text-rs-body leading-rs-body whitespace-pre-line text-rs-text">
          {consent.notice}
        </p>
        {error && (
          <p role="alert" className="text-rs-caption text-rs-danger">
            {error}
          </p>
        )}
        <div className="flex flex-wrap justify-end gap-2">
          <button type="button" onClick={onDecline} className={rsButtonClass({ variant: "secondary", size: "form" })}>
            Not now
          </button>
          <button
            id="assistant-consent-agree"
            type="button"
            disabled={busy}
            onClick={onAgree}
            className={rsButtonClass({ size: "form" })}
          >
            Agree
          </button>
        </div>
      </div>
    </Dialog>
  );
}
