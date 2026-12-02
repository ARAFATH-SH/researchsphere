"use client";

import { useId, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";

import { AiLabel } from "./ai-label";
import type { AssistantDraftKind } from "./api";
import { type Assistant, resetTime, useElapsed } from "./use-assistant";
import { type DraftControls, kindNames } from "./use-drafts";

export const draftActions: readonly (readonly [AssistantDraftKind, string])[] = [
  ["title", "Draft a title"],
  ["abstract", "Draft an abstract"],
  ["keywords", "Suggest keywords"],
];

// AssistantPanel is the workspace's assistant (AI-8): a side panel, a bottom sheet under 640
// pixels, with the requests left today (AI-8.5), the drafting actions (AI-8.1), the draft as an
// editable suggestion labelled AI-generated (AI-8.2, AI-8.4), and the way to withdraw the
// agreement (AI-8.3).
export function AssistantPanel({
  assistant,
  drafts,
  onClose,
  returnFocusId,
}: {
  assistant: Assistant;
  drafts: DraftControls;
  onClose: () => void;
  returnFocusId?: string;
}) {
  const { status } = assistant;
  const [withdrawn, setWithdrawn] = useState<string | null>(null);
  const draft = drafts.draft;
  const loading = draft?.phase === "loading";
  const elapsed = useElapsed(loading ? draft.startedAt : null);
  const resets = assistant.limitResetsAt;

  async function withdraw() {
    const ok = await assistant.withdraw();
    setWithdrawn(ok ? "Agreement withdrawn. The assistant will ask again before its next use." : "We couldn’t withdraw your agreement. Try again.");
  }

  return (
    <Dialog title="Assistant" placement="side" onClose={onClose} returnFocusId={returnFocusId}>
      <div className="flex flex-col gap-3">
        {status && status.available && (
          <p data-testid="assistant-quota" className="text-rs-caption text-rs-text-muted">
            {status.remaining} of {status.limit} left today
          </p>
        )}
        {resets && (
          <p role="status" className="rounded-card border border-rs-warning-line bg-rs-warning-soft px-3 py-2.5 text-rs-caption text-rs-warning">
            <strong>Daily assistant limit reached</strong>
            {status ? ` — you’ve used ${status.used} of ${status.limit} requests today` : ""}. Resets at {resetTime(resets)}. Editing and
            compiling still work.
          </p>
        )}
        {!resets && assistant.unavailable && (
          <p role="status" className="rounded-card border border-rs-danger-line bg-rs-danger-soft px-3 py-2.5 text-rs-caption text-rs-danger-strong">
            {assistant.unavailable}
          </p>
        )}
        <div role="group" aria-label="Draft from the main file" className="flex flex-wrap gap-1.5">
          {draftActions.map(([kind, label]) => (
            <button
              key={kind}
              type="button"
              disabled={loading || assistant.disabled}
              onClick={() => void drafts.start(kind)}
              className={rsButtonClass({ variant: "secondary", size: "xs" })}
            >
              {label}
            </button>
          ))}
        </div>
        <p className="text-rs-caption text-rs-text-muted">Drafts are written from the main file. Nothing is put into your document.</p>
        {loading && (
          <p role="status" data-testid="draft-elapsed" className="text-rs-caption">
            Drafting the {kindNames[draft.kind]}… {elapsed} s
          </p>
        )}
        {draft?.phase === "error" && (
          <p role="alert" className="text-rs-caption text-rs-danger-strong">
            {draft.message}
          </p>
        )}
        {draft?.phase === "done" && (
          <p role="status" className="text-rs-caption text-rs-accent-strong">
            {draft.note}
          </p>
        )}
        {draft?.phase === "ready" && <DraftSuggestion drafts={drafts} />}
        {status?.consented && (
          <button
            type="button"
            onClick={() => void withdraw()}
            className="self-start text-rs-caption font-medium text-rs-accent-strong hover:underline focus-visible:shadow-focus focus-visible:outline-none"
          >
            Withdraw agreement
          </button>
        )}
        {withdrawn && (
          <p role="status" className="text-rs-caption text-rs-text-muted">
            {withdrawn}
          </p>
        )}
      </div>
    </Dialog>
  );
}

const fieldLabels: Record<AssistantDraftKind, string> = {
  title: "Suggested title",
  abstract: "Suggested abstract",
  keywords: "Suggested keywords, one a line",
};

// DraftSuggestion is the draft the editor may change before using it (AI-8.2).
function DraftSuggestion({ drafts }: { drafts: DraftControls }) {
  const id = useId();
  const draft = drafts.draft;
  if (draft?.phase !== "ready") return null;
  const kind = draft.draft.kind;
  const accept = drafts.canAccept(kind);
  return (
    <div className="flex flex-col gap-2 rounded-control border border-dashed border-rs-control p-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={id} className="text-rs-caption font-medium">
          {fieldLabels[kind]}
        </label>
        <AiLabel />
      </div>
      <textarea
        id={id}
        value={draft.text}
        onChange={(e) => drafts.edit(e.target.value)}
        rows={kind === "title" ? 2 : kind === "keywords" ? 6 : 10}
        className="w-full rounded-control border border-rs-control bg-rs-surface px-2.5 py-2 text-rs-body leading-rs-body text-rs-text focus-visible:shadow-focus focus-visible:outline-none"
      />
      {kind === "title" && !accept && <p className="text-rs-caption text-rs-text-muted">Only the project owner can change the title.</p>}
      {draft.confirming ? (
        <div role="group" aria-label="Confirm" className="flex flex-col gap-2 rounded-control bg-rs-subtle p-2.5">
          <p className="text-rs-caption">Replace the project’s {kindNames[kind]} with this text?</p>
          <div className="flex flex-wrap gap-2">
            <button type="button" disabled={draft.saving} onClick={() => void drafts.confirmAccept()} className={rsButtonClass({ size: "xs" })}>
              {draft.saving ? "Saving…" : `Replace ${kindNames[kind]}`}
            </button>
            <button type="button" disabled={draft.saving} onClick={drafts.cancelAccept} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
              Cancel
            </button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap gap-2">
          {accept && (
            <button type="button" onClick={drafts.accept} className={rsButtonClass({ size: "xs" })}>
              Accept
            </button>
          )}
          <button type="button" onClick={() => void drafts.copy()} className={rsButtonClass({ variant: "outline", size: "xs" })}>
            Copy
          </button>
          <button type="button" onClick={drafts.reject} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
            Reject
          </button>
        </div>
      )}
      {draft.error && (
        <p role="alert" className="text-rs-caption text-rs-danger">
          {draft.error}
        </p>
      )}
      {draft.note && (
        <p role="status" className="text-rs-caption text-rs-text-muted">
          {draft.note}
        </p>
      )}
    </div>
  );
}
