"use client";

import { type FormEvent, useId, useRef, useState } from "react";

import { Avatar } from "@/components/avatar";
import { rsButtonClass } from "@/components/ui/button";
import { FormError } from "@/components/ui/field";
import { bodyLength } from "@/features/messaging/format";

import {
  createPost,
  fileAccept,
  type FeedFailure,
  imageAccept,
  maxPostLength,
  type Post,
  type PostDraft,
  type PostLink,
  postErrorText,
  updatePost,
} from "./api";
import { LinkPicker } from "./link-picker";
import { fileTypeLabel } from "./post-attachments";
import { type Draft, fromAttachment, useAttachments } from "./use-attachments";
import { optimisticPrefix } from "./use-post-list";

export type Author = Post["author"];

type ComposerProps = {
  author: Author;
  // editing is the post being edited (FR-8.5); without it the composer publishes a new post.
  editing?: Post;
  // onOptimistic shows the new post at once; onPosted swaps in the server's copy; onFailed takes
  // the optimistic one away again (FR-8.1). An edit calls only onSaved.
  onOptimistic?: (post: Post) => void;
  onPosted?: (post: Post, optimisticId: string) => void;
  onFailed?: (optimisticId: string) => void;
  onSaved?: (post: Post) => void;
  onCancel?: () => void;
  // heading is shown above the form ("Share an update"); the edit dialog has its own title.
  heading?: boolean;
  autoFocus?: boolean;
};

let optimisticCount = 0;

const pill =
  "inline-flex min-h-9 items-center gap-1.5 rounded-rs-pill border border-rs-control bg-rs-surface px-3 text-rs-caption font-medium text-rs-text hover:bg-rs-subtle focus-visible:shadow-focus focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60";

// Composer writes a post (FR-8.1) or edits one (FR-8.5), as the "Share an update" card of
// design/screens/Home.html: plain text up to 5,000 characters, one link to the author's own
// publication or project, and up to 4 images or one PDF, DOCX, PPTX or XLSX file (FR-8.7),
// sent straight to storage with progress. A sent file waits for its malware scan; the post may
// go out meanwhile, and only its author sees the file until it is clean.
export function Composer({
  author,
  editing,
  onOptimistic,
  onPosted,
  onFailed,
  onSaved,
  onCancel,
  heading = true,
  autoFocus = false,
}: ComposerProps) {
  const [body, setBody] = useState(editing?.body ?? "");
  const [link, setLink] = useState<PostLink | null>(editing?.link ?? null);
  const [picking, setPicking] = useState<PostLink["type"] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const files = useAttachments(editing?.attachments.map(fromAttachment));
  const imageInput = useRef<HTMLInputElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const ids = useId();
  const textId = `${ids}-text`;
  const counterId = `${ids}-counter`;
  const length = bodyLength(body);
  const tooLong = length > maxPostLength;
  const empty = length === 0 && files.drafts.length === 0;
  const hasImages = files.drafts.some((d) => d.kind === "image");
  const hasFile = files.drafts.some((d) => d.kind === "file");
  const blocked = busy || tooLong || empty || files.uploading || files.failed;

  let hint: string | null = null;
  if (files.uploading) hint = "Wait for the uploads to finish.";
  else if (files.failed) hint = "Remove the files that couldn’t be attached.";

  function draft(): PostDraft {
    return {
      body: body.trim(),
      link: link ? { type: link.type, id: link.id } : null,
      attachmentIds: files.ready.map((a) => a.id),
    };
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (blocked) return;
    setError(null);
    const sent = draft();
    if (editing) {
      setBusy(true);
      const res = await updatePost(editing.id, sent);
      setBusy(false);
      if (res.ok) onSaved?.(res.data);
      else setError(failure(res, "edit"));
      return;
    }
    // Shown at once; the server's copy replaces it, or it goes again with the draft restored.
    const optimisticId = `${optimisticPrefix}${++optimisticCount}`;
    const kept = { body, link, drafts: files.drafts };
    onOptimistic?.({
      id: optimisticId,
      author,
      body: sent.body,
      ...(link ? { link } : {}),
      attachments: files.ready,
      likeCount: 0,
      likedByMe: false,
      commentCount: 0,
      edited: false,
      editedAt: null,
      createdAt: new Date().toISOString(),
    });
    setBody("");
    setLink(null);
    files.reset();
    setBusy(true);
    const res = await createPost(sent);
    setBusy(false);
    if (res.ok) {
      onPosted?.(res.data, optimisticId);
      return;
    }
    onFailed?.(optimisticId);
    setBody(kept.body);
    setLink(kept.link);
    files.reset(kept.drafts);
    setError(failure(res, "post"));
  }

  function failure(res: FeedFailure, what: "post" | "edit"): string {
    const text = postErrorText(res, what);
    return what === "post" ? `Your post wasn’t published. ${text}` : `Your changes weren’t saved. ${text}`;
  }

  return (
    <form noValidate onSubmit={submit} aria-labelledby={heading ? `${ids}-heading` : undefined} className="flex flex-col gap-2.5">
      {heading && (
        <h2 id={`${ids}-heading`} className="text-rs-body font-bold">
          Share an update
        </h2>
      )}
      {error && <FormError look="rs">{error}</FormError>}
      <div className="flex gap-2.5">
        <Avatar name={author.fullName} src={author.photoUrl} size="post" decorative />
        <label className="min-w-0 flex-1">
          <span className="sr-only">Post text</span>
          <textarea
            id={textId}
            rows={3}
            value={body}
            autoFocus={autoFocus}
            onChange={(e) => setBody(e.target.value)}
            placeholder="Share an update, a paper or a question…"
            aria-invalid={tooLong || undefined}
            aria-describedby={counterId}
            className="w-full resize-y rounded-rs-md border border-rs-control px-3 py-2.5 text-rs-body leading-[1.4] focus-visible:shadow-focus focus-visible:outline-none aria-invalid:border-rs-danger"
          />
        </label>
      </div>
      <AttachmentDrafts drafts={files.drafts} onRemove={files.remove} />
      {files.notice && (
        <p role="alert" className="text-rs-caption text-rs-danger">
          {files.notice}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {link ? (
          <span className="flex max-w-full items-center gap-1.5 rounded-rs-pill bg-rs-accent-soft py-1.5 pr-1.5 pl-3 text-rs-caption font-medium text-rs-heading">
            <LinkIcon />
            <span className="min-w-0 truncate">
              Linked: {link.title} ({link.type})
            </span>
            <button
              type="button"
              onClick={() => setLink(null)}
              aria-label={`Remove the link to ${link.title}`}
              className="flex size-6 flex-none items-center justify-center rounded-full hover:bg-rs-surface focus-visible:shadow-focus focus-visible:outline-none"
            >
              ×
            </button>
          </span>
        ) : (
          <>
            <button type="button" id={`${ids}-pub`} onClick={() => setPicking("publication")} className={pill}>
              Link publication
            </button>
            <button type="button" id={`${ids}-proj`} onClick={() => setPicking("project")} className={pill}>
              Link project
            </button>
          </>
        )}
        <button type="button" onClick={() => imageInput.current?.click()} disabled={hasFile} className={pill}>
          Add images
        </button>
        <button type="button" onClick={() => fileInput.current?.click()} disabled={hasImages || hasFile} className={pill}>
          Add file
        </button>
        <input
          ref={imageInput}
          type="file"
          accept={imageAccept}
          multiple
          hidden
          data-testid="image-input"
          onChange={(e) => {
            files.add([...(e.target.files ?? [])]);
            e.target.value = "";
          }}
        />
        <input
          ref={fileInput}
          type="file"
          accept={fileAccept}
          hidden
          data-testid="file-input"
          onChange={(e) => {
            files.add([...(e.target.files ?? [])]);
            e.target.value = "";
          }}
        />
        <span id={counterId} className={`ml-auto text-rs-caption ${tooLong ? "text-rs-danger" : "text-rs-text-muted"}`}>
          {length.toLocaleString("en-US")} / {maxPostLength.toLocaleString("en-US")}
        </span>
        {onCancel && (
          <button type="button" onClick={onCancel} className={rsButtonClass({ variant: "secondary", size: "md" })}>
            Cancel
          </button>
        )}
        <button
          type="submit"
          disabled={blocked}
          aria-describedby={hint ? `${ids}-hint` : undefined}
          className="h-10 rounded-rs-pill bg-rs-accent-strong px-5 text-rs-body font-medium text-rs-surface hover:bg-rs-accent-hover focus-visible:shadow-focus focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60"
        >
          {editing ? "Save" : "Post"}
        </button>
      </div>
      {hint && (
        <p id={`${ids}-hint`} className="text-right text-rs-caption text-rs-text-muted">
          {hint}
        </p>
      )}
      {picking && (
        <LinkPicker
          type={picking}
          onPick={(picked) => {
            setLink(picked);
            setPicking(null);
            document.getElementById(textId)?.focus();
          }}
          onClose={() => setPicking(null)}
          returnFocusId={picking === "publication" ? `${ids}-pub` : `${ids}-proj`}
        />
      )}
    </form>
  );
}

function LinkIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
      <path d="M10 14a4 4 0 0 0 6 0l3-3a4 4 0 0 0-6-6l-1 1M14 10a4 4 0 0 0-6 0l-3 3a4 4 0 0 0 6 6l1-1" />
    </svg>
  );
}

function draftStatus(d: Draft): string {
  if (d.error) return d.error;
  if (!d.attachment) return `Uploading… ${Math.round(d.progress * 100)}%`;
  if (d.attachment.status === "pending") return "Checking for viruses…";
  if (d.attachment.status === "clean") return "Ready";
  return "Removed: failed virus check";
}

// AttachmentDrafts is the composer's preview: a grid of image thumbnails or the file's card,
// each with its progress, scan state or error, and a button to remove it.
function AttachmentDrafts({ drafts, onRemove }: { drafts: Draft[]; onRemove: (key: string) => void }) {
  if (drafts.length === 0) return null;
  const images = drafts[0].kind === "image";
  return (
    <ul aria-label="Attachments" className={images ? "grid grid-cols-4 gap-2 max-[480px]:grid-cols-2" : "flex flex-col gap-2"}>
      {drafts.map((d) => {
        const status = draftStatus(d);
        const bad = Boolean(d.error) || d.attachment?.status === "infected" || d.attachment?.status === "failed";
        return (
          <li
            key={d.key}
            className={`relative flex overflow-hidden rounded-rs-md border ${bad ? "border-rs-danger" : "border-rs-border"} bg-rs-subtle ${
              images ? "aspect-square flex-col justify-end" : "items-center gap-3 p-3"
            }`}
          >
            {images && d.preview && (
              // eslint-disable-next-line @next/next/no-img-element -- a local object URL
              <img src={d.preview} alt="" className="absolute inset-0 h-full w-full object-cover" />
            )}
            {!images && (
              <span className="flex min-w-0 flex-1 flex-col">
                <strong className="truncate text-rs-body text-rs-text">{d.name}</strong>
                <span className="text-rs-caption text-rs-text-muted">
                  {d.attachment ? fileTypeLabel(d.attachment.contentType) : "File"}
                </span>
              </span>
            )}
            <span
              role="status"
              className={`relative text-rs-micro font-medium ${images ? "bg-rs-surface/90 px-1.5 py-1" : ""} ${bad ? "text-rs-danger" : "text-rs-text"}`}
            >
              {images && <span className="sr-only">{d.name}: </span>}
              {status}
            </span>
            {!d.attachment && !d.error && (
              <progress
                value={d.progress}
                max={1}
                aria-label={`Uploading ${d.name}`}
                className={`h-1 accent-rs-accent-strong ${images ? "relative w-full" : "w-20"}`}
              />
            )}
            <button
              type="button"
              onClick={() => onRemove(d.key)}
              aria-label={`Remove ${d.name}`}
              className={`flex size-7 flex-none items-center justify-center rounded-full bg-rs-surface text-rs-text shadow-card hover:bg-rs-danger-soft hover:text-rs-danger focus-visible:shadow-focus focus-visible:outline-none ${
                images ? "absolute top-1 right-1" : ""
              }`}
            >
              ×
            </button>
          </li>
        );
      })}
    </ul>
  );
}
