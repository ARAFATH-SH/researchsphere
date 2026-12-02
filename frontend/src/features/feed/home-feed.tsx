"use client";

import { useCallback, useState, useSyncExternalStore } from "react";

import { Avatar } from "@/components/avatar";
import { Dialog } from "@/components/ui/dialog";
import { homeCard } from "@/features/home/cards";
import { EmptyFeed } from "@/features/home/empty-feed";

import { getFeed, type Post } from "./api";
import { Composer } from "./composer";
import { PostList, PostSkeleton } from "./post-list";
import { usePostList } from "./use-post-list";
import { useViewer } from "./use-viewer";

const phoneQuery = "(max-width: 640px)";

function subscribe(listener: () => void): () => void {
  const media = window.matchMedia?.(phoneQuery);
  media?.addEventListener("change", listener);
  return () => media?.removeEventListener("change", listener);
}

// useIsPhone is true under 641px, where the composer opens full screen (Home_m.html).
export function useIsPhone(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => window.matchMedia?.(phoneQuery).matches ?? false,
    () => false,
  );
}

// HomeFeed is the centre column of design/screens/Home.html: the composer, then the posts of
// the user and their connections, newest first (FR-8.1, FR-8.2). A new post shows at the top at
// once and is replaced by the server's copy, or taken away again if it is refused. Under 641px
// the composer is a "Share an update" button that opens it full screen.
export function HomeFeed() {
  const viewer = useViewer();
  const list = usePostList(getFeed, "feed");
  const phone = useIsPhone();
  const [composing, setComposing] = useState(false);
  const { insert, replace, remove } = list;

  // On a phone the full-screen composer stays open until the server has the post, so a
  // refused post keeps its draft and says why.
  const onOptimistic = useCallback((post: Post) => insert(post), [insert]);
  const onPosted = useCallback(
    (post: Post, from: string) => {
      replace(post, from);
      setComposing(false);
    },
    [replace],
  );
  const onFailed = useCallback((id: string) => remove(id), [remove]);

  if (!viewer) return <PostSkeleton />;

  const composer = (
    <Composer
      author={viewer.author}
      onOptimistic={onOptimistic}
      onPosted={onPosted}
      onFailed={onFailed}
      heading={!phone}
      autoFocus={phone}
    />
  );

  return (
    <>
      {phone ? (
        <button
          type="button"
          onClick={() => setComposing(true)}
          className={`${homeCard} flex w-full items-center gap-2.5 p-3 text-left focus-visible:shadow-focus focus-visible:outline-none`}
        >
          <Avatar name={viewer.fullName} src={viewer.photoUrl} size="post" decorative />
          <span className="flex min-h-11 flex-1 items-center rounded-rs-pill border border-rs-control px-4 text-rs-body text-rs-text-muted">
            Share an update
          </span>
        </button>
      ) : (
        <section className={`${homeCard} p-4`}>{composer}</section>
      )}
      {phone && composing && (
        <Dialog title="Share an update" placement="full" onClose={() => setComposing(false)}>
          {composer}
        </Dialog>
      )}
      <div className="flex items-center gap-2 text-rs-caption text-rs-text-muted">
        <span aria-hidden="true" className="h-px flex-1 bg-rs-border" />
        Posts from you and your connections · newest first
      </div>
      <PostList list={list} viewer={viewer} label="Posts" empty={<EmptyFeed />} />
    </>
  );
}
