"use client";

import Link from "next/link";
import { useEffect, useId, useRef, useState } from "react";

import { Avatar } from "@/components/avatar";
import { Dialog } from "@/components/ui/dialog";
import { relativeTime } from "@/features/notification/format";
import { ConfirmDialog } from "@/features/project/membership/confirm-dialog";

import { deletePost, getPost, linkPreviewImageHref, type LinkPreview, type Post, type PostLink, setLike } from "./api";
import { Comments } from "./comments";
import { Composer } from "./composer";
import { PostAttachments } from "./post-attachments";
import { PostMenu, type PostMenuItem } from "./post-menu";
import { linkRel, PostText } from "./post-text";
import { ReportContentDialog } from "./report-dialog";
import { isOptimistic } from "./use-post-list";

export type Viewer = { id: string; fullName: string; photoUrl: string | null };

// While the author's own post has a file waiting for its scan, the card asks again every 5
// seconds, for up to 2 minutes; after that the next visit shows the outcome.
export const pendingPollMs = 5000;
const pendingPolls = 24;

type PostCardProps = {
  post: Post;
  viewer: Viewer;
  onChange: (post: Post) => void;
  // onRemove takes the post off the page: deleted by its author, or no longer visible (404).
  onRemove: (postId: string) => void;
  // expanded shows every comment, as the post's own page does.
  expanded?: boolean;
  // badge is shown beside the time, such as search's "Related by meaning".
  badge?: string;
};

// PostCard is one post of the feed, a profile or search (FR-8.2 to FR-8.8), as the post card of
// design/screens/Home.html: author, time and "Edited", the text as plain text with its web
// addresses as links (NFR-8.2), the linked publication or project, the images or file, the
// link's preview card, likes and comments, and the "•••" menu (edit and delete for the author,
// report for anyone else). Only Like and Comment are actions: the design's Repost and Send are
// not in the SRS.
export function PostCard({ post, viewer, onChange, onRemove, expanded = false, badge }: PostCardProps) {
  const latest = useRef(post);
  useEffect(() => {
    latest.current = post;
  });
  const [dialog, setDialog] = useState<"edit" | "delete" | "report" | null>(null);
  const [likeError, setLikeError] = useState<string | null>(null);
  const [liking, setLiking] = useState(false);
  const ids = useId();
  const menuId = `${ids}-menu`;
  const commentInputId = `${ids}-comment`;
  const mine = post.author.userId === viewer.id;
  const optimistic = isOptimistic(post);
  const pending = mine && !optimistic && post.attachments.some((a) => a.status === "pending");

  useEffect(() => {
    if (!pending) return;
    let polls = 0;
    let current = true;
    const timer = setInterval(() => {
      polls++;
      if (polls > pendingPolls) {
        clearInterval(timer);
        return;
      }
      void getPost(post.id).then((res) => {
        if (!current) return;
        if (res.ok) onChange({ ...res.data, likeCount: latest.current.likeCount, likedByMe: latest.current.likedByMe });
        else if (res.status === 404) onRemove(post.id);
      });
    }, pendingPollMs);
    return () => {
      current = false;
      clearInterval(timer);
    };
  }, [pending, post.id, onChange, onRemove]);

  async function toggleLike() {
    if (liking || optimistic) return;
    const before = latest.current;
    const liked = !before.likedByMe;
    setLikeError(null);
    setLiking(true);
    onChange({ ...before, likedByMe: liked, likeCount: Math.max(0, before.likeCount + (liked ? 1 : -1)) });
    const res = await setLike(before.id, liked);
    setLiking(false);
    if (res.ok) {
      onChange({ ...latest.current, ...res.data });
    } else if (res.status === 404) {
      onRemove(before.id);
    } else {
      onChange({ ...latest.current, likedByMe: before.likedByMe, likeCount: before.likeCount });
      setLikeError(liked ? "We couldn’t like this post. Try again." : "We couldn’t take back your like. Try again.");
    }
  }

  const items: PostMenuItem[] = mine
    ? [
        { label: "Edit post", onSelect: () => setDialog("edit") },
        { label: "Delete post", danger: true, onSelect: () => setDialog("delete") },
      ]
    : [{ label: "Report post", onSelect: () => setDialog("report") }];

  const label = mine ? "Your post" : `Post by ${post.author.fullName}`;
  return (
    <article aria-label={label} className="relative rounded-card border border-rs-border bg-rs-surface shadow-card">
      <header className="flex items-start gap-2 px-4 pt-3">
        <Link href={`/profile/${post.author.userId}`} tabIndex={-1} aria-hidden="true" className="flex-none">
          <Avatar name={post.author.fullName} src={post.author.photoUrl} size="list" decorative />
        </Link>
        <div className="flex min-w-0 flex-1 flex-col leading-[1.35]">
          <Link
            href={`/profile/${post.author.userId}`}
            className="self-start rounded-rs-2xs text-rs-body font-bold text-rs-text no-underline hover:text-rs-accent-strong hover:underline focus-visible:shadow-focus focus-visible:outline-none"
          >
            {post.author.fullName}
          </Link>
          {post.author.headline && <span className="truncate text-rs-caption text-rs-text-muted">{post.author.headline}</span>}
          <span className="flex flex-wrap items-center gap-1 text-rs-caption text-rs-text-muted">
            {optimistic ? (
              <span role="status">Posting…</span>
            ) : (
              <Link href={`/posts/${post.id}`} className="no-underline hover:text-rs-accent-strong hover:underline">
                <time dateTime={post.createdAt}>{relativeTime(post.createdAt)}</time>
              </Link>
            )}
            {post.edited && <span>· Edited</span>}
            {badge && (
              <span className="ml-1 rounded-full bg-rs-accent-soft px-2 py-0.5 text-rs-micro font-medium text-rs-heading">{badge}</span>
            )}
          </span>
        </div>
        {!optimistic && <PostMenu id={menuId} items={items} />}
      </header>
      {post.body && <PostText body={post.body} className="px-4 pt-2 pb-3 text-rs-body leading-[1.45] text-rs-text" />}
      {!post.body && <div className="h-3" />}
      {post.link && <WorkCard link={post.link} authorId={post.author.userId} />}
      <PostAttachments postId={post.id} attachments={post.attachments} />
      {post.linkPreview && <PreviewCard postId={post.id} preview={post.linkPreview} />}
      <div className="flex items-center justify-between gap-2 px-4 py-2 text-rs-caption text-rs-text-muted">
        <span>
          {post.likeCount === 1 ? "1 like" : `${post.likeCount.toLocaleString("en-US")} likes`}
        </span>
        <span>{post.commentCount === 1 ? "1 comment" : `${post.commentCount.toLocaleString("en-US")} comments`}</span>
      </div>
      <div className="grid grid-cols-2 gap-1 border-t border-rs-border px-2 py-1">
        <button
          type="button"
          aria-pressed={post.likedByMe}
          disabled={optimistic}
          onClick={() => void toggleLike()}
          className="flex min-h-12 items-center justify-center gap-1.5 rounded-rs-xs text-rs-body font-medium text-rs-text-muted hover:bg-rs-accent-soft hover:text-rs-accent-strong focus-visible:shadow-focus focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60 aria-pressed:text-rs-accent-strong"
        >
          <LikeIcon filled={post.likedByMe} />
          Like
        </button>
        <button
          type="button"
          disabled={optimistic}
          onClick={() => document.getElementById(commentInputId)?.focus()}
          className="flex min-h-12 items-center justify-center gap-1.5 rounded-rs-xs text-rs-body font-medium text-rs-text-muted hover:bg-rs-accent-soft hover:text-rs-accent-strong focus-visible:shadow-focus focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60"
        >
          <CommentIcon />
          Comment
        </button>
      </div>
      {likeError && (
        <p role="alert" className="px-4 pb-2 text-rs-caption text-rs-danger">
          {likeError}
        </p>
      )}
      {!optimistic && (
        <Comments
          postId={post.id}
          postAuthorId={post.author.userId}
          viewerId={viewer.id}
          viewerName={viewer.fullName}
          viewerPhoto={viewer.photoUrl}
          count={post.commentCount}
          onCount={(commentCount) => onChange({ ...latest.current, commentCount })}
          onGone={() => onRemove(post.id)}
          expanded={expanded}
          inputId={commentInputId}
        />
      )}
      {dialog === "edit" && (
        <Dialog title="Edit post" onClose={() => setDialog(null)} returnFocusId={menuId}>
          <Composer
            author={post.author}
            editing={post}
            heading={false}
            onCancel={() => setDialog(null)}
            onSaved={(saved) => {
              setDialog(null);
              onChange(saved);
            }}
          />
        </Dialog>
      )}
      {dialog === "delete" && (
        <ConfirmDialog
          title="Delete post?"
          action="Delete"
          destructive
          run={() => deletePost(post.id)}
          onDone={() => onRemove(post.id)}
          onClose={() => setDialog(null)}
          returnFocusId={menuId}
          errorText={(e) => (e.code === "not_found" ? "This post is already gone." : "We couldn’t delete the post. Try again.")}
        >
          Your post, its comments and likes will be removed for everyone. This can’t be undone.
        </ConfirmDialog>
      )}
      {dialog === "report" && <ReportContentDialog postId={post.id} onClose={() => setDialog(null)} returnFocusId={menuId} />}
    </article>
  );
}

// WorkCard is the publication or project the post links to (FR-8.1). A project opens its page;
// a publication, the author's publication list.
function WorkCard({ link, authorId }: { link: PostLink; authorId: string }) {
  const project = link.type === "project";
  return (
    <Link
      href={project ? `/projects/${link.id}` : `/profile/${authorId}/publications`}
      className="flex items-center gap-3 border-y border-rs-border bg-rs-subtle px-4 py-3 text-rs-text no-underline hover:bg-rs-accent-soft focus-visible:shadow-focus focus-visible:outline-none"
    >
      <span className="flex size-16 flex-none items-center justify-center rounded-rs-xs bg-rs-accent-strong text-rs-surface max-[480px]:size-12">
        {project ? <FolderIcon /> : <PaperIcon />}
      </span>
      <span className="flex min-w-0 flex-col">
        <strong className="line-clamp-2 text-rs-body">{link.title}</strong>
        <span className="text-rs-caption text-rs-text-muted">{project ? "Project" : "Publication"}</span>
      </span>
    </Link>
  );
}

function safeHost(url: string): string | null {
  try {
    const u = new URL(url);
    return u.protocol === "http:" || u.protocol === "https:" ? u.hostname : null;
  } catch {
    return null;
  }
}

// PreviewCard is the card of the first web address in the post (FR-8.8). Its text is plain
// text and its image is the copy the server fetched and stored, never loaded from the site.
function PreviewCard({ postId, preview }: { postId: string; preview: LinkPreview }) {
  const host = safeHost(preview.url);
  if (!host) return null;
  return (
    <a
      href={preview.url}
      target="_blank"
      rel={linkRel}
      className="block border-y border-rs-border text-rs-text no-underline hover:bg-rs-subtle focus-visible:shadow-focus focus-visible:outline-none"
    >
      {preview.hasImage && (
        // eslint-disable-next-line @next/next/no-img-element -- the API redirects to storage
        <img src={linkPreviewImageHref(postId)} alt="" loading="lazy" className="block aspect-[1.91] w-full object-cover" />
      )}
      <span className="flex flex-col gap-0.5 bg-rs-subtle px-4 py-2">
        <span className="text-rs-micro text-rs-text-muted uppercase">{preview.siteName || host}</span>
        <strong className="line-clamp-2 text-rs-body">{preview.title}</strong>
        {preview.description && <span className="line-clamp-2 text-rs-caption text-rs-text-muted">{preview.description}</span>}
      </span>
    </a>
  );
}

function LikeIcon({ filled }: { filled: boolean }) {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill={filled ? "currentColor" : "none"} stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M7 10v10H4V10zM7 10l4-7a2 2 0 0 1 2 2v4h6a2 2 0 0 1 2 2l-2 7a2 2 0 0 1-2 2H7" />
    </svg>
  );
}

function CommentIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M4 5h16v11H8l-4 4z" />
    </svg>
  );
}

function FolderIcon() {
  return (
    <svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
    </svg>
  );
}

function PaperIcon() {
  return (
    <svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true">
      <path d="M6 3h9l3 3v15H6z" />
      <path d="M9 9h6M9 13h6M9 17h4" />
    </svg>
  );
}
