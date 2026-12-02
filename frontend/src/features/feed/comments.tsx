"use client";

import Link from "next/link";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";

import { Avatar } from "@/components/avatar";
import { rsButtonClass } from "@/components/ui/button";
import { FormError } from "@/components/ui/field";
import { bodyLength } from "@/features/messaging/format";
import { relativeTime } from "@/features/notification/format";
import { ConfirmDialog } from "@/features/project/membership/confirm-dialog";

import {
  type Comment,
  createComment,
  deleteComment,
  type FeedResult,
  listComments,
  maxCommentLength,
  postErrorText,
} from "./api";
import { PostText } from "./post-text";
import { ReportContentDialog } from "./report-dialog";

// latestShown is how many comments a post shows before "View all" (the latest ones).
export const latestShown = 2;

type Loaded = { status: "idle" | "loading" | "error" } | { status: "ready"; items: Comment[] };

// loadAll reads every comment of a post, oldest first, following the pages (50 each).
async function loadAll(postId: string): Promise<FeedResult<Comment[]>> {
  const items: Comment[] = [];
  let cursor: string | undefined;
  for (;;) {
    const res = await listComments(postId, cursor);
    if (!res.ok) return res;
    items.push(...res.data.items);
    if (!res.data.nextCursor) return { ok: true, data: items };
    cursor = res.data.nextCursor;
  }
}

type CommentsProps = {
  postId: string;
  postAuthorId: string;
  viewerId: string;
  viewerName: string;
  viewerPhoto: string | null;
  count: number;
  onCount: (count: number) => void;
  // onGone says the post is no longer there for the viewer (deleted or removed): 404.
  onGone: () => void;
  // expanded shows every comment, as on the post's own page.
  expanded?: boolean;
  inputId: string;
};

// Comments is a post's comments (FR-8.4): the latest 2 with "View all", the others on demand,
// the form to add one (2,000 characters) and Delete on the viewer's own comments and on every
// comment of the viewer's post, asked first. Comments are read once the post is near the screen.
export function Comments({
  postId,
  postAuthorId,
  viewerId,
  viewerName,
  viewerPhoto,
  count,
  onCount,
  onGone,
  expanded = false,
  inputId,
}: CommentsProps) {
  const [loaded, setLoaded] = useState<Loaded>({ status: count > 0 ? "loading" : "idle" });
  const [all, setAll] = useState(expanded);
  const [attempt, setAttempt] = useState(0);
  const root = useRef<HTMLDivElement>(null);
  const [near, setNear] = useState(false);
  const needed = count > 0 && loaded.status !== "ready";

  useEffect(() => {
    if (!needed || near) return;
    const el = root.current;
    if (!el || typeof IntersectionObserver === "undefined") {
      setNear(true);
      return;
    }
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) setNear(true);
    }, { rootMargin: "400px" });
    observer.observe(el);
    return () => observer.disconnect();
  }, [needed, near]);

  useEffect(() => {
    if (!near) return;
    let current = true;
    void loadAll(postId).then((res) => {
      if (!current) return;
      if (res.ok) setLoaded({ status: "ready", items: res.data });
      else if (res.status === 404) onGone();
      else setLoaded({ status: "error" });
    });
    return () => {
      current = false;
    };
    // onGone is the card's; a new one does not mean the comments changed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [postId, near, attempt]);

  const items = loaded.status === "ready" ? loaded.items : [];
  const shown = all ? items : items.slice(-latestShown);
  const hidden = items.length - shown.length;

  function added(comment: Comment) {
    setLoaded({ status: "ready", items: [...items, comment] });
    onCount(count + 1);
  }

  function deleted(commentId: string) {
    setLoaded({ status: "ready", items: items.filter((c) => c.id !== commentId) });
    onCount(Math.max(0, count - 1));
  }

  return (
    <div ref={root} className="flex flex-col gap-2 px-4 pt-1 pb-3">
      {hidden > 0 && (
        <button
          type="button"
          onClick={() => setAll(true)}
          className="self-start rounded-rs-2xs text-rs-caption font-medium text-rs-accent-strong hover:underline focus-visible:shadow-focus focus-visible:outline-none"
        >
          View all {items.length} comments
        </button>
      )}
      {loaded.status === "loading" && near && <p className="text-rs-caption text-rs-text-muted">Loading comments…</p>}
      {loaded.status === "error" && (
        <div className="flex items-center gap-2">
          <span className="text-rs-caption text-rs-danger">We couldn’t load the comments.</span>
          <button
            type="button"
            onClick={() => {
              setLoaded({ status: "loading" });
              setAttempt((n) => n + 1);
            }}
            className="text-rs-caption font-medium text-rs-accent-strong underline"
          >
            Try again
          </button>
        </div>
      )}
      {shown.length > 0 && (
        <ul aria-label="Comments" className="flex flex-col gap-2">
          {shown.map((c) => (
            <CommentItem
              key={c.id}
              comment={c}
              postId={postId}
              byPostAuthor={viewerId === postAuthorId && c.author.userId !== viewerId}
              mine={c.author.userId === viewerId}
              onDeleted={() => deleted(c.id)}
            />
          ))}
        </ul>
      )}
      <CommentForm postId={postId} inputId={inputId} name={viewerName} photo={viewerPhoto} onAdded={added} onGone={onGone} />
    </div>
  );
}

function CommentItem({
  comment,
  postId,
  mine,
  byPostAuthor,
  onDeleted,
}: {
  comment: Comment;
  postId: string;
  mine: boolean;
  byPostAuthor: boolean;
  onDeleted: () => void;
}) {
  const [asking, setAsking] = useState<"delete" | "report" | null>(null);
  const deleteId = useId();
  const reportId = useId();
  const name = comment.author.fullName;
  return (
    <li className="flex gap-2">
      <Avatar name={name} src={comment.author.photoUrl} size="bubble" decorative />
      <div className="min-w-0 flex-1 rounded-rs-md rounded-tl-none bg-rs-subtle px-2.5 py-2">
        <div className="flex items-baseline justify-between gap-2">
          <span className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
            <Link
              href={`/profile/${comment.author.userId}`}
              className="truncate text-rs-caption font-bold text-rs-text no-underline hover:text-rs-accent-strong hover:underline"
            >
              {name}
            </Link>
            <time dateTime={comment.createdAt} className="text-rs-micro text-rs-text-muted">
              {relativeTime(comment.createdAt)}
            </time>
          </span>
          {comment.canDelete ? (
            <button
              id={deleteId}
              type="button"
              onClick={() => setAsking("delete")}
              aria-label={mine ? "Delete your comment" : `Delete ${name}’s comment`}
              className="min-h-6 flex-none text-rs-caption font-medium text-rs-danger hover:underline"
            >
              Delete
            </button>
          ) : (
            <button
              id={reportId}
              type="button"
              onClick={() => setAsking("report")}
              aria-label={`Report ${name}’s comment`}
              className="min-h-6 flex-none text-rs-caption font-medium text-rs-text-muted hover:text-rs-accent-strong hover:underline"
            >
              Report
            </button>
          )}
        </div>
        <PostText body={comment.body} className="mt-0.5 text-rs-body leading-[1.45] text-rs-text" />
      </div>
      {asking === "delete" && (
        <ConfirmDialog
          title="Delete comment?"
          action="Delete"
          destructive
          run={() => deleteComment(postId, comment.id)}
          onDone={onDeleted}
          onClose={() => setAsking(null)}
          returnFocusId={deleteId}
          errorText={(e) => (e.code === "not_found" ? "This comment is already gone." : "We couldn’t delete the comment. Try again.")}
        >
          {byPostAuthor
            ? `${name}’s comment will be removed from your post for everyone.`
            : "Your comment will be removed for everyone."}
        </ConfirmDialog>
      )}
      {asking === "report" && (
        <ReportContentDialog postId={postId} commentId={comment.id} onClose={() => setAsking(null)} returnFocusId={reportId} />
      )}
    </li>
  );
}

function CommentForm({
  postId,
  inputId,
  name,
  photo,
  onAdded,
  onGone,
}: {
  postId: string;
  inputId: string;
  name: string;
  photo: string | null;
  onAdded: (comment: Comment) => void;
  onGone: () => void;
}) {
  const [body, setBody] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const length = bodyLength(body);
  const tooLong = length > maxCommentLength;
  const counterId = useId();

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (length === 0 || tooLong || busy) return;
    setBusy(true);
    setError(null);
    const res = await createComment(postId, body.trim());
    setBusy(false);
    if (res.ok) {
      setBody("");
      onAdded(res.data);
    } else if (res.status === 404) {
      onGone();
    } else {
      setError(postErrorText(res, "comment"));
    }
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-1">
      <div className="flex items-start gap-2">
        <Avatar name={name} src={photo} size="bubble" decorative />
        <label className="min-w-0 flex-1">
          <span className="sr-only">Add a comment</span>
          <textarea
            id={inputId}
            rows={1}
            value={body}
            onChange={(e) => setBody(e.target.value)}
            placeholder="Add a comment… (up to 2,000 characters)"
            aria-invalid={tooLong || undefined}
            aria-describedby={counterId}
            className="block min-h-10 w-full resize-y rounded-[20px] border border-rs-border bg-rs-surface px-3.5 py-2 text-rs-body leading-[1.4] text-rs-text focus-visible:shadow-focus focus-visible:outline-none aria-invalid:border-rs-danger"
          />
        </label>
        {length > 0 && (
          <button type="submit" disabled={busy || tooLong} className={rsButtonClass({ size: "xs" })}>
            Comment
          </button>
        )}
      </div>
      {length > 0 && (
        <span id={counterId} className={`self-end text-rs-micro ${tooLong ? "text-rs-danger" : "text-rs-text-muted"}`}>
          {length.toLocaleString("en-US")} / {maxCommentLength.toLocaleString("en-US")}
        </span>
      )}
      {error && <FormError look="rs">{error}</FormError>}
    </form>
  );
}
