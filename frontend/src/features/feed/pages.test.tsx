import "@/test/dialog-polyfill";

import { act, fireEvent, render, screen, within } from "@testing-library/react";

import { getFeed, getPost, listComments, listUserPosts } from "./api";
import { HomeFeed } from "./home-feed";
import { PostPage } from "./post-page";
import { ada, adaId, bobId, comment, failure, page, post } from "./test-posts";
import { ActivitySection, postedWhen, snippet, UserPostsPage } from "./user-posts";

jest.mock("./api", () => ({
  ...jest.requireActual("./api"),
  getFeed: jest.fn(),
  getPost: jest.fn(),
  listUserPosts: jest.fn(),
  listComments: jest.fn(),
}));
jest.mock("./use-viewer", () => ({ useViewer: () => jest.requireActual("./test-posts").viewer }));

let consoleError: jest.SpyInstance;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error");
  jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [], nextCursor: null } });
});
afterEach(() => {
  expect(consoleError).not.toHaveBeenCalled();
  consoleError.mockRestore();
  jest.resetAllMocks();
});

describe("PostPage (/posts/[id])", () => {
  it("shows the post with all its comments", async () => {
    const p = post({ commentCount: 3 });
    jest.mocked(getPost).mockResolvedValue({ ok: true, data: p });
    jest.mocked(listComments).mockResolvedValue({
      ok: true,
      data: { items: [1, 2, 3].map((i) => comment({ body: `Reply ${i}` })), nextCursor: null },
    });
    render(<PostPage postId={p.id} />);
    const article = await screen.findByRole("article");
    expect(within(article).getByText(p.body)).toBeTruthy();
    expect(await within(article).findAllByText(/^Reply \d$/)).toHaveLength(3);
    expect(within(article).queryByRole("button", { name: /View all/ })).toBeNull();
    expect(getPost).toHaveBeenCalledWith(p.id);
  });

  it("says the post is not available when the API answers 404, removed posts included", async () => {
    jest.mocked(getPost).mockResolvedValue(failure("not_found", 404));
    render(<PostPage postId="removed" />);
    expect(await screen.findByText("This post isn’t available. It may have been deleted.")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Go to your feed" }).getAttribute("href")).toBe("/home");
    expect(screen.queryByRole("article")).toBeNull();
  });

  it("offers to try again after another failure", async () => {
    jest.mocked(getPost).mockResolvedValueOnce(failure("internal_error", 500));
    jest.mocked(getPost).mockResolvedValueOnce({ ok: true, data: post({ body: "Back again" }) });
    render(<PostPage postId="x" />);
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Back again")).toBeTruthy();
  });
});

describe("Activity on the profile (FR-8.6)", () => {
  it("lists the latest 2 posts compactly, each opening the post, and Show all posts", async () => {
    const posts = [
      post({ author: ada, body: "Sharing our open dataset", likeCount: 24, commentCount: 3 }),
      post({ author: ada, body: "Slides from my talk", likeCount: 1, commentCount: 1 }),
      post({ author: ada, body: "An older post" }),
    ];
    jest.mocked(listUserPosts).mockResolvedValue(page(posts, "next"));
    render(<ActivitySection userId={adaId} />);
    const section = await screen.findByRole("region", { name: "Activity" });
    const items = within(section).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(within(items[0]).getByRole("link").getAttribute("href")).toBe(`/posts/${posts[0].id}`);
    expect(within(items[0]).getByText("Posted 2 h ago")).toBeTruthy();
    expect(within(items[0]).getByText("Sharing our open dataset")).toBeTruthy();
    expect(within(items[0]).getByText("24 likes · 3 comments")).toBeTruthy();
    expect(within(items[1]).getByText("1 like · 1 comment")).toBeTruthy();
    expect(within(section).getByRole("link", { name: "Show all posts" }).getAttribute("href")).toBe(`/profile/${adaId}/posts`);
    expect(screen.queryByText("An older post")).toBeNull();
    expect(listUserPosts).toHaveBeenCalledWith(adaId);
  });

  it("is left out on someone else's profile when there are no posts to show", async () => {
    jest.mocked(listUserPosts).mockResolvedValue(page([]));
    const { container } = render(<ActivitySection userId={bobId} />);
    await act(async () => {});
    expect(listUserPosts).toHaveBeenCalledWith(bobId);
    expect(container.textContent).toBe("");
    expect(screen.queryByRole("region", { name: "Activity" })).toBeNull();
  });

  it("asks the owner to share an update when they have none", async () => {
    jest.mocked(listUserPosts).mockResolvedValue(page([]));
    render(<ActivitySection userId={adaId} own />);
    expect(await screen.findByText(/You haven’t posted yet/)).toBeTruthy();
  });

  it("shortens long text at a word and names attachments for a post without text", () => {
    expect(snippet(post({ body: `${"word ".repeat(60)}end` }))).toMatch(/^word( word)+…$/);
    expect(snippet(post({ body: "", attachments: [{ kind: "image" } as never, { kind: "image" } as never] }))).toBe(
      "Shared 2 images",
    );
    expect(snippet(post({ body: "<b>x</b>" }))).toBe("<b>x</b>");
  });

  it("words the time", () => {
    const now = new Date("2026-12-03T12:00:00Z");
    expect(postedWhen("2026-12-03T11:59:30Z", now)).toBe("Posted just now");
    expect(postedWhen("2026-12-03T10:00:00Z", now)).toBe("Posted 2 h ago");
    expect(postedWhen("2026-11-01T10:00:00Z", now)).toMatch(/^Posted on /);
  });
});

describe("UserPostsPage (/profile/[id]/posts)", () => {
  it("shows the user's posts as full post cards, by cursor", async () => {
    jest.mocked(listUserPosts).mockResolvedValueOnce(page([post({ body: "First" })], "c1"));
    jest.mocked(listUserPosts).mockResolvedValueOnce(page([post({ body: "Second" })]));
    render(<UserPostsPage userId={bobId} />);
    expect(await screen.findByRole("article")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show more posts" }));
    expect(await screen.findByText("Second")).toBeTruthy();
    expect(listUserPosts).toHaveBeenLastCalledWith(bobId, "c1");
    expect(screen.getByRole("link", { name: "Back to profile" }).getAttribute("href")).toBe(`/profile/${bobId}`);
  });

  it("says why there is nothing for someone who is not a connection", async () => {
    jest.mocked(listUserPosts).mockResolvedValue(page([]));
    render(<UserPostsPage userId={bobId} />);
    expect(await screen.findByText(/Only the author’s connections see their posts/)).toBeTruthy();
  });
});

describe("HomeFeed on a phone (Home_m.html)", () => {
  const original = window.matchMedia;
  beforeEach(() => {
    window.matchMedia = jest.fn((query: string) => ({
      matches: query === "(max-width: 640px)",
      media: query,
      addEventListener: jest.fn(),
      removeEventListener: jest.fn(),
    })) as unknown as typeof window.matchMedia;
  });
  afterEach(() => {
    window.matchMedia = original;
  });

  it("opens the composer full screen", async () => {
    jest.mocked(getFeed).mockResolvedValue(page([]));
    render(<HomeFeed />);
    await screen.findByText(/Your feed is empty/);
    expect(screen.queryByRole("textbox", { name: "Post text" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /Share an update/ }));
    const dialog = screen.getByRole("dialog", { name: "Share an update" });
    expect(dialog.className).toContain("h-dvh");
    expect(within(dialog).getByRole("textbox", { name: "Post text" })).toBeTruthy();
  });
});
