"use client";

import { type FormEvent, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { FormError, TextAreaField } from "@/components/ui/field";
import { bodyLength } from "@/features/messaging/format";

import { removeContent } from "./api";

const minReason = 10;
const maxText = 1000;

const errorText: Record<string, string> = {
  already_removed: "It was already removed.",
  report_already_resolved: "This report was already resolved. Reload the page.",
  cannot_moderate_admin: "An administrator’s post or comment can’t be removed.",
  not_found: "It no longer exists: its author deleted it.",
};

// RemoveContentDialog removes a reported post or comment for everyone (FR-15.2): a reason of 10
// to 1,000 characters that the author is shown, an internal note they never are, then a last
// "Remove for everyone?" before it is sent. It resolves the report as action taken.
export function RemoveContentDialog({
  kind,
  id,
  authorName,
  reportId,
  onClose,
  onDone,
}: {
  kind: "post" | "comment";
  id: string;
  authorName: string;
  reportId: string;
  onClose: () => void;
  onDone: () => void;
}) {
  const [reason, setReason] = useState("");
  const [note, setNote] = useState("");
  const [reasonError, setReasonError] = useState<string>();
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const reasonLength = bodyLength(reason);
  const noteLength = bodyLength(note);
  const noun = kind === "post" ? "post" : "comment";

  function review(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (reasonLength < minReason) {
      setReasonError(`Write at least ${minReason} characters.`);
      return;
    }
    if (reasonLength > maxText || noteLength > maxText) return;
    setReasonError(undefined);
    setConfirming(true);
  }

  async function remove() {
    setBusy(true);
    setError(null);
    const res = await removeContent(kind, id, {
      reason: reason.trim(),
      ...(noteLength > 0 ? { note: note.trim() } : {}),
      reportId,
    });
    setBusy(false);
    if (res.ok) {
      onDone();
      return;
    }
    setConfirming(false);
    setError(errorText[res.code] ?? res.message);
  }

  const title = `Remove ${noun}`;
  if (confirming) {
    return (
      <Dialog title={title} onClose={() => setConfirming(false)}>
        <div className="flex flex-col gap-4">
          <p className="text-rs-body text-rs-text">
            Remove {authorName}’s {noun} for everyone? They’ll be told the reason. This can’t be undone.
          </p>
          <p className="text-rs-caption break-words whitespace-pre-wrap text-rs-text-muted">Reason: {reason.trim()}</p>
          <div className="flex flex-wrap justify-end gap-2">
            <button type="button" onClick={() => setConfirming(false)} className={rsButtonClass({ variant: "secondary", size: "form" })}>
              Back
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void remove()}
              className={rsButtonClass({ variant: "destructive", size: "form" })}
            >
              Remove {noun}
            </button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={title} dirty={reason !== "" || note !== ""} onClose={onClose}>
      <form noValidate onSubmit={review} className="flex flex-col gap-3.5">
        {error && <FormError look="rs">{error}</FormError>}
        <TextAreaField
          id="remove-reason"
          label="Reason shown to the author"
          look="rs"
          rows={4}
          required
          error={reasonError}
          counter={{ count: reasonLength, max: maxText }}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
        />
        <TextAreaField
          id="remove-note"
          label="Internal note (optional)"
          look="rs"
          rows={2}
          counter={{ count: noteLength, max: maxText }}
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
        {reasonLength > 0 && (
          <p className="text-rs-caption break-words whitespace-pre-wrap text-rs-text-muted">The author will see: {reason.trim()}</p>
        )}
        <div className="flex flex-wrap justify-end gap-2 pt-1">
          <button type="button" onClick={onClose} className={rsButtonClass({ variant: "secondary", size: "form" })}>
            Cancel
          </button>
          <button type="submit" className={rsButtonClass({ variant: "danger", size: "form" })}>
            Continue
          </button>
        </div>
      </form>
    </Dialog>
  );
}
