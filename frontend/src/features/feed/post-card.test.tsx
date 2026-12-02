import "@/test/dialog-polyfill";

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";

import { openPdf, renderPage } from "@/features/project/workspace/compile/pdf/load-pdf";

import {
  createComment,
  deleteComment,
  deletePost,
  getAttachmentPdf,
  getPost,
  listComments,
  type Post,
  reportComment,
  reportPost,
  setLike,
  updatePost,
} from "./api";
import { PostCard } from "./post-card";
import { ada, bob, bobId, comment, failure, file, image, post, viewer } from "./test-posts";

jest.mock("./api", () => ({
  ...jest.requireActual("./api"),
  setLike: jest.fn(),
  getPost: jest.fn(),
  deletePost: jest.fn(),
  updatePost: jest.fn(),
  reportPost: jest.fn(),
  reportComment: jest.fn(),
  listComments: jest.fn(),
  createComment: jest.fn(),
  deleteComment: jest.fn(),
  getAttachmentPdf: jest.fn(),
  uploadAttachment: jest.fn(),
}));
jest.mock("@/features/project/workspace/compile/pdf/load-pdf", () => ({
  openPdf: jest.fn(),
  renderPage: jest.fn(),
}));

let consoleError: jest.SpyInstance;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error");
  jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [], nextCursor: null } });
});
afterEach(() => {
  expect(consoleError).not.toHaveBeenCalled();
  consoleError.mockRestore();
  jest.resetAllMocks();
  jest.useRealTimers();
});

// Harness keeps the post in state as a list does, and says when it is taken off the page.
function Harness({ initial, onRemove = () => {} }: { initial: Post; onRemove?: (id: string) => void }) {
  const [p, setP] = useState<Post | null>(initial);
  if (!p) return <p>Gone</p>;
  return (
    <PostCard
      post={p}
      viewer={viewer}
      onChange={setP}
      onRemove={(id) => {
        onRemove(id);
        setP(null);
      }}
    />
  );
}

function renderPost(p: Post) {
  render(<Harness initial={p} />);
  return screen.getByRole("article");
}

describe("PostCard text (NFR-8.2)", () => {
  it("never renders post text as HTML", () => {
    const body = '<b>bold</b> <img src=x onerror="alert(1)"> <script>alert(2)</script>';
    const card = renderPost(post({ body }));
    expect(card.querySelector("b")).toBeNull();
    expect(card.querySelector("script")).toBeNull();
    expect(card.querySelector('img[src="x"]')).toBeNull();
    expect(within(card).getByText(body)).toBeTruthy();
  });

  it("turns web addresses into safe links and keeps everything else text", () => {
    const card = renderPost(post({ body: "Read https://example.org/paper. Not javascript:alert(1) though" }));
    const link = within(card).getByRole("link", { name: "https://example.org/paper" });
    expect(link.getAttribute("href")).toBe("https://example.org/paper");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toBe("noopener noreferrer nofollow");
    expect(within(card).queryByRole("link", { name: /javascript/ })).toBeNull();
  });

  it("shows the author, the time and Edited", () => {
    const card = renderPost(post({ edited: true, editedAt: new Date().toISOString() }));
    expect(within(card).getByRole("link", { name: bob.fullName }).getAttribute("href")).toBe(`/profile/${bobId}`);
    expect(within(card).getByText(bob.headline)).toBeTruthy();
    expect(within(card).getByText("2 h ago")).toBeTruthy();
    expect(within(card).getByText("· Edited")).toBeTruthy();
  });

  it("shows the linked project and publication as cards", () => {
    const card = renderPost(post({ link: { type: "project", id: "p1", title: "Blink-rate sensing" } }));
    expect(within(card).getByRole("link", { name: /Blink-rate sensing/ }).getAttribute("href")).toBe("/projects/p1");
  });

  it("shows the link preview card with the image the server stored, as safe text", () => {
    const p = post({
      body: "See https://example.org",
      linkPreview: { url: "https://example.org", title: "<i>Example</i>", siteName: "Example", description: "A page", hasImage: true },
    });
    const card = renderPost(p);
    const preview = within(card).getByRole("link", { name: /<i>Example<\/i>/ });
    expect(preview.getAttribute("rel")).toBe("noopener noreferrer nofollow");
    expect(preview.getAttribute("target")).toBe("_blank");
    expect(preview.querySelector("i")).toBeNull();
    expect(preview.querySelector("img")?.getAttribute("src")).toBe(`/api/v1/posts/${p.id}/link-preview/image`);
  });
});

describe("PostCard attachments (FR-8.7)", () => {
  it("shows images in a grid that opens a lightbox", () => {
    const images = [image({ name: "a.jpg" }), image({ name: "b.jpg" }), image({ name: "c.jpg" })];
    const p = post({ attachments: images });
    const card = renderPost(p);
    const grid = within(card).getByRole("list", { name: "3 images" });
    expect(grid.querySelector("img")?.getAttribute("src")).toBe(
      `/api/v1/posts/${p.id}/attachments/${images[0].id}?variant=display`,
    );
    fireEvent.click(within(grid).getByRole("button", { name: "Open image 2 of 3: b.jpg" }));
    const dialog = screen.getByRole("dialog", { name: "Image 2 of 3" });
    expect(within(dialog).getByRole("img", { name: "b.jpg" })).toBeTruthy();
    fireEvent.keyDown(within(dialog).getByRole("img", { name: "b.jpg" }), { key: "ArrowRight" });
    expect(screen.getByRole("dialog", { name: "Image 3 of 3" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("dialog", { name: "Image 1 of 3" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Download original" }).getAttribute("href")).toBe(
      `/api/v1/posts/${p.id}/attachments/${images[0].id}`,
    );
  });

  it("opens a PDF in the in-app pdf.js viewer", async () => {
    const pdf = file({ name: "paper.pdf" });
    const p = post({ attachments: [pdf] });
    jest.mocked(getAttachmentPdf).mockResolvedValue({ ok: true, data: new ArrayBuffer(8) });
    const destroy = jest.fn();
    jest.mocked(openPdf).mockResolvedValue({
      numPages: 2,
      getPage: async () => ({ getViewport: () => ({ width: 600, height: 800 }) }),
      loadingTask: { destroy },
    } as unknown as Awaited<ReturnType<typeof openPdf>>);
    jest.mocked(renderPage).mockImplementation(() => ({
      canvas: document.createElement("canvas"),
      done: Promise.resolve(),
      cancel: jest.fn(),
    }));
    const card = renderPost(p);
    expect(within(card).getByText("PDF · 3 MB")).toBeTruthy();
    fireEvent.click(within(card).getByRole("button", { name: "Open" }));
    const dialog = screen.getByRole("dialog", { name: "paper.pdf" });
    expect(await within(dialog).findByText("2 pages")).toBeTruthy();
    await waitFor(() => expect(within(dialog).getAllByRole("img", { name: /Page \d/ })).toHaveLength(2));
    expect(getAttachmentPdf).toHaveBeenCalledWith(p.id, pdf.id);
    expect(renderPage).toHaveBeenCalled();
  });

  it("only downloads an Office file, never opens it", () => {
    const docx = file({
      name: "notes.docx",
      contentType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    });
    const p = post({ attachments: [docx] });
    const card = renderPost(p);
    expect(within(card).queryByRole("button", { name: "Open" })).toBeNull();
    const download = within(card).getByRole("link", { name: "Download" });
    expect(download.getAttribute("href")).toBe(`/api/v1/posts/${p.id}/attachments/${docx.id}`);
    expect(download.hasAttribute("download")).toBe(true);
    expect(within(card).getByText(/Word document/)).toBeTruthy();
  });

  it("shows the author a file waiting for its scan, then the outcome", async () => {
    jest.useFakeTimers();
    const pending = file({ status: "pending" });
    const p = post({ author: ada, attachments: [pending] });
    jest.mocked(getPost).mockResolvedValue({ ok: true, data: { ...p, attachments: [{ ...pending, status: "infected" }] } });
    const card = renderPost(p);
    expect(within(card).getByText("Checking for viruses…")).toBeTruthy();
    expect(within(card).getByText("Only you see it until the check is done.")).toBeTruthy();
    await act(async () => {
      jest.advanceTimersByTime(5000);
    });
    expect(getPost).toHaveBeenCalledWith(p.id);
    expect(within(card).getByText("Removed: failed virus check")).toBeTruthy();
  });

  it("does not poll for someone else's post", () => {
    jest.useFakeTimers();
    renderPost(post({ attachments: [image()] }));
    act(() => {
      jest.advanceTimersByTime(20_000);
    });
    expect(getPost).not.toHaveBeenCalled();
  });
});

describe("PostCard likes (FR-8.3)", () => {
  it("likes at once and keeps the server's count", async () => {
    let finish!: (v: Awaited<ReturnType<typeof setLike>>) => void;
    jest.mocked(setLike).mockReturnValue(new Promise((r) => (finish = r)));
    const card = renderPost(post({ likeCount: 4 }));
    const like = within(card).getByRole("button", { name: "Like" });
    fireEvent.click(like);
    expect(like.getAttribute("aria-pressed")).toBe("true");
    expect(within(card).getByText("5 likes")).toBeTruthy();
    expect(setLike).toHaveBeenCalledWith(expect.any(String), true);
    await act(async () => finish({ ok: true, data: { likeCount: 7, likedByMe: true } }));
    expect(within(card).getByText("7 likes")).toBeTruthy();
  });

  it("rolls the like back when the server refuses it", async () => {
    jest.mocked(setLike).mockResolvedValue(failure("internal_error", 500));
    const card = renderPost(post({ likeCount: 1, likedByMe: true }));
    fireEvent.click(within(card).getByRole("button", { name: "Like" }));
    expect(await within(card).findByRole("alert")).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Like" }).getAttribute("aria-pressed")).toBe("true");
    expect(within(card).getByText("1 like")).toBeTruthy();
  });

  it("takes the post off the page when it is gone (deleted, or removed by an administrator)", async () => {
    jest.mocked(setLike).mockResolvedValue(failure("not_found", 404));
    const onRemove = jest.fn();
    const p = post();
    render(<Harness initial={p} onRemove={onRemove} />);
    fireEvent.click(screen.getByRole("button", { name: "Like" }));
    expect(await screen.findByText("Gone")).toBeTruthy();
    expect(onRemove).toHaveBeenCalledWith(p.id);
  });
});

describe("PostCard menu (FR-8.5, FR-15.2)", () => {
  it("lets the author edit the text, the link and the attachments", async () => {
    const pic = image({ name: "old.jpg" });
    const p = post({ author: ada, body: "Before", attachments: [pic], link: { type: "project", id: "p1", title: "Blink" } });
    jest.mocked(updatePost).mockResolvedValue({ ok: true, data: { ...p, body: "After", attachments: [], edited: true } });
    renderPost(p);
    fireEvent.click(screen.getByRole("button", { name: "More options for this post" }));
    expect(screen.queryByRole("menuitem", { name: "Report post" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Edit post" }));
    const dialog = screen.getByRole("dialog", { name: "Edit post" });
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Post text" }), { target: { value: "After" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove old.jpg" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove the link to Blink" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(updatePost).toHaveBeenCalledWith(p.id, { body: "After", link: null, attachmentIds: [] }));
    expect(await screen.findByText("After")).toBeTruthy();
    expect(screen.getByText("· Edited")).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("asks before the author deletes the post", async () => {
    jest.mocked(deletePost).mockResolvedValue({ ok: true, data: undefined });
    renderPost(post({ author: ada }));
    fireEvent.click(screen.getByRole("button", { name: "More options for this post" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Delete post" }));
    const dialog = screen.getByRole("dialog", { name: "Delete post?" });
    expect(deletePost).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Gone")).toBeTruthy();
  });

  it("lets anyone else report the post with a reason", async () => {
    jest.mocked(reportPost).mockResolvedValue({ ok: true, data: { id: "r1" } as never });
    const p = post();
    renderPost(p);
    fireEvent.click(screen.getByRole("button", { name: "More options for this post" }));
    expect(screen.queryByRole("menuitem", { name: "Edit post" })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Report post" }));
    const dialog = screen.getByRole("dialog", { name: "Report post" });
    fireEvent.click(within(dialog).getByRole("button", { name: "Send report" }));
    expect(within(dialog).getByText("Choose a reason.")).toBeTruthy();
    fireEvent.change(within(dialog).getByRole("combobox", { name: /Reason/ }), { target: { value: "spam" } });
    fireEvent.change(within(dialog).getByRole("textbox", { name: /Details/ }), { target: { value: "Paper mill" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Send report" }));
    expect(await screen.findByText("Thanks. Our team will review it.")).toBeTruthy();
    expect(reportPost).toHaveBeenCalledWith(p.id, { reason: "spam", details: "Paper mill" });
  });

  it("says when the post is already reported", async () => {
    jest.mocked(reportPost).mockResolvedValue(failure("already_reported", 409));
    renderPost(post());
    fireEvent.click(screen.getByRole("button", { name: "More options for this post" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Report post" }));
    fireEvent.change(screen.getByRole("combobox", { name: /Reason/ }), { target: { value: "other" } });
    fireEvent.click(screen.getByRole("button", { name: "Send report" }));
    expect(await screen.findByText("You’ve already reported this. Our team is reviewing it.")).toBeTruthy();
  });
});

describe("PostCard comments (FR-8.4)", () => {
  it("shows the latest 2 with View all", async () => {
    const comments = [1, 2, 3, 4].map((i) => comment({ body: `C${i}` }));
    jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: comments, nextCursor: null } });
    const card = renderPost(post({ commentCount: 4 }));
    const list = await within(card).findByRole("list", { name: "Comments" });
    expect(within(list).getAllByRole("listitem").map((li) => within(li).getByText(/^C\d$/).textContent)).toEqual(["C3", "C4"]);
    fireEvent.click(within(card).getByRole("button", { name: "View all 4 comments" }));
    expect(within(card).getAllByText(/^C\d$/)).toHaveLength(4);
  });

  it("adds a comment up to 2,000 characters and counts it", async () => {
    const p = post({ commentCount: 0 });
    const added = comment({ author: ada, body: "Nice work", canDelete: true });
    jest.mocked(createComment).mockResolvedValue({ ok: true, data: added });
    const card = renderPost(p);
    const box = within(card).getByRole("textbox", { name: "Add a comment" });
    fireEvent.change(box, { target: { value: "x".repeat(2001) } });
    expect(within(card).getByText("2,001 / 2,000")).toBeTruthy();
    const form = box.closest("form")!;
    expect((within(form).getByRole("button", { name: "Comment" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(box, { target: { value: " Nice work " } });
    fireEvent.click(within(form).getByRole("button", { name: "Comment" }));
    expect(await within(card).findByText("Nice work")).toBeTruthy();
    expect(createComment).toHaveBeenCalledWith(p.id, "Nice work");
    expect(within(card).getByText("1 comment")).toBeTruthy();
    expect((box as HTMLTextAreaElement).value).toBe("");
  });

  it("deletes the viewer's own comment after asking", async () => {
    const mine = comment({ author: ada, body: "Mine", canDelete: true });
    jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [mine], nextCursor: null } });
    jest.mocked(deleteComment).mockResolvedValue({ ok: true, data: undefined });
    const p = post({ commentCount: 1 });
    const card = renderPost(p);
    fireEvent.click(await within(card).findByRole("button", { name: "Delete your comment" }));
    const dialog = screen.getByRole("dialog", { name: "Delete comment?" });
    expect(within(dialog).getByText("Your comment will be removed for everyone.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(within(card).queryByText("Mine")).toBeNull());
    expect(deleteComment).toHaveBeenCalledWith(p.id, mine.id);
    expect(within(card).getByText("0 comments")).toBeTruthy();
  });

  it("lets the post's author delete someone else's comment, after asking", async () => {
    const theirs = comment({ author: bob, body: "Spammy", canDelete: true });
    jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [theirs], nextCursor: null } });
    jest.mocked(deleteComment).mockResolvedValue({ ok: true, data: undefined });
    const card = renderPost(post({ author: ada, commentCount: 1 }));
    fireEvent.click(await within(card).findByRole("button", { name: "Delete Bob Uddin’s comment" }));
    const dialog = screen.getByRole("dialog", { name: "Delete comment?" });
    expect(within(dialog).getByText("Bob Uddin’s comment will be removed from your post for everyone.")).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(within(card).queryByText("Spammy")).toBeNull());
  });

  it("offers Report, not Delete, on a comment the viewer may not delete", async () => {
    const theirs = comment({ author: bob, body: "Rude", canDelete: false });
    jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [theirs], nextCursor: null } });
    jest.mocked(reportComment).mockResolvedValue({ ok: true, data: { id: "r2" } as never });
    const p = post({ commentCount: 1 });
    const card = renderPost(p);
    fireEvent.click(await within(card).findByRole("button", { name: "Report Bob Uddin’s comment" }));
    expect(within(card).queryByRole("button", { name: /Delete/ })).toBeNull();
    const dialog = screen.getByRole("dialog", { name: "Report comment" });
    fireEvent.change(within(dialog).getByRole("combobox", { name: /Reason/ }), { target: { value: "harassment" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Send report" }));
    expect(await screen.findByText("Thanks. Our team will review it.")).toBeTruthy();
    expect(reportComment).toHaveBeenCalledWith(p.id, theirs.id, { reason: "harassment" });
  });

  it("never renders a comment as HTML", async () => {
    jest.mocked(listComments).mockResolvedValue({
      ok: true,
      data: { items: [comment({ body: "<img src=x onerror=alert(1)>" })], nextCursor: null },
    });
    const card = renderPost(post({ commentCount: 1 }));
    expect(await within(card).findByText("<img src=x onerror=alert(1)>")).toBeTruthy();
    expect(card.querySelector('img[src="x"]')).toBeNull();
  });
});
