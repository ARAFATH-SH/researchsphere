"use client";

import { type FormEvent, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { FormError, SelectField, TextAreaField } from "@/components/ui/field";
import { bodyLength } from "@/features/messaging/format";
import { maxReportDetails, reportReasons } from "@/features/messaging/report-dialog";

import { reportComment, reportPost, type ReportReason } from "./api";

const errorText: Record<string, string> = {
  already_reported: "You’ve already reported this. Our team is reviewing it.",
  cannot_report_own_content: "You can’t report your own post or comment.",
  account_suspended: "Your account is suspended, so you can’t send reports.",
  not_found: "This is no longer available.",
  rate_limited: "You’ve sent the most reports allowed for today. Try again tomorrow.",
};

// ReportContentDialog reports a post, or one comment of it, to the administrators (FR-15.2),
// with the reason picker of every report.
export function ReportContentDialog({
  postId,
  commentId,
  onClose,
  returnFocusId,
}: {
  postId: string;
  commentId?: string;
  onClose: () => void;
  returnFocusId?: string;
}) {
  const what = commentId ? "comment" : "post";
  const title = `Report ${what}`;
  const [reason, setReason] = useState<ReportReason | "">("");
  const [details, setDetails] = useState("");
  const [reasonError, setReasonError] = useState<string>();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const length = bodyLength(details);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!reason) {
      setReasonError("Choose a reason.");
      return;
    }
    if (length > maxReportDetails || busy) return;
    setReasonError(undefined);
    setError(null);
    setBusy(true);
    const body = { reason, ...(length > 0 ? { details: details.trim() } : {}) };
    const res = commentId ? await reportComment(postId, commentId, body) : await reportPost(postId, body);
    setBusy(false);
    if (res.ok) setSent(true);
    else setError(errorText[res.code] ?? "We couldn’t send the report. Try again.");
  }

  if (sent) {
    return (
      <Dialog title={title} onClose={onClose} returnFocusId={returnFocusId}>
        <div className="flex flex-col gap-3">
          <p role="status" className="text-rs-body text-rs-text">
            Thanks. Our team will review it.
          </p>
          <div className="flex justify-end pt-1">
            <button type="button" onClick={onClose} className={rsButtonClass({ variant: "secondary", size: "form" })}>
              Done
            </button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={title} dirty={reason !== "" || details !== ""} onClose={onClose} returnFocusId={returnFocusId}>
      <form noValidate onSubmit={submit} className="flex flex-col gap-3.5">
        {error && <FormError look="rs">{error}</FormError>}
        <SelectField
          id={`report-${what}-reason`}
          label="Reason"
          look="rs"
          required
          error={reasonError}
          value={reason}
          onChange={(e) => setReason(e.target.value as ReportReason | "")}
        >
          <option value="">Choose a reason</option>
          {reportReasons.map((r) => (
            <option key={r.value} value={r.value}>
              {r.label}
            </option>
          ))}
        </SelectField>
        <TextAreaField
          id={`report-${what}-details`}
          label="Details (optional)"
          look="rs"
          rows={4}
          counter={{ count: length, max: maxReportDetails }}
          value={details}
          onChange={(e) => setDetails(e.target.value)}
        />
        <div className="flex flex-wrap justify-end gap-2 pt-1">
          <button type="button" onClick={onClose} className={rsButtonClass({ variant: "secondary", size: "form" })}>
            Cancel
          </button>
          <button type="submit" disabled={busy || length > maxReportDetails} className={rsButtonClass({ size: "form" })}>
            Send report
          </button>
        </div>
      </form>
    </Dialog>
  );
}
