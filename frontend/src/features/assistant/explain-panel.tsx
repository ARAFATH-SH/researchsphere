"use client";

import { rsButtonClass } from "@/components/ui/button";

import { AiLabel } from "./ai-label";
import { diffLines } from "./fix";
import { type Assistant, resetTime, useElapsed } from "./use-assistant";
import type { ExplainControls } from "./use-explain";

// ExplainOffer sits under the first error of a failed compile (AI-7.1, design/screens/
// Workspace.html): it offers a plain-language explanation and counts the seconds while it waits.
export function ExplainOffer({ explain, assistant }: { explain: ExplainControls; assistant: Assistant }) {
  const state = explain.state;
  const loading = state?.phase === "loading";
  const elapsed = useElapsed(loading ? state.startedAt : null);
  const resets = assistant.limitResetsAt;
  return (
    <div className="mt-1.5 flex flex-col gap-1.5 rounded-card border border-rs-violet-line bg-rs-violet-faint px-3 py-2.5 text-rs-caption text-rs-violet-deep">
      <span>Want a plain-language explanation of this error? Usually ready in under 15 seconds.</span>
      <span className="flex flex-wrap items-center gap-1.5">
        <button
          type="button"
          disabled={loading || assistant.disabled}
          onClick={() => void explain.start()}
          className={rsButtonClass({ size: "xs" })}
        >
          Explain this error
        </button>
        {loading && (
          <span role="status" data-testid="explain-elapsed">
            Explaining… {elapsed} s
          </span>
        )}
      </span>
      {resets ? (
        <span>Daily assistant limit reached. Resets at {resetTime(resets)}. Editing and compiling still work.</span>
      ) : (
        assistant.unavailable && <span>{assistant.unavailable}</span>
      )}
    </div>
  );
}

// ExplainPanel shows the explanation, labelled AI-generated (AI-8.4), and the suggested fix as
// the lines it removes and the lines it puts in, applied only when the user chooses (AI-7.3).
export function ExplainPanel({ explain }: { explain: ExplainControls }) {
  const state = explain.state;
  if (!state || state.phase === "loading") return null;
  const fix = state.phase === "done" ? state.result.suggestedFix : null;
  return (
    <section
      aria-labelledby="explain-h"
      className="flex max-h-[40vh] min-h-0 min-w-0 flex-[1_1_380px] flex-col gap-2 overflow-auto border-rs-border px-4 py-3 min-[1024px]:border-l"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h2 id="explain-h" className="m-0 text-rs-lead leading-rs-snug font-medium">
          Explain this error
        </h2>
        {state.phase === "done" && <AiLabel />}
        <button
          type="button"
          onClick={explain.close}
          className="ml-auto h-7 text-rs-caption font-medium text-rs-accent-strong hover:underline focus-visible:shadow-focus focus-visible:outline-none"
        >
          Close
        </button>
      </div>
      {state.phase === "error" ? (
        <p role="alert" className="text-rs-caption text-rs-danger-strong">
          {state.message}
        </p>
      ) : (
        <>
          <p className="text-rs-body leading-rs-body whitespace-pre-line">{state.result.explanation}</p>
          {fix && state.decided !== "dismissed" && (
            <>
              <div
                aria-label={`Suggested fix for ${fix.file}, lines ${fix.fromLine} to ${fix.toLine}`}
                role="group"
                className="overflow-x-auto rounded-control bg-rs-subtle px-2.5 py-2 font-mono text-rs-caption leading-[1.5]"
              >
                <div className="mb-1 text-rs-text-muted">
                  {fix.file}:{fix.fromLine}
                  {fix.toLine !== fix.fromLine ? `–${fix.toLine}` : ""}
                </div>
                <DiffLines original={fix.original} replacement={fix.replacement} />
              </div>
              {state.decided !== "applied" && (
                <div className="flex flex-wrap items-center gap-2">
                  <button type="button" disabled={state.applying} onClick={() => void explain.apply()} className={rsButtonClass({ size: "xs" })}>
                    Apply fix (undoable)
                  </button>
                  <button type="button" disabled={state.applying} onClick={explain.dismiss} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                    Dismiss
                  </button>
                </div>
              )}
            </>
          )}
          {!fix && !state.decided && (
            <div role="group" aria-label="Was this helpful?" className="flex flex-wrap items-center gap-2 text-rs-caption">
              <span>Was this helpful?</span>
              <button type="button" onClick={() => explain.helpful(true)} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                Yes
              </button>
              <button type="button" onClick={() => explain.helpful(false)} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                No
              </button>
            </div>
          )}
          {state.note && (
            <p role="status" className="text-rs-caption text-rs-text-muted">
              {state.note}
            </p>
          )}
        </>
      )}
    </section>
  );
}

function DiffLines({ original, replacement }: { original: string; replacement: string }) {
  const { removed, added } = diffLines({ original, replacement });
  return (
    <>
      {removed.map((line, i) => (
        <div key={`r${i}`} data-testid="fix-removed" className="whitespace-pre text-rs-danger-strong">
          <span className="sr-only">Remove: </span>
          <span aria-hidden="true">- </span>
          {line}
        </div>
      ))}
      {added.map((line, i) => (
        <div key={`a${i}`} data-testid="fix-added" className="whitespace-pre text-rs-accent-strong">
          <span className="sr-only">Add: </span>
          <span aria-hidden="true">+ </span>
          {line}
        </div>
      ))}
    </>
  );
}
