"use client";

import Link from "next/link";
import { useEffect, useState } from "react";

import { SectionCard } from "@/components/section-layout";
import { rsButtonClass } from "@/components/ui/button";
import { chipClass } from "@/components/ui/chip";
import { FormError } from "@/components/ui/field";
import { PageNav } from "@/components/ui/page-nav";
import { relativeTime } from "@/features/notification/format";

import { ActionDialog } from "./action-dialog";
import { listPostReports, type PostReport, type PostReportPage, type ReportStatus } from "./api";
import { outcomeLabels, reasonLabels } from "./format";

type State = { status: "loading" } | { status: "error"; message: string } | { status: "loaded"; data: PostReportPage };

const tabs: { id: ReportStatus; label: string }[] = [
  { id: "open", label: "Open" },
  { id: "resolved", label: "Resolved" },
];

// AdminPostReports is the admin page's card of reported posts and comments (FR-15.2), one
// report a row: who reported whose post or comment, the reason and when. Review opens the item
// with its text, where it can be removed; an open report can be dismissed here.
export function AdminPostReports() {
  const [query, setQuery] = useState<{ status: ReportStatus; page: number; attempt: number }>({
    status: "open",
    page: 1,
    attempt: 0,
  });
  const [state, setState] = useState<State>({ status: "loading" });
  const [dismissing, setDismissing] = useState<PostReport | null>(null);

  useEffect(() => {
    let current = true;
    void listPostReports(query.status, query.page).then((res) => {
      if (!current) return;
      setState(res.ok ? { status: "loaded", data: res.data } : { status: "error", message: res.message });
    });
    return () => {
      current = false;
    };
  }, [query]);

  function go(next: { status: ReportStatus; page: number }) {
    setState({ status: "loading" });
    setQuery((q) => ({ ...next, attempt: q.attempt }));
  }

  const count = state.status === "loaded" ? ` (${state.data.total})` : "";
  return (
    <SectionCard id="reported-posts" title={`Reported posts and comments${count}`} header>
      <div role="tablist" aria-label="Post report status" className="flex gap-1.5 border-b border-rs-divider px-4 py-2.5">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={query.status === tab.id}
            aria-controls="reported-posts-list"
            onClick={() => query.status !== tab.id && go({ status: tab.id, page: 1 })}
            className={`rounded-rs-pill px-3 py-1 text-rs-body font-medium focus-visible:shadow-focus focus-visible:outline-none ${
              query.status === tab.id ? "bg-rs-accent-soft text-rs-heading" : "text-rs-text hover:bg-rs-subtle"
            }`}
          >
            {tab.label}
          </button>
        ))}
      </div>
      <div id="reported-posts-list" role="tabpanel">
        {state.status === "loading" && (
          <p role="status" className="px-4 py-3 text-rs-body text-rs-text-muted">
            Loading reports…
          </p>
        )}
        {state.status === "error" && (
          <div className="px-4 py-3">
            <FormError look="rs">{state.message}</FormError>
          </div>
        )}
        {state.status === "loaded" && state.data.items.length === 0 && (
          <p className="px-4 py-3 text-rs-body text-rs-text-muted">
            {query.status === "open" ? "No open reports." : "No resolved reports."}
          </p>
        )}
        {state.status === "loaded" && state.data.items.length > 0 && (
          <>
            <ul aria-label="Reports of posts and comments">
              {state.data.items.map((report) => (
                <PostReportRow key={report.id} report={report} onDismiss={() => setDismissing(report)} />
              ))}
            </ul>
            <PageNav
              page={state.data.page}
              pageSize={state.data.pageSize}
              total={state.data.total}
              onPage={(page) => go({ status: query.status, page })}
            />
          </>
        )}
      </div>
      <p className="border-t border-rs-divider px-4 py-2.5 text-rs-caption text-rs-text-muted">
        Removed posts and comments disappear for every user. The reason is kept in the moderation log.
      </p>
      {dismissing && (
        <ActionDialog
          kind="dismiss"
          name=""
          reportId={dismissing.id}
          reportKind="post"
          onClose={() => setDismissing(null)}
          onDone={() => {
            setDismissing(null);
            setState({ status: "loading" });
            setQuery((q) => ({ ...q, attempt: q.attempt + 1 }));
          }}
        />
      )}
    </SectionCard>
  );
}

function PostReportRow({ report, onDismiss }: { report: PostReport; onDismiss: () => void }) {
  const what = report.commentId ? "a comment by" : "a post by";
  return (
    <li className="flex flex-wrap items-center gap-3 border-b border-rs-divider px-4 py-3 last:border-b-0">
      <span className="min-w-[240px] flex-1 text-rs-body text-rs-text">
        <strong className="font-bold">{report.reporter.fullName}</strong> reported {what}{" "}
        <strong className="font-bold">{report.author.fullName}</strong>
        <br />
        <span className="text-rs-caption text-rs-text-muted">
          Reason: {reasonLabels[report.reason]} · <time dateTime={report.createdAt}>{relativeTime(report.createdAt)}</time>
        </span>
      </span>
      {report.outcome && <span className={`${chipClass} bg-rs-neutral text-rs-text`}>{outcomeLabels[report.outcome]}</span>}
      <Link
        href={`/admin/post-reports/${report.id}`}
        aria-label={`Review the report by ${report.reporter.fullName}`}
        className={rsButtonClass({ variant: "outline", size: "xs" })}
      >
        Review
      </Link>
      {report.status === "open" && (
        <button
          type="button"
          onClick={onDismiss}
          aria-label={`Dismiss the report by ${report.reporter.fullName}`}
          className={rsButtonClass({ variant: "secondary", size: "xs" })}
        >
          Dismiss
        </button>
      )}
    </li>
  );
}
