"use client";

import Link from "next/link";
import { type ReactNode, useEffect, useState } from "react";

import { Avatar } from "@/components/avatar";
import { SectionCard } from "@/components/section-layout";
import { rsButtonClass } from "@/components/ui/button";
import { chipClass } from "@/components/ui/chip";
import { FormError } from "@/components/ui/field";
import { useSession } from "@/features/auth/session";
import { formatBytes } from "@/features/feed/api";
import { fileTypeLabel } from "@/features/feed/post-attachments";
import { PostText } from "@/features/feed/post-text";
import { dateAndTime } from "@/lib/date-time";

import { ActionDialog } from "./action-dialog";
import { getPostReport, type MessageReportPerson, type PostReportDetail, reportedAttachmentHref, type ReportedContent } from "./api";
import { outcomeLabels, reasonLabels } from "./format";
import { RemoveContentDialog } from "./remove-content-dialog";

const linkClass = "text-rs-accent-strong hover:underline focus-visible:shadow-focus focus-visible:outline-none";

type State = { status: "loading" } | { status: "notFound" } | { status: "error"; message: string } | ({ status: "ok" } & PostReportDetail);

// PostReportDetail is /admin/post-reports/[id] (FR-15.2): the report, the reported post (and
// comment) with its text as it is now, deleted or removed included, its attachments through the
// audited download, and on an open report Remove (with the reason the author is shown) and
// Dismiss. The text is plain text (NFR-8.2).
export function PostReportDetailPage({ reportId }: { reportId: string }) {
  const session = useSession();
  const me = session.status === "signedIn" ? session.user.id : null;
  const [state, setState] = useState<State>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);
  const [dialog, setDialog] = useState<"remove" | "dismiss" | null>(null);

  useEffect(() => {
    let current = true;
    void getPostReport(reportId).then((res) => {
      if (!current) return;
      if (res.ok) setState({ status: "ok", ...res.data });
      else if (res.code === "not_found") setState({ status: "notFound" });
      else setState({ status: "error", message: res.message });
    });
    return () => {
      current = false;
    };
  }, [reportId, attempt]);

  const back = (
    <Link href="/admin#reported-posts" className={`text-rs-body ${linkClass}`}>
      Back to reports
    </Link>
  );
  if (state.status === "loading") {
    return (
      <p role="status" className="text-rs-body text-rs-text-muted">
        Loading report…
      </p>
    );
  }
  if (state.status === "notFound") {
    return (
      <div className="flex flex-col items-start gap-2">
        <p className="text-rs-body text-rs-text-muted">This report isn&apos;t available.</p>
        {back}
      </div>
    );
  }
  if (state.status === "error") {
    return (
      <div className="flex flex-col items-start gap-2">
        <FormError look="rs">{state.message}</FormError>
        <button type="button" onClick={() => setAttempt((n) => n + 1)} className={rsButtonClass({ variant: "secondary", size: "sm" })}>
          Try again
        </button>
      </div>
    );
  }

  const { report, post, comment, attachments } = state;
  const kind = report.commentId ? "comment" : "post";
  const item = comment ?? post;
  // An administrator's content cannot be removed (FR-15.10), nor what is already gone.
  const gone = item.deletedAt !== null || item.removedAt !== null;
  const canRemove = report.author.role !== "admin" && report.author.userId !== me && !gone;
  const reload = () => {
    setDialog(null);
    setAttempt((n) => n + 1);
  };

  return (
    <div className="flex flex-col gap-4">
      {back}
      <h1 className="text-rs-lead leading-rs-snug font-medium text-rs-text">
        Report of a {kind} by {report.author.fullName}
      </h1>
      <SectionCard id="report-info" title="Report">
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-rs-body text-rs-text">
          <dt className="text-rs-text-muted">Reason</dt>
          <dd>{reasonLabels[report.reason]}</dd>
          <dt className="text-rs-text-muted">Reported</dt>
          <dd>{dateAndTime(report.createdAt)}</dd>
          <dt className="text-rs-text-muted">About</dt>
          <dd>{kind === "comment" ? "One comment on a post" : "A post"}</dd>
          <dt className="text-rs-text-muted">Status</dt>
          <dd>
            {report.outcome ? <span className={`${chipClass} bg-rs-neutral text-rs-text`}>{outcomeLabels[report.outcome]}</span> : "Open"}
          </dd>
          {report.details && (
            <>
              <dt className="text-rs-text-muted">Details</dt>
              <dd className="break-words whitespace-pre-wrap">{report.details}</dd>
            </>
          )}
          {report.note && (
            <>
              <dt className="text-rs-text-muted">Note</dt>
              <dd className="break-words whitespace-pre-wrap">{report.note}</dd>
            </>
          )}
        </dl>
        <div className="flex flex-wrap gap-6 border-t border-rs-divider pt-3">
          <Person label="Reporter" person={report.reporter} />
          <Person label="Author" person={report.author} />
        </div>
      </SectionCard>

      {report.status === "open" && (
        <SectionCard id="report-actions" title="Actions">
          <div className="flex flex-wrap gap-2">
            <button type="button" onClick={() => setDialog("dismiss")} className={rsButtonClass({ variant: "secondary", size: "sm" })}>
              Dismiss report
            </button>
            {canRemove && (
              <button type="button" onClick={() => setDialog("remove")} className={rsButtonClass({ variant: "danger", size: "sm" })}>
                Remove {kind}
              </button>
            )}
          </div>
          {!canRemove && report.author.role === "admin" && (
            <p className="text-rs-caption text-rs-text-muted">An administrator&apos;s post or comment can&apos;t be removed.</p>
          )}
          {!canRemove && gone && <p className="text-rs-caption text-rs-text-muted">It is already gone, so there is nothing to remove.</p>}
        </SectionCard>
      )}

      {comment && <Content title="Reported comment" content={comment} />}
      <Content title={comment ? "The post it is on" : "Reported post"} content={post}>
        {attachments.length > 0 && (
          <ul aria-label="Attachments" className="flex flex-col gap-1.5 border-t border-rs-divider pt-3">
            {attachments.map((a) => (
              <li key={a.id} className="flex flex-wrap items-center gap-2 text-rs-body">
                <span className="min-w-0 flex-1 truncate">
                  {a.name}{" "}
                  <span className="text-rs-caption text-rs-text-muted">
                    · {a.kind === "image" ? "Image" : fileTypeLabel(a.contentType)} · {formatBytes(a.size)} · {a.status}
                  </span>
                </span>
                {a.status === "clean" && (
                  <a href={reportedAttachmentHref(report.id, a.id)} download className={rsButtonClass({ variant: "secondary", size: "xs" })}>
                    Download
                  </a>
                )}
              </li>
            ))}
            <li className="text-rs-caption text-rs-text-muted">Every download is recorded.</li>
          </ul>
        )}
      </Content>

      {dialog === "dismiss" && (
        <ActionDialog kind="dismiss" name="" reportId={report.id} reportKind="post" onClose={() => setDialog(null)} onDone={reload} />
      )}
      {dialog === "remove" && (
        <RemoveContentDialog
          kind={kind}
          id={item.id}
          authorName={report.author.fullName}
          reportId={report.id}
          onClose={() => setDialog(null)}
          onDone={reload}
        />
      )}
    </div>
  );
}

function Content({ title, content, children }: { title: string; content: ReportedContent; children?: ReactNode }) {
  return (
    <SectionCard id={title.toLowerCase().replace(/\s+/g, "-")} title={title}>
      <p className="text-rs-caption text-rs-text-muted">
        Written {dateAndTime(content.createdAt)}
        {content.editedAt && ` · edited ${dateAndTime(content.editedAt)}`}
      </p>
      {content.removedAt && (
        <p className="rounded-rs-xs border border-rs-danger-line bg-rs-danger-soft px-3 py-2 text-rs-body text-rs-danger">
          Removed {dateAndTime(content.removedAt)}
          {content.removalReason && `: ${content.removalReason}`}
        </p>
      )}
      {content.deletedAt && (
        <p className="rounded-rs-xs border border-rs-warning-line bg-rs-warning-soft px-3 py-2 text-rs-body text-rs-warning">
          Deleted by its author {dateAndTime(content.deletedAt)}
        </p>
      )}
      {content.body ? (
        <PostText body={content.body} className="text-rs-body text-rs-text" />
      ) : (
        <p className="text-rs-body text-rs-text-muted">No text.</p>
      )}
      {children}
    </SectionCard>
  );
}

function Person({ label, person }: { label: string; person: MessageReportPerson }) {
  return (
    <div className="flex min-w-0 items-center gap-2.5">
      <Avatar name={person.fullName} src={person.photoUrl} size="bar" decorative />
      <div className="min-w-0 text-rs-body">
        <p className="text-rs-caption text-rs-text-muted">{label}</p>
        <Link href={`/profile/${person.userId}`} className={`block truncate font-medium ${linkClass}`}>
          {person.fullName}
        </Link>
        <Link href={`/admin/users/${person.userId}`} aria-label={`Moderation history of ${person.fullName}`} className={`text-rs-caption ${linkClass}`}>
          Moderation history
        </Link>
      </div>
    </div>
  );
}
