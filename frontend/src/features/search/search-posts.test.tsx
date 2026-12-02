import { act, fireEvent, render, screen, within } from "@testing-library/react";

import { setSearchDraftLength } from "@/components/app-shell/search-draft";
import { listComments, type PostSearchPage, type PostSearchResult, searchPosts } from "@/features/feed/api";
import { post } from "@/features/feed/test-posts";
import { searchProjects } from "@/features/project/api";

import { searchPeople } from "./api";
import { SearchPage } from "./search-page";

jest.mock("./api");
jest.mock("@/features/feed/api", () => ({
  ...jest.requireActual("@/features/feed/api"),
  searchPosts: jest.fn(),
  listComments: jest.fn(),
}));
jest.mock("@/features/feed/use-viewer", () => ({ useViewer: () => jest.requireActual("@/features/feed/test-posts").viewer }));
jest.mock("@/features/project/api", () => ({
  ...jest.requireActual("@/features/project/api"),
  searchProjects: jest.fn(),
}));
jest.mock("@/features/social/api");
jest.mock("@/features/social/pending-invitations");
jest.mock("@/features/notification/badges");
const mockSearchPosts = jest.mocked(searchPosts);
const mockPush = jest.fn();
let mockSearch = "";
jest.mock("next/navigation", () => ({
  useRouter: () => ({ push: mockPush }),
  useSearchParams: () => new URLSearchParams(mockSearch),
}));

const byText: PostSearchResult = { ...post({ body: "Dry-eye diary study recruiting" }), matchedOn: "text" };
const byMeaning: PostSearchResult = { ...post({ body: "Looking for tear film volunteers" }), matchedOn: "meaning" };

function resultPage(over: Partial<PostSearchPage> = {}): PostSearchPage {
  return { mode: "hybrid", items: [byText, byMeaning], total: 2, page: 1, pageSize: 20, ...over };
}

let consoleError: jest.SpyInstance;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error");
  mockPush.mockReset();
  mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage() });
  jest.mocked(listComments).mockResolvedValue({ ok: true, data: { items: [], nextCursor: null } });
  act(() => setSearchDraftLength(0));
});
afterEach(() => {
  expect(consoleError).not.toHaveBeenCalled();
  consoleError.mockRestore();
  jest.resetAllMocks();
});

function renderAt(search: string) {
  mockSearch = search;
  return render(<SearchPage />);
}

describe("SearchPage, Posts tab (AI-5.3)", () => {
  it("searches posts by meaning and shows them as post cards", async () => {
    renderAt("q=dry%20eye&type=posts");
    const articles = await screen.findAllByRole("article");
    expect(articles).toHaveLength(2);
    expect(within(articles[0]).getByText("Dry-eye diary study recruiting")).toBeTruthy();
    expect(within(articles[0]).queryByText("Related by meaning")).toBeNull();
    expect(within(articles[1]).getByText("Related by meaning")).toBeTruthy();
    expect(mockSearchPosts).toHaveBeenCalledWith({ q: "dry eye", page: 1, keywordOnly: false });
    expect(searchPeople).not.toHaveBeenCalled();
    expect(searchProjects).not.toHaveBeenCalled();
    expect(screen.getByText("2 posts · page 1 of 1")).toBeTruthy();
    expect(screen.getByText("Results include posts that match the meaning of your search.")).toBeTruthy();
    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((t) => t.getAttribute("aria-selected"))).toEqual(["false", "false", "true"]);
    expect(screen.queryByText("Institution")).toBeNull();
  });

  it("searches by keyword only in keyword mode, and the mode switch keeps the tab", async () => {
    mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage({ mode: "keyword" }) });
    renderAt("q=diary&type=posts&mode=keyword");
    await screen.findAllByRole("article");
    expect(mockSearchPosts).toHaveBeenCalledWith({ q: "diary", page: 1, keywordOnly: true });
    expect(screen.queryByText(/Results include posts/)).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: /By meaning/ }));
    expect(mockPush).toHaveBeenCalledWith("/search?q=diary&type=posts");
  });

  it("opens the Posts tab from People, keeping the text and the mode", async () => {
    jest.mocked(searchPeople).mockResolvedValue({
      ok: true,
      data: { mode: "keyword", items: [], total: 0, page: 1, pageSize: 20, fuzzy: false, correctedQuery: null, facets: { institutions: [], interests: [] } },
    } as never);
    renderAt("q=diary&mode=keyword");
    fireEvent.click(screen.getByRole("tab", { name: "Posts" }));
    expect(mockPush).toHaveBeenCalledWith("/search?q=diary&type=posts&mode=keyword");
    await screen.findByText(/No people|match/);
  });

  it("shows the fallback banner when the AI service did not answer", async () => {
    mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage({ mode: "keyword_fallback" }) });
    renderAt("q=diary&type=posts");
    await screen.findAllByRole("article");
    expect(screen.getByRole("status").textContent).toBe("Smart search is unavailable right now. Showing keyword matches.");
  });

  it("links the pages, keeping the tab", async () => {
    mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage({ total: 45, page: 2 }) });
    renderAt("q=diary&type=posts&page=2");
    await screen.findAllByRole("article");
    const pages = screen.getByRole("navigation", { name: "Pages" });
    expect(within(pages).getByRole("link", { name: "Next" }).getAttribute("href")).toBe("/search?q=diary&type=posts&page=3");
  });

  it.each([
    ["hybrid", "No posts found."],
    ["keyword", "No posts match “zzz”."],
  ] as const)("shows the %s empty state", async (mode, text) => {
    mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage({ mode, items: [], total: 0 }) });
    renderAt(`q=zzz&type=posts${mode === "keyword" ? "&mode=keyword" : ""}`);
    expect(await screen.findByRole("heading", { name: text })).toBeTruthy();
  });

  it("never renders a found post as HTML", async () => {
    const evil: PostSearchResult = { ...post({ body: "<script>alert(1)</script><b>x</b>" }), matchedOn: "text" };
    mockSearchPosts.mockResolvedValue({ ok: true, data: resultPage({ items: [evil], total: 1 }) });
    renderAt("q=alert&type=posts");
    const article = await screen.findByRole("article");
    expect(article.querySelector("script, b")).toBeNull();
    expect(within(article).getByText("<script>alert(1)</script><b>x</b>")).toBeTruthy();
  });
});
