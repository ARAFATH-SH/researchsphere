"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import type { FeedResult, Post, PostPage } from "./api";

export type ListStatus = "loading" | "ready" | "error" | "end";

export type PostList = {
  posts: Post[];
  status: ListStatus;
  // loadMore asks for the next page; it does nothing while a page loads or at the end.
  loadMore: () => void;
  // insert puts a post at the top (a new post, or an optimistic one).
  insert: (post: Post) => void;
  // replace swaps a post by its ID, or the optimistic one whose ID is from.
  replace: (post: Post, from?: string) => void;
  remove: (postId: string) => void;
};

// usePostList keeps a list of posts paged by cursor (FR-8.2, FR-8.6): the first page on mount,
// the next on loadMore, newest first. A post the page put in (insert) and a page that brings it
// again appear once. A change of key starts again.
export function usePostList(load: (cursor?: string) => Promise<FeedResult<PostPage>>, key: string): PostList {
  const [posts, setPosts] = useState<Post[]>([]);
  const [status, setStatus] = useState<ListStatus>("loading");
  const cursor = useRef<string | null>(null);
  const busy = useRef(false);
  const generation = useRef(0);
  const loadRef = useRef(load);
  useEffect(() => {
    loadRef.current = load;
  });

  const fetchPage = useCallback((first: boolean) => {
    if (busy.current) return;
    busy.current = true;
    const gen = generation.current;
    void loadRef.current(first ? undefined : (cursor.current ?? undefined)).then((res) => {
      if (gen !== generation.current) return;
      busy.current = false;
      if (!res.ok) {
        setStatus("error");
        return;
      }
      cursor.current = res.data.nextCursor;
      setPosts((shown) => {
        const base = first ? shown.filter((p) => p.id.startsWith(optimisticPrefix)) : shown;
        const known = new Set(base.map((p) => p.id));
        return [...base, ...res.data.items.filter((p) => !known.has(p.id))];
      });
      setStatus(res.data.nextCursor ? "ready" : "end");
    });
  }, []);

  useEffect(() => {
    generation.current += 1;
    busy.current = false;
    cursor.current = null;
    // Starting again for a new key is the effect's job: the list belongs to the key.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setPosts([]);
    setStatus("loading");
    fetchPage(true);
  }, [key, fetchPage]);

  const loadMore = useCallback(() => {
    if (status === "end" || busy.current) return;
    if (status === "error" && posts.length === 0) {
      setStatus("loading");
      fetchPage(true);
      return;
    }
    setStatus("loading");
    fetchPage(false);
  }, [status, posts.length, fetchPage]);

  const insert = useCallback((post: Post) => setPosts((shown) => [post, ...shown.filter((p) => p.id !== post.id)]), []);
  const replace = useCallback(
    (post: Post, from?: string) =>
      setPosts((shown) => {
        const at = shown.findIndex((p) => p.id === (from ?? post.id));
        if (at < 0) return shown;
        const next = shown.filter((p, i) => i === at || p.id !== post.id);
        return next.map((p) => (p.id === (from ?? post.id) ? post : p));
      }),
    [],
  );
  const remove = useCallback((postId: string) => setPosts((shown) => shown.filter((p) => p.id !== postId)), []);

  return { posts, status, loadMore, insert, replace, remove };
}

// optimisticPrefix marks the ID of a post shown before the server confirmed it.
export const optimisticPrefix = "pending-";

export function isOptimistic(post: Post): boolean {
  return post.id.startsWith(optimisticPrefix);
}
