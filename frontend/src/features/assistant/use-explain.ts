"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { type AssistantExplanation, type AssistantFix, explainError } from "./api";
import type { Assistant } from "./use-assistant";

// FixResult is what became of an "Apply fix": applied as one edit, refused because the lines
// changed since the compile (stale), because the member cannot edit the file now (readOnly),
// because the file is gone (missing), or because it did not open (notOpened).
export type FixResult = "applied" | "stale" | "readOnly" | "missing" | "notOpened";

export type Explain =
  | { phase: "loading"; compileId: string; startedAt: number }
  | { phase: "error"; compileId: string; message: string }
  | {
      phase: "done";
      compileId: string;
      result: AssistantExplanation;
      // decided is set once the user applied or dismissed the fix, or said whether it helped;
      // the outcome is then recorded (AI-8.6).
      decided: "applied" | "dismissed" | "helpful" | "unhelpful" | null;
      applying: boolean;
      note: string | null;
    };

export type ExplainControls = {
  // state is the explanation of compileId's first error, or null.
  state: Explain | null;
  start: () => Promise<void>;
  apply: () => Promise<void>;
  dismiss: () => void;
  helpful: (yes: boolean) => void;
  close: () => void;
};

const noteFor = (result: Exclude<FixResult, "applied">, fix: AssistantFix): string =>
  result === "stale"
    ? `The lines changed since this compile, so the fix was not applied. Compile again for a new suggestion.`
    : result === "readOnly"
      ? `You can’t edit ${fix.file} right now, so the fix was not applied.`
      : result === "missing"
        ? `${fix.file} no longer exists in this project.`
        : `We couldn’t open ${fix.file}, so the fix was not applied. Try again.`;

// useExplain asks the assistant to explain the first error of a finished compile (AI-7.1), and
// applies its suggested fix only when the user chooses (AI-7.3). With a fix, Apply records
// accepted and Dismiss rejected; without one, "Was this helpful?" does.
export function useExplain(
  projectId: string,
  compileId: string | null,
  assistant: Assistant,
  applyFix: (fix: AssistantFix) => Promise<FixResult>,
): ExplainControls {
  const [explain, setExplain] = useState<Explain | null>(null);
  const latest = useRef(explain);
  useEffect(() => {
    latest.current = explain;
  });
  const { request, report } = assistant;

  const start = useCallback(async () => {
    if (!compileId || latest.current?.phase === "loading") return;
    const begun: Explain = { phase: "loading", compileId, startedAt: Date.now() };
    latest.current = begun;
    setExplain(begun);
    const res = await request(() => explainError(projectId, compileId));
    setExplain((now) => {
      if (now !== begun) return now;
      if (res === null) return null;
      if (!res.ok) return { phase: "error", compileId, message: res.message };
      return { phase: "done", compileId, result: res.data, decided: null, applying: false, note: null };
    });
  }, [projectId, compileId, request]);

  const apply = useCallback(async () => {
    const now = latest.current;
    const fix = now?.phase === "done" ? now.result.suggestedFix : null;
    if (now?.phase !== "done" || !fix || now.decided || now.applying) return;
    const applying = { ...now, applying: true, note: null };
    latest.current = applying;
    setExplain(applying);
    const result = await applyFix(fix);
    if (result === "applied") report(now.result.requestId, "accepted");
    setExplain((cur) =>
      cur?.phase === "done" && cur.result.requestId === now.result.requestId
        ? result === "applied"
          ? { ...cur, applying: false, decided: "applied", note: "Fix applied. Undo (Ctrl+Z) takes it back." }
          : { ...cur, applying: false, note: noteFor(result, fix) }
        : cur,
    );
  }, [applyFix, report]);

  const dismiss = useCallback(() => {
    const now = latest.current;
    if (now?.phase !== "done" || now.decided || now.applying) return;
    report(now.result.requestId, "rejected");
    setExplain({ ...now, decided: "dismissed", note: null });
  }, [report]);

  const helpful = useCallback(
    (yes: boolean) => {
      const now = latest.current;
      if (now?.phase !== "done" || now.decided || now.result.suggestedFix) return;
      report(now.result.requestId, yes ? "accepted" : "rejected");
      setExplain({ ...now, decided: yes ? "helpful" : "unhelpful", note: "Thanks for telling us." });
    },
    [report],
  );

  // close hides the explanation; a fix neither applied nor dismissed counts as rejected.
  const close = useCallback(() => {
    const now = latest.current;
    if (now?.phase === "done" && now.result.suggestedFix && !now.decided && !now.applying) report(now.result.requestId, "rejected");
    if (now?.phase === "loading") return;
    latest.current = null;
    setExplain(null);
  }, [report]);

  const state = explain && explain.compileId === compileId ? explain : null;
  return { state, start, apply, dismiss, helpful, close };
}
