"use client";

import { useEffect, useRef, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { FormError } from "@/components/ui/field";
import type { PdfDocument } from "@/features/project/workspace/compile/pdf/load-pdf";

import { attachmentHref, getAttachmentPdf } from "./api";

// The workspace's pdf.js wrapper (scripting, annotations, forms and XFA off); it and pdf.js load
// only when a PDF is opened.
const loadPdfModule = () => import("@/features/project/workspace/compile/pdf/load-pdf");

// pagesAtOnce is how many pages are drawn before "Show more pages".
const pagesAtOnce = 5;
const pageWidth = 640;

type State = { status: "loading" } | { status: "error"; message: string } | { status: "ready"; doc: PdfDocument };

// PdfViewerDialog shows a post's PDF attachment in the app (FR-8.7): the API streams it with a
// sandboxing policy and the workspace's pdf.js viewer draws its pages on canvases, running
// nothing the document holds. "Download" gets the file itself.
export function PdfViewerDialog({
  postId,
  attachmentId,
  name,
  onClose,
  returnFocusId,
}: {
  postId: string;
  attachmentId: string;
  name: string;
  onClose: () => void;
  returnFocusId?: string;
}) {
  const [state, setState] = useState<State>({ status: "loading" });
  const [shown, setShown] = useState(pagesAtOnce);

  useEffect(() => {
    let current = true;
    let opened: PdfDocument | null = null;
    void (async () => {
      const res = await getAttachmentPdf(postId, attachmentId);
      if (!current) return;
      if (!res.ok) {
        setState({ status: "error", message: res.status === 409 ? "This file is still being checked for viruses." : "We couldn’t open this PDF." });
        return;
      }
      try {
        const { openPdf } = await loadPdfModule();
        const doc = await openPdf(res.data);
        if (!current) {
          void doc.loadingTask.destroy();
          return;
        }
        opened = doc;
        setState({ status: "ready", doc });
      } catch {
        if (current) setState({ status: "error", message: "We couldn’t open this PDF. It may be damaged." });
      }
    })();
    return () => {
      current = false;
      if (opened) void opened.loadingTask.destroy();
    };
  }, [postId, attachmentId]);

  const total = state.status === "ready" ? state.doc.numPages : 0;
  return (
    <Dialog title={name} onClose={onClose} returnFocusId={returnFocusId} placement="side">
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-rs-caption text-rs-text-muted">
            {state.status === "ready" ? `${total} ${total === 1 ? "page" : "pages"}` : "PDF"}
          </span>
          <a href={attachmentHref(postId, attachmentId)} download className={rsButtonClass({ variant: "secondary", size: "xs" })}>
            Download
          </a>
        </div>
        {state.status === "loading" && <p className="text-rs-body text-rs-text-muted">Opening the PDF…</p>}
        {state.status === "error" && <FormError look="rs">{state.message}</FormError>}
        {state.status === "ready" && (
          <>
            <ol aria-label="Pages" className="flex flex-col gap-3">
              {Array.from({ length: Math.min(shown, total) }, (_, i) => (
                <li key={i} className="overflow-hidden rounded-rs-xs border border-rs-border bg-rs-surface">
                  <PdfPage doc={state.doc} pageNumber={i + 1} />
                </li>
              ))}
            </ol>
            {shown < total && (
              <button
                type="button"
                onClick={() => setShown((n) => n + pagesAtOnce)}
                className={rsButtonClass({ variant: "outline", size: "sm" })}
              >
                Show more pages
              </button>
            )}
          </>
        )}
      </div>
    </Dialog>
  );
}

function PdfPage({ doc, pageNumber }: { doc: PdfDocument; pageNumber: number }) {
  const holder = useRef<HTMLDivElement>(null);
  useEffect(() => {
    let current = true;
    let cancel: (() => void) | null = null;
    void loadPdfModule().then(async ({ renderPage }) => {
      if (!current) return;
      const page = await doc.getPage(pageNumber);
      if (!current) return;
      const width = page.getViewport({ scale: 1 }).width;
      const task = renderPage(doc, pageNumber, pageWidth / width, window.devicePixelRatio || 1);
      cancel = task.cancel;
      task.done.then(
        () => {
          if (!current) return;
          task.canvas.style.width = "100%";
          task.canvas.style.height = "auto";
          task.canvas.setAttribute("aria-label", `Page ${pageNumber}`);
          task.canvas.setAttribute("role", "img");
          holder.current?.replaceChildren(task.canvas);
        },
        () => {},
      );
    });
    return () => {
      current = false;
      cancel?.();
    };
  }, [doc, pageNumber]);
  return (
    <div ref={holder} className="min-h-24">
      <span className="sr-only">Page {pageNumber}</span>
    </div>
  );
}
