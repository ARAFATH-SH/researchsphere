"use client";

import { type KeyboardEvent, useId, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";

import { attachmentHref, formatBytes, type PostAttachment } from "./api";
import { PdfViewerDialog } from "./pdf-viewer-dialog";

const typeLabels: Record<string, string> = {
  "application/pdf": "PDF",
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document": "Word document",
  "application/vnd.openxmlformats-officedocument.presentationml.presentation": "PowerPoint presentation",
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": "Excel spreadsheet",
};

// fileTypeLabel names a file's type for people: "PDF", "Word document" …
export function fileTypeLabel(contentType: string): string {
  return typeLabels[contentType] ?? "File";
}

// PostAttachments shows a post's images as a grid that opens a lightbox, or its one file as a
// card (FR-8.7). The API lists an attachment that is not clean only to the post's author
// (docs/decisions.md, 2026-12-03); the author sees it as "Checking for viruses…" or "Removed:
// failed virus check" in its place.
export function PostAttachments({ postId, attachments }: { postId: string; attachments: PostAttachment[] }) {
  if (attachments.length === 0) return null;
  const images = attachments.filter((a) => a.kind === "image");
  if (images.length > 0) return <ImageGrid postId={postId} images={images} />;
  return <FileCard postId={postId} file={attachments[0]} />;
}

function NotReady({ attachment, compact = false }: { attachment: PostAttachment; compact?: boolean }) {
  const pending = attachment.status === "pending";
  return (
    <div
      role="status"
      className={`flex h-full w-full flex-col items-center justify-center gap-1 bg-rs-subtle px-3 text-center ${compact ? "min-h-24" : "min-h-32"}`}
    >
      <span className={`text-rs-caption font-medium ${pending ? "text-rs-text" : "text-rs-danger"}`}>
        {pending ? "Checking for viruses…" : "Removed: failed virus check"}
      </span>
      <span className="max-w-full truncate text-rs-micro text-rs-text-muted">{attachment.name}</span>
      {pending && <span className="text-rs-micro text-rs-text-muted">Only you see it until the check is done.</span>}
    </div>
  );
}

const gridLayout: Record<number, string> = {
  1: "grid-cols-1",
  2: "grid-cols-2",
  3: "grid-cols-2 [&>*:first-child]:row-span-2",
  4: "grid-cols-2",
};

function ImageGrid({ postId, images }: { postId: string; images: PostAttachment[] }) {
  const [open, setOpen] = useState<number | null>(null);
  const baseId = useId();
  const clean = images.filter((a) => a.status === "clean");
  const single = images.length === 1 ? images[0] : null;
  // One image keeps its own shape, between a wide 1.91:1 and a square.
  const ratio = single?.width && single.height ? Math.min(Math.max(single.width / single.height, 1), 1.91) : null;
  return (
    <>
      <ul
        aria-label={images.length === 1 ? "Image" : `${images.length} images`}
        className={`grid gap-0.5 border-y border-rs-border bg-rs-border ${gridLayout[images.length] ?? "grid-cols-2"}`}
      >
        {images.map((image, i) => (
          <li
            key={image.id}
            className="relative min-w-0 overflow-hidden bg-rs-subtle"
            style={{ aspectRatio: single ? (ratio ? String(ratio) : "1.91") : images.length === 3 && i === 0 ? undefined : "1" }}
          >
            {image.status === "clean" ? (
              <button
                type="button"
                id={`${baseId}-${i}`}
                onClick={() => setOpen(clean.indexOf(image))}
                aria-label={`Open image ${i + 1} of ${images.length}: ${image.name}`}
                className="block h-full w-full focus-visible:shadow-focus focus-visible:outline-none"
              >
                {/* eslint-disable-next-line @next/next/no-img-element -- the API redirects to storage */}
                <img
                  src={attachmentHref(postId, image.id, "display")}
                  alt=""
                  loading="lazy"
                  className="h-full w-full object-cover"
                />
              </button>
            ) : (
              <NotReady attachment={image} compact={images.length > 1} />
            )}
          </li>
        ))}
      </ul>
      {open !== null && clean[open] && (
        <Lightbox
          postId={postId}
          images={clean}
          index={open}
          onIndex={setOpen}
          onClose={() => setOpen(null)}
          returnFocusId={`${baseId}-${images.indexOf(clean[open])}`}
        />
      )}
    </>
  );
}

// Lightbox shows one image of a post at a time over the page: the arrow keys and the
// Previous and Next buttons move between them, Escape closes.
function Lightbox({
  postId,
  images,
  index,
  onIndex,
  onClose,
  returnFocusId,
}: {
  postId: string;
  images: PostAttachment[];
  index: number;
  onIndex: (i: number) => void;
  onClose: () => void;
  returnFocusId: string;
}) {
  const image = images[index];
  const many = images.length > 1;
  const go = (step: number) => onIndex((index + step + images.length) % images.length);
  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (!many) return;
    if (event.key === "ArrowRight") go(1);
    else if (event.key === "ArrowLeft") go(-1);
    else return;
    event.preventDefault();
  }
  return (
    <Dialog title={many ? `Image ${index + 1} of ${images.length}` : "Image"} onClose={onClose} returnFocusId={returnFocusId}>
      <div onKeyDown={onKeyDown} className="flex flex-col gap-3">
        <div className="flex items-center justify-center bg-rs-subtle">
          {/* eslint-disable-next-line @next/next/no-img-element -- the API redirects to storage */}
          <img
            src={attachmentHref(postId, image.id, "display")}
            alt={image.name}
            className="max-h-[70dvh] w-auto max-w-full object-contain"
          />
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="min-w-0 truncate text-rs-caption text-rs-text-muted">{image.name}</span>
          <div className="flex flex-wrap gap-2">
            {many && (
              <>
                <button type="button" onClick={() => go(-1)} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                  Previous
                </button>
                <button type="button" onClick={() => go(1)} className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                  Next
                </button>
              </>
            )}
            <a href={attachmentHref(postId, image.id)} download className={rsButtonClass({ variant: "outline", size: "xs" })}>
              Download original
            </a>
          </div>
        </div>
      </div>
    </Dialog>
  );
}

function FileIcon() {
  return (
    <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M6 3h8l4 4v14H6z" />
      <path d="M14 3v4h4" />
    </svg>
  );
}

// FileCard is a post's one file: a PDF opens in the in-app viewer; a Word, PowerPoint or
// Excel file only downloads, never opens in the browser.
function FileCard({ postId, file }: { postId: string; file: PostAttachment }) {
  const [viewing, setViewing] = useState(false);
  const openId = useId();
  if (file.status !== "clean") {
    return (
      <div className="border-y border-rs-border">
        <NotReady attachment={file} compact />
      </div>
    );
  }
  const pdf = file.contentType === "application/pdf";
  return (
    <div className="flex items-center gap-3 border-y border-rs-border bg-rs-subtle px-4 py-3">
      <span className="flex size-12 flex-none items-center justify-center rounded-rs-xs bg-rs-accent-strong text-rs-surface">
        <FileIcon />
      </span>
      <span className="flex min-w-0 flex-1 flex-col">
        <strong className="truncate text-rs-body text-rs-text">{file.name}</strong>
        <span className="text-rs-caption text-rs-text-muted">
          {fileTypeLabel(file.contentType)} · {formatBytes(file.size)}
        </span>
      </span>
      {pdf ? (
        <button type="button" id={openId} onClick={() => setViewing(true)} className={rsButtonClass({ variant: "outline", size: "xs" })}>
          Open
        </button>
      ) : (
        <a href={attachmentHref(postId, file.id)} download className={rsButtonClass({ variant: "outline", size: "xs" })}>
          Download
        </a>
      )}
      {viewing && (
        <PdfViewerDialog
          postId={postId}
          attachmentId={file.id}
          name={file.name}
          onClose={() => setViewing(false)}
          returnFocusId={openId}
        />
      )}
    </div>
  );
}
