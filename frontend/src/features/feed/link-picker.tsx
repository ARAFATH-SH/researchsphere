"use client";

import { useEffect, useState } from "react";

import { rsButtonClass } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { FormError } from "@/components/ui/field";
import { listMyProjects } from "@/features/project/api";
import { listMyPublications } from "@/features/profile/publications-api";

import type { PostLink } from "./api";

type Choice = { id: string; title: string; detail: string };
type Loaded = { status: "loading" } | { status: "error" } | { status: "ready"; items: Choice[] };

// Publications and projects are read 50 and 20 at a time; a user has at most 300 publications.
const publicationsPage = 50;
const maxPages = 15;

async function loadPublications(): Promise<Choice[] | null> {
  const out: Choice[] = [];
  for (let page = 1; page <= maxPages; page++) {
    const res = await listMyPublications(page, publicationsPage);
    if (!res.ok) return null;
    out.push(
      ...res.data.items.map((p) => ({ id: p.id, title: p.title, detail: [p.venue, p.year].filter(Boolean).join(" · ") })),
    );
    if (page * publicationsPage >= res.data.total) break;
  }
  return out;
}

async function loadProjects(): Promise<Choice[] | null> {
  const out: Choice[] = [];
  for (let page = 1; page <= maxPages; page++) {
    const res = await listMyProjects(page);
    if (!res.ok) return null;
    out.push(...res.data.items.map((p) => ({ id: p.id, title: p.title, detail: p.myRole ? `Project · ${p.myRole}` : "Project" })));
    if (page * res.data.pageSize >= res.data.total) break;
  }
  return out;
}

// LinkPicker lists only the author's own works a post may link to (FR-8.1): the publications
// they confirmed on their profile, or the projects they are a member of. Choosing one closes it.
export function LinkPicker({
  type,
  onPick,
  onClose,
  returnFocusId,
}: {
  type: PostLink["type"];
  onPick: (link: PostLink) => void;
  onClose: () => void;
  returnFocusId?: string;
}) {
  const [loaded, setLoaded] = useState<Loaded>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  const noun = type === "publication" ? "publication" : "project";

  useEffect(() => {
    let current = true;
    void (type === "publication" ? loadPublications() : loadProjects()).then((items) => {
      if (current) setLoaded(items ? { status: "ready", items } : { status: "error" });
    });
    return () => {
      current = false;
    };
  }, [type, attempt]);

  return (
    <Dialog title={`Link a ${noun}`} onClose={onClose} returnFocusId={returnFocusId}>
      <div className="flex flex-col gap-3">
        {loaded.status === "loading" && <p className="text-rs-body text-rs-text-muted">Loading your {noun}s…</p>}
        {loaded.status === "error" && (
          <div className="flex flex-col items-start gap-2">
            <FormError look="rs">We couldn’t load your {noun}s.</FormError>
            <button
              type="button"
              onClick={() => {
                setLoaded({ status: "loading" });
                setAttempt((n) => n + 1);
              }}
              className={rsButtonClass({ variant: "secondary", size: "sm" })}
            >
              Try again
            </button>
          </div>
        )}
        {loaded.status === "ready" && loaded.items.length === 0 && (
          <p className="text-rs-body text-rs-text-muted">
            {type === "publication"
              ? "You have no confirmed publications yet. Add them on your profile."
              : "You aren’t a member of any project yet."}
          </p>
        )}
        {loaded.status === "ready" && loaded.items.length > 0 && (
          <ul aria-label={`Your ${noun}s`} className="flex max-h-[60dvh] flex-col overflow-y-auto">
            {loaded.items.map((item) => (
              <li key={item.id} className="border-b border-rs-divider last:border-b-0">
                <button
                  type="button"
                  onClick={() => onPick({ type, id: item.id, title: item.title })}
                  className="flex w-full flex-col items-start gap-0.5 px-2 py-2.5 text-left hover:bg-rs-accent-soft focus-visible:shadow-focus focus-visible:outline-none"
                >
                  <span className="text-rs-body font-medium text-rs-text">{item.title}</span>
                  {item.detail && <span className="text-rs-caption text-rs-text-muted">{item.detail}</span>}
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Dialog>
  );
}
