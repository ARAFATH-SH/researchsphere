"use client";

import { type ReactNode, useEffect, useRef } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { FormError } from "@/components/ui/field";
import { homeCard } from "@/features/home/cards";

import { PostCard, type Viewer } from "./post-card";
import type { PostList as List } from "./use-post-list";

// PostList shows a list of posts newest first and loads the next page as the end comes near
// the screen (FR-8.2, FR-8.6); the design's "Show more posts" button does the same for anyone
// who gets there first or uses the keyboard. empty is what an empty list says.
export function PostList({ list, viewer, empty, label }: { list: List; viewer: Viewer; empty: ReactNode; label: string }) {
  const end = useRef<HTMLDivElement>(null);
  const { status, loadMore } = list;

  useEffect(() => {
    const el = end.current;
    if (!el || status !== "ready" || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) loadMore();
    }, { rootMargin: "600px" });
    observer.observe(el);
    return () => observer.disconnect();
  }, [status, loadMore]);

  if (list.posts.length === 0) {
    if (status === "loading") return <PostSkeleton />;
    if (status === "error") return <LoadError onRetry={loadMore} />;
    return <>{empty}</>;
  }

  return (
    <>
      <ul aria-label={label} className="flex flex-col gap-3">
        {list.posts.map((post) => (
          <li key={post.id}>
            <PostCard post={post} viewer={viewer} onChange={list.replace} onRemove={list.remove} />
          </li>
        ))}
      </ul>
      <div ref={end} />
      {status === "ready" && (
        <button type="button" onClick={loadMore} className={rsButtonClass({ variant: "outline", size: "md", full: true })}>
          Show more posts
        </button>
      )}
      {status === "loading" && (
        <p role="status" className="text-center text-rs-caption text-rs-text-muted">
          Loading more posts…
        </p>
      )}
      {status === "error" && <LoadError onRetry={loadMore} more />}
    </>
  );
}

function LoadError({ onRetry, more = false }: { onRetry: () => void; more?: boolean }) {
  return (
    <div className="flex flex-col items-start gap-2">
      <FormError look="rs">{more ? "We couldn’t load more posts." : "We couldn’t load the posts."}</FormError>
      <button type="button" onClick={onRetry} className={rsButtonClass({ variant: "secondary", size: "sm" })}>
        Try again
      </button>
    </div>
  );
}

export function PostSkeleton() {
  return (
    <div role="status" aria-label="Loading posts" className={`${homeCard} flex flex-col gap-3 p-4`}>
      <div className="flex gap-2">
        <span className="size-12 rounded-full bg-rs-subtle" />
        <span className="flex flex-1 flex-col gap-2 pt-1">
          <span className="h-3 w-1/3 rounded bg-rs-subtle" />
          <span className="h-3 w-1/2 rounded bg-rs-subtle" />
        </span>
      </div>
      <span className="h-3 w-full rounded bg-rs-subtle" />
      <span className="h-3 w-4/5 rounded bg-rs-subtle" />
    </div>
  );
}
