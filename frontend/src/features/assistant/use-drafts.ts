"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { type Project, updateProject } from "@/features/project/api";

import { type AssistantDraft, type AssistantDraftKind, draftText } from "./api";
import type { Assistant } from "./use-assistant";

export type Draft =
  | { phase: "loading"; kind: AssistantDraftKind; startedAt: number }
  | { phase: "error"; kind: AssistantDraftKind; message: string }
  | {
      phase: "ready";
      draft: AssistantDraft;
      // original is the draft as the assistant wrote it; text is what the editor made of it.
      original: string;
      text: string;
      confirming: boolean;
      saving: boolean;
      error: string | null;
      note: string | null;
    }
  // done: the user accepted, copied or rejected it; the outcome is recorded.
  | { phase: "done"; kind: AssistantDraftKind; note: string };

export type DraftControls = {
  draft: Draft | null;
  // canAccept is whether Accept may write this kind into the project: the abstract for editors
  // and the owner, the title for the owner only (SRS 2.3); keywords are copied.
  canAccept: (kind: AssistantDraftKind) => boolean;
  start: (kind: AssistantDraftKind) => Promise<void>;
  edit: (text: string) => void;
  accept: () => void;
  cancelAccept: () => void;
  confirmAccept: () => Promise<void>;
  copy: () => Promise<void>;
  reject: () => void;
  // settle records rejected for a draft left undecided and clears it, as when the panel closes;
  // a draft still on its way stays.
  settle: () => void;
};

export const kindNames: Record<AssistantDraftKind, string> = { title: "title", abstract: "abstract", keywords: "keywords" };

type Ready = Extract<Draft, { phase: "ready" }>;

const tidy = (s: string) => s.replace(/\r\n/g, "\n").trim();

// outcome is accepted for a draft used as the assistant wrote it, edited for a changed one.
const outcome = (now: Ready) => (tidy(now.text) === tidy(now.original) ? "accepted" : "edited");

// keywordList is the keywords as the editor left them, one a line.
export function keywordList(text: string): string[] {
  return text
    .split("\n")
    .map((k) => k.trim())
    .filter(Boolean);
}

// useDrafts drafts a title, an abstract or keywords from the main file (AI-8.1) and shows each
// as a suggestion the editor accepts, changes or rejects (AI-8.2). Accept changes the project's
// own title or abstract, after a confirm; nothing is ever written into a file.
export function useDrafts(
  projectId: string,
  role: "owner" | "editor",
  assistant: Assistant,
  onProjectChange: (project: Project) => void,
): DraftControls {
  const [draft, setDraft] = useState<Draft | null>(null);
  const latest = useRef(draft);
  useEffect(() => {
    latest.current = draft;
  });
  const { request, report } = assistant;
  const canAccept = useCallback((kind: AssistantDraftKind) => kind === "abstract" || (kind === "title" && role === "owner"), [role]);

  const settle = useCallback(() => {
    const now = latest.current;
    if (!now || now.phase === "loading") return;
    if (now.phase === "ready") report(now.draft.requestId, "rejected");
    latest.current = null;
    setDraft(null);
  }, [report]);

  const start = useCallback(
    async (kind: AssistantDraftKind) => {
      if (latest.current?.phase === "loading") return;
      settle();
      const begun: Draft = { phase: "loading", kind, startedAt: Date.now() };
      latest.current = begun;
      setDraft(begun);
      const res = await request(() => draftText(projectId, kind));
      setDraft((now) => {
        if (now !== begun) return now;
        if (res === null) return null;
        if (!res.ok) return { phase: "error", kind, message: res.message };
        const original = res.data.kind === "keywords" ? (res.data.keywords ?? []).join("\n") : (res.data.text ?? "");
        return { phase: "ready", draft: res.data, original, text: original, confirming: false, saving: false, error: null, note: null };
      });
    },
    [projectId, request, settle],
  );

  const update = useCallback(
    (patch: Partial<Ready>) => setDraft((now) => (now?.phase === "ready" ? { ...now, ...patch } : now)),
    [],
  );
  const edit = useCallback((text: string) => update({ text, note: null, error: null }), [update]);
  const accept = useCallback(() => update({ confirming: true, error: null, note: null }), [update]);
  const cancelAccept = useCallback(() => update({ confirming: false }), [update]);

  const confirmAccept = useCallback(async () => {
    const now = latest.current;
    if (now?.phase !== "ready" || now.saving || !canAccept(now.draft.kind)) return;
    const kind = now.draft.kind;
    const text = tidy(now.text);
    if (!text) {
      update({ confirming: false, error: `The ${kindNames[kind]} is empty.` });
      return;
    }
    update({ saving: true, error: null });
    const res = await updateProject(projectId, kind === "title" ? { title: text } : { abstract: text });
    if (!res.ok) {
      update({ saving: false, confirming: false, error: res.message });
      return;
    }
    report(now.draft.requestId, outcome(now));
    onProjectChange(res.data);
    setDraft({ phase: "done", kind, note: kind === "title" ? "The project’s title was updated." : "The project’s abstract was updated." });
  }, [projectId, canAccept, report, onProjectChange, update]);

  const copy = useCallback(async () => {
    const now = latest.current;
    if (now?.phase !== "ready") return;
    const kind = now.draft.kind;
    const text = kind === "keywords" ? keywordList(now.text).join(", ") : tidy(now.text);
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      update({ error: "We couldn’t copy it. Select the text and copy it yourself." });
      return;
    }
    // Copy is the outcome when Accept cannot be used: keywords, and a title for an editor.
    if (canAccept(kind)) {
      update({ note: "Copied.", error: null });
      return;
    }
    report(now.draft.requestId, outcome(now));
    setDraft({ phase: "done", kind, note: kind === "keywords" ? "Keywords copied." : "Title copied." });
  }, [canAccept, report, update]);

  const reject = useCallback(() => {
    const now = latest.current;
    if (now?.phase !== "ready") return;
    report(now.draft.requestId, "rejected");
    setDraft(null);
  }, [report]);

  return { draft, canAccept, start, edit, accept, cancelAccept, confirmAccept, copy, reject, settle };
}
