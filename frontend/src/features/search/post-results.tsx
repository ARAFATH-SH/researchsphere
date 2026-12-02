"use client";

import { useState } from "react";

import { type Post, type PostSearchPage, type PostSearchResult } from "@/features/feed/api";
import { PostCard } from "@/features/feed/post-card";
import { useViewer } from "@/features/feed/use-viewer";
import { emptyCard, homeCard } from "@/features/home/cards";

import type { SearchState } from "./search-params";
import { lastPage, Pages } from "./search-results";

// PostResults is one page of posts found (AI-5.3) on the Posts tab of design/screens/Search.html:
// a count line, the same post card as the feed (a result found only by meaning says so), and the
// page links. Only posts the user may see are ever found.
export function PostResults({ search, result }: { search: SearchState; result: PostSearchPage }) {
  const viewer = useViewer();
  // A like, a comment or an edit changes the card here; a delete or a post gone takes it away.
  const [changed, setChanged] = useState<{ page: PostSearchPage; posts: Map<string, Post | null> }>({
    page: result,
    posts: new Map(),
  });
  const edits = changed.page === result ? changed.posts : new Map<string, Post | null>();
  const set = (id: string, post: Post | null) =>
    setChanged((c) => ({ page: result, posts: new Map(c.page === result ? c.posts : []).set(id, post) }));

  const last = lastPage(result);
  const posts = result.total === 1 ? "1 post" : `${result.total} posts`;
  const items = result.items.flatMap((item): { item: PostSearchResult; post: Post }[] => {
    const edit = edits.get(item.id);
    if (edit === null) return [];
    return [{ item, post: edit ?? item }];
  });
  return (
    <div className="flex flex-col gap-3">
      <p className={`${homeCard} px-4 py-3 text-rs-body text-rs-text-muted`}>
        {posts} · page {result.page} of {last}
      </p>
      {viewer && (
        <ul aria-label="Posts" className="flex flex-col gap-3">
          {items.map(({ item, post }) => (
            <li key={item.id}>
              <PostCard
                post={post}
                viewer={viewer}
                badge={item.matchedOn === "meaning" ? "Related by meaning" : undefined}
                onChange={(p) => set(item.id, p)}
                onRemove={() => set(item.id, null)}
              />
            </li>
          ))}
        </ul>
      )}
      {last > 1 && (
        <div className={homeCard}>
          <Pages search={search} page={result.page} last={last} />
        </div>
      )}
    </div>
  );
}

// PostNoResults is the Posts tab's empty state.
export function PostNoResults({ q, mode }: { q: string; mode: PostSearchPage["mode"] }) {
  return (
    <div className={`${emptyCard} flex flex-col items-start gap-1.5 px-4 py-3.5`}>
      <h2 className="text-rs-lead leading-rs-snug font-medium text-rs-text">
        {mode === "hybrid" ? "No posts found." : `No posts match “${q}”.`}
      </h2>
      <p className="text-rs-body text-rs-text-muted">
        {mode === "hybrid"
          ? "Try describing it in different words. Only posts by you and your connections are searched."
          : "Try other words, or search by meaning. Only posts by you and your connections are searched."}
      </p>
    </div>
  );
}
