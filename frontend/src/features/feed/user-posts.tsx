"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";

import { emptyCard } from "@/features/home/cards";
import { relativeTime } from "@/features/notification/format";
import { SectionCard } from "@/features/profile/profile-sections";

import { listUserPosts, type Post } from "./api";
import { PostList } from "./post-list";
import { usePostList } from "./use-post-list";
import { useViewer } from "./use-viewer";

// activityShown is how many posts the profile's Activity card lists.
export const activityShown = 2;
const snippetLength = 160;

// snippet is the start of a post's text for the Activity card, cut at a word, as plain text.
export function snippet(post: Post): string {
  const text = post.body.replace(/\s+/g, " ").trim();
  if (!text) {
    const n = post.attachments.length;
    if (n === 0) return post.link ? `Shared “${post.link.title}”` : "";
    return post.attachments[0].kind === "image" ? `Shared ${n === 1 ? "an image" : `${n} images`}` : `Shared ${post.attachments[0].name}`;
  }
  if ([...text].length <= snippetLength) return text;
  const cut = [...text].slice(0, snippetLength).join("");
  const space = cut.lastIndexOf(" ");
  return `${(space > snippetLength / 2 ? cut.slice(0, space) : cut).trimEnd()}…`;
}

// postedWhen words relativeTime for "Posted …": "Posted 2 h ago", "Posted yesterday",
// "Posted on 3 Mar".
export function postedWhen(iso: string, now = new Date()): string {
  const t = relativeTime(iso, now);
  if (t === "Just now" || t === "Yesterday") return `Posted ${t.toLowerCase()}`;
  return t.endsWith(" ago") ? `Posted ${t}` : `Posted on ${t}`;
}

function counts(post: Post): string {
  const likes = post.likeCount === 1 ? "1 like" : `${post.likeCount} likes`;
  const comments = post.commentCount === 1 ? "1 comment" : `${post.commentCount} comments`;
  return `${likes} · ${comments}`;
}

type Loaded = { status: "loading" } | { status: "error" } | { status: "ready"; posts: Post[] };

// ActivitySection is the profile's Activity card (FR-8.6, design/screens/Profile.html): the
// user's latest 2 posts as short lines (when, the start of the text, likes and comments), each
// opening the post, and "Show all posts". Posts are seen only by the user and their connections;
// anyone else gets none, so on another user's profile an empty card is left out, as other empty
// sections are.
export function ActivitySection({ userId, own = false }: { userId: string; own?: boolean }) {
  const [loaded, setLoaded] = useState<Loaded>({ status: "loading" });

  useEffect(() => {
    let current = true;
    void listUserPosts(userId).then((res) => {
      if (current) setLoaded(res.ok ? { status: "ready", posts: res.data.items } : { status: "error" });
    });
    return () => {
      current = false;
    };
  }, [userId]);

  if (loaded.status !== "ready") return null;
  const posts = loaded.posts.slice(0, activityShown);
  if (posts.length === 0) {
    if (!own) return null;
    return (
      <SectionCard title="Activity" empty>
        <p className="text-rs-body text-rs-text-muted">
          You haven’t posted yet.{" "}
          <Link href="/home" className="font-medium text-rs-accent-strong underline">
            Share an update
          </Link>
        </p>
      </SectionCard>
    );
  }
  return (
    <SectionCard title="Activity">
      <ul aria-label="Latest posts" className="flex flex-col gap-2.5">
        {posts.map((post) => (
          <li key={post.id} className="border-t border-rs-divider pt-2.5">
            <Link href={`/posts/${post.id}`} className="group flex flex-col text-rs-text no-underline focus-visible:shadow-focus focus-visible:outline-none">
              <span className="text-rs-caption text-rs-text-muted">{postedWhen(post.createdAt)}</span>
              <span className="mt-0.5 text-rs-body break-words group-hover:text-rs-accent-strong group-hover:underline">
                {snippet(post)}
              </span>
              <span className="text-rs-caption text-rs-text-muted">{counts(post)}</span>
            </Link>
          </li>
        ))}
      </ul>
      <Link href={`/profile/${userId}/posts`} className="self-start text-rs-body font-medium text-rs-accent-strong hover:underline">
        Show all posts
      </Link>
    </SectionCard>
  );
}

// UserPostsPage is all of a user's posts as full post cards, newest first, loading more as the
// end comes near (FR-8.6). Someone who is not the user or a connection sees none.
export function UserPostsPage({ userId }: { userId: string }) {
  const viewer = useViewer();
  const load = useCallback((cursor?: string) => listUserPosts(userId, cursor), [userId]);
  const list = usePostList(load, userId);
  const own = viewer?.id === userId;
  return (
    <div className="mx-auto flex w-full max-w-[600px] flex-col gap-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h1 className="text-rs-title-sm font-medium text-rs-text">{own ? "Your posts" : "Posts"}</h1>
        <Link href={`/profile/${userId}`} className="text-rs-body font-medium text-rs-accent-strong hover:underline">
          Back to profile
        </Link>
      </div>
      {viewer && (
        <PostList
          list={list}
          viewer={viewer}
          label="Posts"
          empty={
            <p className={`${emptyCard} p-4 text-rs-body text-rs-text`}>
              {own ? "You haven’t posted yet." : "No posts to show. Only the author’s connections see their posts."}
            </p>
          }
        />
      )}
    </div>
  );
}
