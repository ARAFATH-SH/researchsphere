import "@/test/dialog-polyfill";

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { AdminPostReports } from "./admin-post-reports";
import {
  dismissPostReport,
  getPostReport,
  listPostReports,
  type PostReport,
  type PostReportDetail,
  removeContent,
  type ReportedContent,
} from "./api";
import { PostReportDetailPage } from "./post-report-detail";
import { bob, cyd, reportID } from "./test-data";

jest.mock("./api", () => ({
  ...jest.requireActual("./api"),
  listPostReports: jest.fn(),
  getPostReport: jest.fn(),
  dismissPostReport: jest.fn(),
  removeContent: jest.fn(),
}));
jest.mock("@/features/auth/session", () => ({
  useSession: () => ({ status: "signedIn", user: { id: "0b8f4c1e-0000-4000-8000-000000000001" } }),
}));

let consoleError: jest.SpyInstance;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error");
});
afterEach(() => {
  expect(consoleError).not.toHaveBeenCalled();
  consoleError.mockRestore();
  jest.resetAllMocks();
});

const postID = "5d000000-0000-4000-8000-000000000001";
const commentID = "5d000000-0000-4000-8000-000000000002";

function postReport(over: Partial<PostReport> = {}): PostReport {
  return {
    id: reportID,
    postId: postID,
    commentId: null,
    status: "open",
    reason: "spam",
    details: "Paper-mill advertising",
    reporter: cyd,
    author: bob,
    createdAt: new Date(Date.now() - 3 * 3_600_000).toISOString(),
    outcome: null,
    note: null,
    resolvedAt: null,
    ...over,
  };
}

function content(over: Partial<ReportedContent> = {}): ReportedContent {
  return {
    id: postID,
    body: "Buy guaranteed Scopus publications <b>now</b>",
    createdAt: "2026-12-01T10:00:00Z",
    editedAt: null,
    deletedAt: null,
    removedAt: null,
    removalReason: null,
    ...over,
  };
}

function detail(over: Partial<PostReportDetail> = {}): PostReportDetail {
  return { report: postReport(), post: content(), attachments: [], ...over };
}

const listed = (items: PostReport[]) => ({ ok: true as const, data: { items, page: 1, pageSize: 20, total: items.length } });

describe("AdminPostReports", () => {
  it("lists reported posts and comments one report at a time, with reasons", async () => {
    jest.mocked(listPostReports).mockResolvedValue(
      listed([postReport(), postReport({ id: "r2", commentId: commentID, reason: "harassment" })]),
    );
    render(<AdminPostReports />);
    const list = await screen.findByRole("list", { name: "Reports of posts and comments" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[0].textContent).toMatch(/Cyd Charisse reported a post by Bob Babbage/);
    expect(rows[0].textContent).toMatch(/Reason: Spam · 3 h ago/);
    expect(rows[1].textContent).toMatch(/reported a comment by Bob Babbage/);
    expect(rows[1].textContent).toMatch(/Reason: Harassment/);
    expect(within(rows[0]).getByRole("link", { name: /Review/ }).getAttribute("href")).toBe(`/admin/post-reports/${reportID}`);
    expect(screen.getByRole("heading", { name: "Reported posts and comments (2)" })).toBeTruthy();
    expect(listPostReports).toHaveBeenCalledWith("open", 1);
  });

  it("dismisses an open report from the list", async () => {
    jest.mocked(listPostReports).mockResolvedValueOnce(listed([postReport()]));
    jest.mocked(listPostReports).mockResolvedValueOnce(listed([]));
    jest.mocked(dismissPostReport).mockResolvedValue({ ok: true, data: postReport({ status: "resolved", outcome: "dismissed" }) });
    render(<AdminPostReports />);
    fireEvent.click(await screen.findByRole("button", { name: "Dismiss the report by Cyd Charisse" }));
    const dialog = screen.getByRole("dialog", { name: "Dismiss report" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Dismiss report" }));
    expect(await screen.findByText("No open reports.")).toBeTruthy();
    expect(dismissPostReport).toHaveBeenCalledWith(reportID, undefined);
  });

  it("shows the resolved reports with their outcome and no Dismiss", async () => {
    jest.mocked(listPostReports).mockResolvedValueOnce(listed([]));
    jest.mocked(listPostReports).mockResolvedValueOnce(listed([postReport({ status: "resolved", outcome: "action_taken" })]));
    render(<AdminPostReports />);
    await screen.findByText("No open reports.");
    fireEvent.click(screen.getByRole("tab", { name: "Resolved" }));
    expect(await screen.findByText("Action taken")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Dismiss/ })).toBeNull();
    expect(listPostReports).toHaveBeenLastCalledWith("resolved", 1);
  });
});

describe("PostReportDetailPage", () => {
  it("shows the reported post as plain text, with the report and its reason", async () => {
    jest.mocked(getPostReport).mockResolvedValue({ ok: true, data: detail() });
    render(<PostReportDetailPage reportId={reportID} />);
    const item = await screen.findByRole("region", { name: "Reported post" });
    expect(within(item).getByText("Buy guaranteed Scopus publications <b>now</b>")).toBeTruthy();
    expect(item.querySelector("b")).toBeNull();
    const info = screen.getByRole("region", { name: "Report" });
    expect(within(info).getByText("Spam")).toBeTruthy();
    expect(within(info).getByText("Paper-mill advertising")).toBeTruthy();
    expect(within(info).getByRole("link", { name: "Bob Babbage" })).toBeTruthy();
  });

  it("removes the post with a required reason, after confirming", async () => {
    jest.mocked(getPostReport).mockResolvedValueOnce({ ok: true, data: detail() });
    jest.mocked(getPostReport).mockResolvedValueOnce({
      ok: true,
      data: detail({
        report: postReport({ status: "resolved", outcome: "action_taken" }),
        post: content({ removedAt: "2026-12-03T10:00:00Z", removalReason: "Advertising paper-mill services" }),
      }),
    });
    jest.mocked(removeContent).mockResolvedValue({ ok: true, data: {} as never });
    render(<PostReportDetailPage reportId={reportID} />);
    fireEvent.click(await screen.findByRole("button", { name: "Remove post" }));
    let dialog = screen.getByRole("dialog", { name: "Remove post" });

    // The reason is required: 10 characters at least.
    fireEvent.change(within(dialog).getByRole("textbox", { name: /Reason shown to the author/ }), { target: { value: "Spam" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Continue" }));
    expect(within(dialog).getByText("Write at least 10 characters.")).toBeTruthy();
    expect(removeContent).not.toHaveBeenCalled();

    fireEvent.change(within(dialog).getByRole("textbox", { name: /Reason shown to the author/ }), {
      target: { value: "Advertising paper-mill services" },
    });
    fireEvent.change(within(dialog).getByRole("textbox", { name: /Internal note/ }), { target: { value: "Known spammer" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Continue" }));

    // Confirm.
    dialog = screen.getByRole("dialog", { name: "Remove post" });
    expect(within(dialog).getByText(/Remove Bob Babbage’s post for everyone\?/)).toBeTruthy();
    expect(removeContent).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove post" }));
    await waitFor(() =>
      expect(removeContent).toHaveBeenCalledWith("post", postID, {
        reason: "Advertising paper-mill services",
        note: "Known spammer",
        reportId: reportID,
      }),
    );
    expect(await screen.findByText(/Removed .*: Advertising paper-mill services/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Remove post" })).toBeNull();
  });

  it("removes a reported comment, not its post", async () => {
    jest.mocked(getPostReport).mockResolvedValue({
      ok: true,
      data: detail({ report: postReport({ commentId: commentID }), comment: content({ id: commentID, body: "Rude reply" }) }),
    });
    jest.mocked(removeContent).mockResolvedValue({ ok: true, data: {} as never });
    render(<PostReportDetailPage reportId={reportID} />);
    expect(await screen.findByRole("region", { name: "Reported comment" })).toBeTruthy();
    expect(screen.getByRole("region", { name: "The post it is on" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove comment" }));
    fireEvent.change(screen.getByRole("textbox", { name: /Reason shown to the author/ }), { target: { value: "Harassment of a member" } });
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    fireEvent.click(within(screen.getByRole("dialog", { name: "Remove comment" })).getByRole("button", { name: "Remove comment" }));
    await waitFor(() => expect(removeContent).toHaveBeenCalledWith("comment", commentID, expect.objectContaining({ reportId: reportID })));
    // The page reads the report again to show the outcome.
    await waitFor(() => expect(getPostReport).toHaveBeenCalledTimes(2));
    expect(await screen.findByRole("region", { name: "Reported comment" })).toBeTruthy();
  });

  it("does not offer to remove an administrator's post", async () => {
    jest.mocked(getPostReport).mockResolvedValue({ ok: true, data: detail({ report: postReport({ author: { ...bob, role: "admin" } }) }) });
    render(<PostReportDetailPage reportId={reportID} />);
    expect(await screen.findByText("An administrator's post or comment can't be removed.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Remove post" })).toBeNull();
    expect(screen.getByRole("button", { name: "Dismiss report" })).toBeTruthy();
  });

  it("lists the attachments with the audited download", async () => {
    jest.mocked(getPostReport).mockResolvedValue({
      ok: true,
      data: detail({
        attachments: [
          { id: "f1", kind: "file", name: "prices.pdf", size: 2048, contentType: "application/pdf", status: "clean", width: null, height: null },
        ],
      }),
    });
    render(<PostReportDetailPage reportId={reportID} />);
    const link = await screen.findByRole("link", { name: "Download" });
    expect(link.getAttribute("href")).toBe(`/api/v1/admin/post-reports/${reportID}/attachments/f1`);
    expect(screen.getByText("Every download is recorded.")).toBeTruthy();
  });

  it("says when a report is not found", async () => {
    jest.mocked(getPostReport).mockResolvedValue({ ok: false, code: "not_found", message: "Not found." });
    render(<PostReportDetailPage reportId="missing" />);
    expect(await screen.findByText("This report isn't available.")).toBeTruthy();
  });
});
