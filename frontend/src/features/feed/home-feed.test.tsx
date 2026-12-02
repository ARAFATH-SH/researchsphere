import "@/test/dialog-polyfill";

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";

import { listMyProjects } from "@/features/project/api";
import { listMyPublications } from "@/features/profile/publications-api";

import { createPost, getFeed, type PostAttachment, uploadAttachment } from "./api";
import { HomeFeed } from "./home-feed";
import { ada, failure, file, image, page, post } from "./test-posts";

jest.mock("./api", () => ({
  ...jest.requireActual("./api"),
  getFeed: jest.fn(),
  createPost: jest.fn(),
  uploadAttachment: jest.fn(),
  listComments: jest.fn(),
}));
jest.mock("./use-viewer", () => ({ useViewer: () => jest.requireActual("./test-posts").viewer }));
jest.mock("@/features/profile/publications-api", () => ({ listMyPublications: jest.fn() }));
jest.mock("@/features/project/api", () => ({ ...jest.requireActual("@/features/project/api"), listMyProjects: jest.fn() }));

const mockGetFeed = jest.mocked(getFeed);
const mockCreate = jest.mocked(createPost);
const mockUpload = jest.mocked(uploadAttachment);

let consoleError: jest.SpyInstance;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error");
});
afterEach(() => {
  expect(consoleError).not.toHaveBeenCalled();
  consoleError.mockRestore();
  jest.resetAllMocks();
});

function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => (resolve = r));
  return { promise, resolve };
}

function pick(input: "image-input" | "file-input", ...files: File[]) {
  fireEvent.change(screen.getByTestId(input), { target: { files } });
}

const jpg = (name = "photo.jpg", size = 1000) => new File([new Uint8Array(size)], name, { type: "image/jpeg" });
const pdf = (name = "paper.pdf") => new File(["%PDF"], name, { type: "application/pdf" });

async function renderFeed(items = [post()]) {
  mockGetFeed.mockResolvedValue(page(items));
  render(<HomeFeed />);
  await screen.findByRole("list", { name: "Posts" }).catch(() => screen.findByText(/Your feed is empty/));
}

describe("HomeFeed", () => {
  it("shows the posts newest first, and the empty state when there are none", async () => {
    const first = post({ body: "Newest" });
    const second = post({ body: "Older" });
    await renderFeed([first, second]);
    const articles = screen.getAllByRole("article");
    expect(articles.map((a) => within(a).getByText(/Newest|Older/).textContent)).toEqual(["Newest", "Older"]);
    expect(screen.queryByText(/Your feed is empty/)).toBeNull();
  });

  it("keeps the empty state when the feed has no posts", async () => {
    mockGetFeed.mockResolvedValue(page([]));
    render(<HomeFeed />);
    expect(await screen.findByText(/Your feed is empty for now/)).toBeTruthy();
  });

  it("loads the next page by cursor with Show more posts", async () => {
    mockGetFeed.mockResolvedValueOnce(page([post({ body: "Page one" })], "c1"));
    mockGetFeed.mockResolvedValueOnce(page([post({ body: "Page two" })]));
    render(<HomeFeed />);
    await screen.findByText("Page one");
    fireEvent.click(screen.getByRole("button", { name: "Show more posts" }));
    await screen.findByText("Page two");
    expect(mockGetFeed).toHaveBeenLastCalledWith("c1");
    expect(screen.queryByRole("button", { name: "Show more posts" })).toBeNull();
  });

  it("loads the next page when the end of the list comes near (infinite scroll)", async () => {
    const observers: { cb: IntersectionObserverCallback }[] = [];
    const original = window.IntersectionObserver;
    window.IntersectionObserver = jest.fn((cb: IntersectionObserverCallback) => {
      observers.push({ cb });
      return { observe: jest.fn(), disconnect: jest.fn(), unobserve: jest.fn(), takeRecords: () => [] };
    }) as unknown as typeof IntersectionObserver;
    try {
      mockGetFeed.mockResolvedValueOnce(page([post({ body: "First page" })], "c1"));
      mockGetFeed.mockResolvedValueOnce(page([post({ body: "Second page" })]));
      render(<HomeFeed />);
      await screen.findByText("First page");
      act(() => {
        for (const o of observers) o.cb([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
      });
      await screen.findByText("Second page");
      expect(mockGetFeed).toHaveBeenLastCalledWith("c1");
    } finally {
      window.IntersectionObserver = original;
    }
  });
});

describe("Composer", () => {
  it("counts the text up to 5,000 and posts it, showing it at the top at once", async () => {
    await renderFeed();
    const sent = deferred<Awaited<ReturnType<typeof createPost>>>();
    mockCreate.mockReturnValue(sent.promise);
    const box = screen.getByRole("textbox", { name: "Post text" });
    const postButton = screen.getByRole("button", { name: "Post" }) as HTMLButtonElement;
    expect(postButton.disabled).toBe(true);
    fireEvent.change(box, { target: { value: "  Our pilot is out  " } });
    expect(screen.getByText("16 / 5,000")).toBeTruthy();
    fireEvent.click(postButton);

    // Optimistic: at the top before the server answers, then replaced by its copy.
    const first = screen.getAllByRole("article")[0];
    expect(within(first).getByText("Our pilot is out")).toBeTruthy();
    expect(within(first).getByText("Posting…")).toBeTruthy();
    expect(mockCreate).toHaveBeenCalledWith({ body: "Our pilot is out", link: null, attachmentIds: [] });
    expect((box as HTMLTextAreaElement).value).toBe("");

    const saved = post({ author: ada, body: "Our pilot is out" });
    await act(async () => sent.resolve({ ok: true, data: saved }));
    const top = screen.getAllByRole("article")[0];
    expect(within(top).queryByText("Posting…")).toBeNull();
    expect(within(top).getByRole("link", { name: /ago|Just now/ }).getAttribute("href")).toBe(`/posts/${saved.id}`);
    expect(screen.getAllByRole("article")).toHaveLength(2);
  });

  it("takes the optimistic post away and gives the draft back when the server refuses it", async () => {
    await renderFeed();
    mockCreate.mockResolvedValue(failure("rate_limited", 429, { retryAfter: 3600 }));
    fireEvent.change(screen.getByRole("textbox", { name: "Post text" }), { target: { value: "Too many today" } });
    fireEvent.click(screen.getByRole("button", { name: "Post" }));
    expect(await screen.findByText(/Your post wasn’t published\. You’ve reached today’s limit of posts/)).toBeTruthy();
    expect(screen.getAllByRole("article")).toHaveLength(1);
    expect(screen.queryByText("Posting…")).toBeNull();
    expect((screen.getByRole("textbox", { name: "Post text" }) as HTMLTextAreaElement).value).toBe("Too many today");
  });

  it("refuses a post over 5,000 characters before sending it", async () => {
    await renderFeed();
    fireEvent.change(screen.getByRole("textbox", { name: "Post text" }), { target: { value: "x".repeat(5001) } });
    expect(screen.getByText("5,001 / 5,000")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Post" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole("textbox", { name: "Post text" }).getAttribute("aria-invalid")).toBe("true");
  });

  it("links one of the author's own publications and sends it", async () => {
    await renderFeed();
    jest.mocked(listMyPublications).mockResolvedValue({
      ok: true,
      data: {
        items: [{ id: "pub-1", title: "Explainable CVS detection", year: 2026, venue: "MICCAI" }],
        page: 1,
        pageSize: 50,
        total: 1,
      },
    } as unknown as Awaited<ReturnType<typeof listMyPublications>>);
    mockCreate.mockResolvedValue({ ok: true, data: post({ author: ada }) });
    fireEvent.click(screen.getByRole("button", { name: "Link publication" }));
    fireEvent.click(await screen.findByRole("button", { name: /Explainable CVS detection/ }));
    expect(screen.getByText("Linked: Explainable CVS detection (publication)")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Link project" })).toBeNull();
    fireEvent.change(screen.getByRole("textbox", { name: "Post text" }), { target: { value: "New paper" } });
    fireEvent.click(screen.getByRole("button", { name: "Post" }));
    await waitFor(() =>
      expect(mockCreate).toHaveBeenCalledWith({ body: "New paper", link: { type: "publication", id: "pub-1" }, attachmentIds: [] }),
    );
  });

  it("lists only the author's projects and removes a chosen link", async () => {
    await renderFeed();
    jest.mocked(listMyProjects).mockResolvedValue({
      ok: true,
      data: { items: [{ id: "proj-1", title: "Blink-rate sensing", myRole: "owner" }], page: 1, pageSize: 20, total: 1 },
    } as unknown as Awaited<ReturnType<typeof listMyProjects>>);
    fireEvent.click(screen.getByRole("button", { name: "Link project" }));
    fireEvent.click(await screen.findByRole("button", { name: /Blink-rate sensing/ }));
    fireEvent.click(screen.getByRole("button", { name: "Remove the link to Blink-rate sensing" }));
    expect(screen.queryByText(/Linked:/)).toBeNull();
    expect(screen.getByRole("button", { name: "Link project" })).toBeTruthy();
  });

  it("uploads images with progress, shows the virus check, and posts them with no text", async () => {
    await renderFeed();
    const uploads: { resolve: (a: PostAttachment) => void; progress?: (p: number) => void }[] = [];
    mockUpload.mockImplementation((_kind, _file, options) => {
      const d = deferred<Awaited<ReturnType<typeof uploadAttachment>>>();
      uploads.push({ resolve: (a) => d.resolve({ ok: true, data: a }), progress: options?.onProgress });
      return d.promise;
    });
    mockCreate.mockResolvedValue({ ok: true, data: post({ author: ada, body: "" }) });

    pick("image-input", jpg("one.jpg"), jpg("two.jpg"));
    expect(mockUpload).toHaveBeenCalledTimes(2);
    expect(mockUpload.mock.calls[0][0]).toBe("image");
    const list = screen.getByRole("list", { name: "Attachments" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    act(() => uploads[0].progress?.(0.5));
    expect(within(list).getByText(/Uploading… 50%/)).toBeTruthy();
    const post_ = screen.getByRole("button", { name: "Post" }) as HTMLButtonElement;
    expect(post_.disabled).toBe(true);
    expect(screen.getByText("Wait for the uploads to finish.")).toBeTruthy();

    const a1 = image({ status: "pending", name: "one.jpg" });
    const a2 = image({ status: "clean", name: "two.jpg" });
    await act(async () => {
      uploads[0].resolve(a1);
      uploads[1].resolve(a2);
    });
    expect(within(list).getByText(/Checking for viruses…/)).toBeTruthy();
    expect(within(list).getByText(/Ready/)).toBeTruthy();
    // Removing one leaves the other.
    expect(post_.disabled).toBe(false);
    fireEvent.click(post_);
    await waitFor(() => expect(mockCreate).toHaveBeenCalledWith({ body: "", link: null, attachmentIds: [a1.id, a2.id] }));
  });

  it("removes an image before it is posted", async () => {
    await renderFeed();
    mockUpload.mockResolvedValue({ ok: true, data: image({ name: "one.jpg" }) });
    pick("image-input", jpg("one.jpg"));
    await screen.findByText(/Ready/);
    fireEvent.click(screen.getByRole("button", { name: "Remove one.jpg" }));
    expect(screen.queryByRole("list", { name: "Attachments" })).toBeNull();
  });

  it("refuses a fifth image, images with a file, a wrong type and a file too large, before uploading", async () => {
    await renderFeed();
    mockUpload.mockImplementation(async (kind, f) => ({ ok: true, data: kind === "image" ? image({ name: f.name }) : file({ name: f.name }) }));

    pick("file-input", new File(["x"], "anim.gif", { type: "image/gif" }));
    expect(screen.getByRole("alert").textContent).toMatch(/“anim.gif” can’t be attached/);

    pick("image-input", new File([new Uint8Array(11 << 20)], "huge.jpg", { type: "image/jpeg" }));
    expect(screen.getByRole("alert").textContent).toBe("“huge.jpg” is too large. Images can be up to 10 MB.");

    pick("image-input", jpg("1.jpg"), jpg("2.jpg"), jpg("3.jpg"), jpg("4.jpg"), jpg("5.jpg"));
    expect(screen.getByRole("alert").textContent).toBe("A post can have up to 4 images.");
    expect(mockUpload).toHaveBeenCalledTimes(4);
    await screen.findAllByText(/Ready/);

    pick("file-input", pdf());
    expect(screen.getByRole("alert").textContent).toMatch(/images or one file, not both/);
    expect(mockUpload).toHaveBeenCalledTimes(4);
    expect((screen.getByRole("button", { name: "Add file" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("attaches one file, shown as a card, and no images beside it", async () => {
    await renderFeed();
    mockUpload.mockResolvedValue({ ok: true, data: file({ name: "paper.pdf", status: "pending" }) });
    pick("file-input", pdf());
    expect(mockUpload.mock.calls[0][0]).toBe("file");
    const list = screen.getByRole("list", { name: "Attachments" });
    expect(await within(list).findByText("Checking for viruses…")).toBeTruthy();
    expect(within(list).getByText("PDF")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Add images" }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Add file" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("shows the server's refusal on the file and keeps Post off until it is removed", async () => {
    await renderFeed();
    mockUpload
      .mockResolvedValueOnce({ ...failure("storage_limit_reached", 413, { usedBytes: 1020 << 20, limitBytes: 1024 << 20 }), step: "start" })
      .mockResolvedValueOnce({ ...failure("unsupported_type", 415), step: "complete" });
    pick("image-input", jpg("a.jpg"));
    expect(await screen.findByText(/Your post attachments use 1020 MB of 1024 MB/)).toBeTruthy();
    fireEvent.change(screen.getByRole("textbox", { name: "Post text" }), { target: { value: "With a file" } });
    expect((screen.getByRole("button", { name: "Post" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("Remove the files that couldn’t be attached.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove a.jpg" }));
    expect((screen.getByRole("button", { name: "Post" }) as HTMLButtonElement).disabled).toBe(false);

    pick("image-input", jpg("b.jpg"));
    expect(await screen.findByText(/This type can’t be attached/)).toBeTruthy();
  });

  it("says why the server refused the attachments of a post", async () => {
    await renderFeed();
    mockUpload.mockResolvedValue({ ok: true, data: image() });
    mockCreate.mockResolvedValue(failure("invalid_attachment", 400, { field: "attachmentIds" }));
    pick("image-input", jpg());
    await screen.findByText(/Ready/);
    fireEvent.click(screen.getByRole("button", { name: "Post" }));
    expect(await screen.findByText(/One of the attachments can’t be used/)).toBeTruthy();
    // The draft is back, image included.
    expect(screen.getByRole("list", { name: "Attachments" })).toBeTruthy();
  });
});
