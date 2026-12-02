"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { FormError } from "@/components/ui/field";
import { emptyCard } from "@/features/home/cards";

import { getPost, type Post } from "./api";
import { PostCard } from "./post-card";
import { PostSkeleton } from "./post-list";
import { useViewer } from "./use-viewer";

type State =
  | { status: "loading" }
  | { status: "ready"; post: Post }
  | { status: "gone" }
  | { status: "error" };

// PostPage is one post with all its comments (FR-8.2, FR-8.4), where like and comment
// notifications lead. A post the user may not see, or one deleted or removed, is "not
// available", without saying why.
export function PostPage({ postId }: { postId: string }) {
  const viewer = useViewer();
  const [state, setState] = useState<State>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let current = true;
    void getPost(postId).then((res) => {
      if (!current) return;
      if (res.ok) setState({ status: "ready", post: res.data });
      else setState(res.status === 404 ? { status: "gone" } : { status: "error" });
    });
    return () => {
      current = false;
    };
  }, [postId, attempt]);

  const onChange = useCallback((post: Post) => setState({ status: "ready", post }), []);
  const onRemove = useCallback(() => setState({ status: "gone" }), []);

  let body;
  if (state.status === "loading" || !viewer) {
    body = <PostSkeleton />;
  } else if (state.status === "gone") {
    body = (
      <div className={`${emptyCard} flex flex-col items-start gap-2 p-4`}>
        <p className="text-rs-body text-rs-text">This post isn’t available. It may have been deleted.</p>
        <Link href="/home" className={rsButtonClass({ variant: "secondary", size: "sm" })}>
          Go to your feed
        </Link>
      </div>
    );
  } else if (state.status === "error") {
    body = (
      <div className="flex flex-col items-start gap-2">
        <FormError look="rs">We couldn’t load this post.</FormError>
        <button
          type="button"
          onClick={() => {
            setState({ status: "loading" });
            setAttempt((n) => n + 1);
          }}
          className={rsButtonClass({ variant: "secondary", size: "sm" })}
        >
          Try again
        </button>
      </div>
    );
  } else {
    body = <PostCard post={state.post} viewer={viewer} onChange={onChange} onRemove={onRemove} expanded />;
  }

  return (
    <div className="mx-auto flex w-full max-w-[600px] flex-col gap-3">
      <h1 className="sr-only">Post</h1>
      {body}
    </div>
  );
}
