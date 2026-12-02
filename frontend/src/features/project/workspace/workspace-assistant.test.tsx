import "@/test/dialog-polyfill";
import "@/test/codemirror";

import { EditorView } from "@codemirror/view";
import { act, fireEvent, render, screen, within } from "@testing-library/react";

import {
  acceptConsent,
  type AssistantConsent,
  type AssistantDraft,
  type AssistantExplanation,
  type AssistantStatus,
  draftText,
  explainError,
  getConsent,
  getStatus,
  recordOutcome,
  withdrawConsent,
} from "@/features/assistant/api";
import { resetTime, unavailableText } from "@/features/assistant/use-assistant";

import { getProject, listProjectMembers, updateProject } from "../api";
import { createCollabTicket, listFiles, saveContent } from "../files/api";
import { textFile, tree } from "../files/test-files";
import { project, projectID } from "../test-projects";
import { type Compile, fetchPdf, getLatestCompile } from "./compile/api";
import { compile } from "./compile/test-compiles";
import { FakeHub } from "./collab/fake-hub";
import type { LinkFactory } from "./collab/link";
import { WorkspacePage } from "./workspace-page";

// The writing assistant in the workspace (slice 26, AI-7.1, AI-7.3, AI-8.1 to AI-8.5): consent,
// the explanation of a compile's first error and its fix through the live editor, drafts,
// the daily limit and an unavailable model. The sync server is the in-memory FakeHub.

jest.mock("../api", () => ({
  ...jest.requireActual("../api"),
  getProject: jest.fn(),
  listProjectMembers: jest.fn(),
  updateProject: jest.fn(),
  getRecommendedVenues: jest.fn(),
}));
jest.mock("./compile/api", () => ({
  ...jest.requireActual("./compile/api"),
  startCompile: jest.fn(),
  getLatestCompile: jest.fn(),
  getCompile: jest.fn(),
  fetchPdf: jest.fn(),
}));
jest.mock("./compile/pdf/load-pdf", () => ({
  openPdf: jest.fn(async () => ({ numPages: 1, loadingTask: { destroy: async () => {} } })),
  pageSizes: async () => [{ width: 600, height: 800 }],
  renderPage: () => ({ canvas: document.createElement("canvas"), done: Promise.resolve(), cancel: () => {} }),
  renderText: () => ({ done: Promise.resolve(), cancel: () => {} }),
}));
jest.mock("@/features/realtime/socket", () => ({ onRealtimeEvent: () => () => {}, onConnected: () => () => {} }));
const mockLink: { current: LinkFactory } = {
  current: () => {
    throw new Error("no hub");
  },
};
jest.mock("./collab/link", () => ({ hocuspocusLink: (o: Parameters<LinkFactory>[0]) => mockLink.current(o) }));
jest.mock("@/features/auth/session", () => ({ useSession: () => ({ status: "signedIn", user: { id: "u-me" } }) }));
jest.mock("../files/api", () => ({
  ...jest.requireActual("../files/api"),
  createCollabTicket: jest.fn(),
  listFiles: jest.fn(),
  getFile: jest.fn(),
  saveContent: jest.fn(),
}));
jest.mock("@/features/moderation/warning-banner", () => ({ WarningBanner: () => null }));
jest.mock("@/features/assistant/api", () => ({
  getConsent: jest.fn(),
  acceptConsent: jest.fn(),
  withdrawConsent: jest.fn(),
  getStatus: jest.fn(),
  explainError: jest.fn(),
  draftText: jest.fn(),
  recordOutcome: jest.fn(),
}));

const main = textFile("t-main", "main.tex");
const intro = textFile("t-intro", "intro.tex");
const mainText = "\\documentclass{article}\n\\begin{document}\n\\shapplot{fig}\nText.\n\\end{document}";
const texts: Record<string, string> = { [main.id]: mainText, [intro.id]: "\\section{Intro}\n\\cite{x" };

const me = { id: "u-me", name: "Me Myself" };
const notice = "Before you use the writing assistant\n\nWhen you ask the assistant for help, ResearchSphere sends text to Groq.\n\n- To explain a compile error, it sends 20 lines.";
const v1 = "0123456789abcdef0123456789abcdef";
const v2 = "fedcba9876543210fedcba9876543210";
const resetsAt = "2026-12-02T18:00:00Z";

function consent(accepted: boolean, noticeVersion = v1, text = notice): AssistantConsent {
  return { accepted, acceptedAt: accepted ? "2026-12-01T10:00:00Z" : null, noticeVersion, available: true, provider: "Groq", notice: text };
}
function status(patch: Partial<AssistantStatus> = {}): AssistantStatus {
  return { available: true, consented: true, limit: 30, used: 23, remaining: 7, resetsAt, ...patch };
}
const fix = { file: "main.tex", fromLine: 3, toLine: 3, original: "\\shapplot{fig}", replacement: "\\includegraphics{fig}" };
function explanation(patch: Partial<AssistantExplanation> = {}): AssistantExplanation {
  return {
    requestId: "r-explain",
    explanation: "\\shapplot is not a LaTeX command. You probably meant to include the figure.",
    suggestedFix: fix,
    label: "AI-generated",
    model: "llama",
    ...patch,
  };
}
function draft(kind: AssistantDraft["kind"], patch: Partial<AssistantDraft> = {}): AssistantDraft {
  return {
    requestId: `r-${kind}`,
    kind,
    ...(kind === "keywords" ? { keywords: ["screen use", "eye strain"] } : { text: kind === "title" ? "Detecting CVS early" : "We study screen use." }),
    label: "AI-generated",
    model: "llama",
    ...patch,
  };
}
const failed = (id = "c1", errors: Compile["errors"] = [
  { severity: "error", file: "main.tex", line: 3, message: "Undefined control sequence" },
  { severity: "error", file: "main.tex", line: 4, message: "Second error" },
]): Compile => compile(id, { status: "failed", startedAt: "2026-11-23T10:00:01Z", finishedAt: "2026-11-23T10:00:05Z", hasLog: true, errors });

let hub: FakeHub;
let tickets = 0;

beforeEach(() => {
  hub = new FakeHub();
  for (const f of [main, intro]) hub.seed(f.id, texts[f.id]);
  hub.roles.set(me.id, "owner");
  mockLink.current = hub.link(me);
  jest.mocked(createCollabTicket).mockImplementation(async () => ({
    ok: true,
    data: { ticket: `t-${++tickets}`, expiresAt: "", role: hub.roles.get(me.id) ?? "viewer", displayName: me.name, epoch: null },
  }));
  jest.mocked(listProjectMembers).mockResolvedValue({ ok: false, code: "internal_error", message: "x" });
  jest.mocked(listFiles).mockResolvedValue({ ok: true, data: tree([main, intro]) });
  jest.mocked(getLatestCompile).mockResolvedValue({ ok: true, data: failed() });
  jest.mocked(fetchPdf).mockResolvedValue({ ok: false, code: "no_pdf", message: "no PDF" });
  jest.mocked(getStatus).mockResolvedValue({ ok: true, data: status() });
  jest.mocked(getConsent).mockResolvedValue({ ok: true, data: consent(true) });
  jest.mocked(acceptConsent).mockImplementation(async (version) => ({ ok: true, data: consent(true, version) }));
  jest.mocked(withdrawConsent).mockResolvedValue({ ok: true, data: null });
  jest.mocked(explainError).mockResolvedValue({ ok: true, data: explanation() });
  jest.mocked(draftText).mockImplementation(async (_p, kind) => ({ ok: true, data: draft(kind) }));
  jest.mocked(recordOutcome).mockResolvedValue({ ok: true, data: null });
});
afterEach(() => {
  jest.useRealTimers();
  jest.clearAllMocks();
});

async function renderWorkspace(role: "owner" | "editor" | "viewer" = "owner") {
  jest.mocked(getProject).mockResolvedValue({ ok: true, data: project({ myRole: role }) });
  hub.roles.set(me.id, role);
  render(<WorkspacePage projectId={projectID} />);
  const box = await screen.findByRole("textbox", { name: role === "viewer" ? "main.tex, view only" : "Editing main.tex" });
  // The latest compile is read once the workspace is open.
  await screen.findByRole("heading", { name: /Compile errors/ });
  return EditorView.findFromDOM(box)!;
}

const flush = () => act(async () => {
  await new Promise((r) => setTimeout(r, 0));
});

async function explainFirst() {
  const button = await screen.findByRole("button", { name: "Explain this error" });
  await act(async () => fireEvent.click(button));
}

const panel = () => screen.getByRole("region", { name: "Explain this error" });

async function openDraft(name: "Draft a title" | "Draft an abstract" | "Suggest keywords") {
  fireEvent.click(within(screen.getByRole("banner")).getByRole("button", { name: "Assistant" }));
  await act(async () => fireEvent.click(screen.getByRole("menuitem", { name })));
  return screen.getByRole("dialog", { name: "Assistant" });
}

describe("assistant consent (AI-8.3)", () => {
  it("shows the notice before the first use and sends nothing until the user agrees", async () => {
    jest.mocked(getConsent).mockResolvedValue({ ok: true, data: consent(false) });
    await renderWorkspace();
    await explainFirst();
    const dialog = screen.getByRole("dialog", { name: "Before you use the assistant" });
    expect(within(dialog).getByTestId("assistant-notice").textContent).toBe(notice);
    expect(within(dialog).getByText("Groq")).toBeTruthy();
    expect(explainError).not.toHaveBeenCalled();
    await act(async () => fireEvent.click(within(dialog).getByRole("button", { name: "Agree" })));
    expect(acceptConsent).toHaveBeenCalledWith(v1);
    expect(explainError).toHaveBeenCalledWith(projectID, "c1");
    expect(screen.queryByRole("dialog", { name: "Before you use the assistant" })).toBeNull();
    expect(await within(panel()).findByText(/is not a LaTeX command/)).toBeTruthy();
  });

  it("sends nothing on Not now", async () => {
    jest.mocked(getConsent).mockResolvedValue({ ok: true, data: consent(false) });
    await renderWorkspace();
    await explainFirst();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Not now" })));
    expect(screen.queryByRole("dialog", { name: "Before you use the assistant" })).toBeNull();
    expect(acceptConsent).not.toHaveBeenCalled();
    expect(explainError).not.toHaveBeenCalled();
    expect(screen.queryByRole("region", { name: "Explain this error" })).toBeNull();
  });

  it("shows the new notice when it changed before Agree, and agrees to that one", async () => {
    jest.mocked(getConsent).mockResolvedValueOnce({ ok: true, data: consent(false) }).mockResolvedValue({ ok: true, data: consent(false, v2, `${notice} New.`) });
    jest.mocked(acceptConsent).mockResolvedValueOnce({ ok: false, code: "notice_changed", message: "Read the notice again." });
    await renderWorkspace();
    await explainFirst();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Agree" })));
    const dialog = screen.getByRole("dialog", { name: "Before you use the assistant" });
    expect(within(dialog).getByText(/The notice has changed/)).toBeTruthy();
    expect(within(dialog).getByTestId("assistant-notice").textContent).toBe(`${notice} New.`);
    expect(explainError).not.toHaveBeenCalled();
    await act(async () => fireEvent.click(within(dialog).getByRole("button", { name: "Agree" })));
    expect(acceptConsent).toHaveBeenLastCalledWith(v2);
    expect(explainError).toHaveBeenCalledTimes(1);
  });

  it("asks again when the server says the notice changed since the user agreed, then retries", async () => {
    jest.mocked(getConsent).mockResolvedValueOnce({ ok: true, data: consent(true) }).mockResolvedValue({ ok: true, data: consent(false, v2) });
    jest.mocked(draftText).mockResolvedValueOnce({ ok: false, code: "consent_required", message: "Agree first." });
    await renderWorkspace();
    await openDraft("Draft an abstract");
    const dialog = screen.getByRole("dialog", { name: "Before you use the assistant" });
    expect(within(dialog).getByText(/The notice has changed/)).toBeTruthy();
    await act(async () => fireEvent.click(within(dialog).getByRole("button", { name: "Agree" })));
    expect(acceptConsent).toHaveBeenCalledWith(v2);
    expect(draftText).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("textbox", { name: "Suggested abstract" })).toHaveProperty("value", "We study screen use.");
  });

  it("withdraws the agreement from the panel, and the next use asks again", async () => {
    await renderWorkspace();
    fireEvent.click(within(screen.getByRole("banner")).getByRole("button", { name: "Assistant" }));
    await act(async () => fireEvent.click(screen.getByRole("menuitem", { name: "Open the assistant panel" })));
    const sheet = screen.getByRole("dialog", { name: "Assistant" });
    jest.mocked(getStatus).mockResolvedValue({ ok: true, data: status({ consented: false }) });
    jest.mocked(getConsent).mockResolvedValue({ ok: true, data: consent(false) });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Withdraw agreement" })));
    expect(withdrawConsent).toHaveBeenCalledTimes(1);
    expect(within(sheet).getByText(/Agreement withdrawn/)).toBeTruthy();
    expect(within(sheet).queryByRole("button", { name: "Withdraw agreement" })).toBeNull();
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Draft a title" })));
    expect(screen.getByRole("dialog", { name: "Before you use the assistant" })).toBeTruthy();
    expect(draftText).not.toHaveBeenCalled();
  });
});

describe("explain an error (AI-7.1) and apply its fix (AI-7.3)", () => {
  it("offers the explanation on the first error only, of a finished compile", async () => {
    await renderWorkspace();
    expect(await screen.findAllByRole("button", { name: "Explain this error" })).toHaveLength(1);
    const first = within(screen.getByRole("list", { name: "Errors and warnings" })).getAllByRole("listitem")[0];
    expect(within(first).getByRole("button", { name: "Explain this error" })).toBeTruthy();
  });

  it.each([
    ["the first item is a warning", failed("c1", [{ severity: "warning", file: "main.tex", line: 1, message: "Overfull" }, { severity: "error", file: "main.tex", line: 3, message: "E" }])],
    ["the compile is still running", compile("c1", { status: "running", startedAt: new Date().toISOString() })],
  ])("offers nothing when %s", async (_name, c) => {
    jest.mocked(getLatestCompile).mockResolvedValue({ ok: true, data: c });
    await renderWorkspace();
    await flush();
    expect(screen.queryByRole("button", { name: "Explain this error" })).toBeNull();
  });

  it("counts the seconds while it waits, then shows the explanation labelled AI-generated", async () => {
    let answer: (v: { ok: true; data: AssistantExplanation }) => void = () => {};
    jest.mocked(explainError).mockImplementation(() => new Promise((r) => (answer = r)));
    await renderWorkspace();
    await screen.findByRole("button", { name: "Explain this error" });
    jest.useFakeTimers();
    await explainFirst();
    expect(screen.getByTestId("explain-elapsed").textContent).toBe("Explaining… 0 s");
    expect(screen.getByRole("button", { name: "Explain this error" })).toHaveProperty("disabled", true);
    act(() => jest.advanceTimersByTime(3000));
    expect(screen.getByTestId("explain-elapsed").textContent).toBe("Explaining… 3 s");
    await act(async () => answer({ ok: true, data: explanation({ suggestedFix: null }) }));
    expect(screen.queryByTestId("explain-elapsed")).toBeNull();
    expect(within(panel()).getByText("AI-generated")).toBeTruthy();
    expect(within(panel()).getByText(/is not a LaTeX command/)).toBeTruthy();
  });

  it("asks whether an explanation without a fix helped, and records the answer once", async () => {
    jest.mocked(explainError).mockResolvedValue({ ok: true, data: explanation({ suggestedFix: null }) });
    await renderWorkspace();
    await explainFirst();
    const helpful = within(panel()).getByRole("group", { name: "Was this helpful?" });
    fireEvent.click(within(helpful).getByRole("button", { name: "No" }));
    expect(recordOutcome).toHaveBeenCalledWith("r-explain", "rejected");
    expect(within(panel()).queryByRole("group", { name: "Was this helpful?" })).toBeNull();
    expect(recordOutcome).toHaveBeenCalledTimes(1);
  });

  it("shows the fix as old and new lines, and does not ask whether it helped", async () => {
    await renderWorkspace();
    await explainFirst();
    const diff = within(panel()).getByRole("group", { name: "Suggested fix for main.tex, lines 3 to 3" });
    expect(within(diff).getAllByTestId("fix-removed").map((l) => l.textContent)).toEqual(["Remove: - \\shapplot{fig}"]);
    expect(within(diff).getAllByTestId("fix-added").map((l) => l.textContent)).toEqual(["Add: + \\includegraphics{fig}"]);
    expect(within(panel()).queryByRole("group", { name: "Was this helpful?" })).toBeNull();
    // Nothing changes until the user chooses.
    expect(hub.text(main.id)).toBe(mainText);
    expect(recordOutcome).not.toHaveBeenCalled();
  });

  it("applies the fix through the live editor as one step that one Undo takes back", async () => {
    const view = await renderWorkspace();
    await explainFirst();
    // Typing just before: the fix must not merge with it into one undo step.
    act(() => view.dispatch({ changes: { from: view.state.doc.length, insert: "\n% note" } }));
    await act(async () => fireEvent.click(within(panel()).getByRole("button", { name: "Apply fix (undoable)" })));
    const fixed = mainText.replace("\\shapplot{fig}", "\\includegraphics{fig}") + "\n% note";
    expect(view.state.doc.toString()).toBe(fixed);
    expect(hub.text(main.id)).toBe(fixed);
    expect(recordOutcome).toHaveBeenCalledWith("r-explain", "accepted");
    expect(within(panel()).getByText(/Fix applied/)).toBeTruthy();
    expect(within(panel()).queryByRole("button", { name: "Apply fix (undoable)" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(view.state.doc.toString()).toBe(`${mainText}\n% note`);
  });

  it("refuses the fix when its lines changed since the compile, and Dismiss records rejected", async () => {
    const view = await renderWorkspace();
    await explainFirst();
    const at = view.state.doc.toString().indexOf("{fig}");
    act(() => view.dispatch({ changes: { from: at + 1, to: at + 4, insert: "chart" } }));
    const before = view.state.doc.toString();
    await act(async () => fireEvent.click(within(panel()).getByRole("button", { name: "Apply fix (undoable)" })));
    expect(within(panel()).getByText(/The lines changed since this compile/)).toBeTruthy();
    expect(view.state.doc.toString()).toBe(before);
    expect(recordOutcome).not.toHaveBeenCalled();
    fireEvent.click(within(panel()).getByRole("button", { name: "Dismiss" }));
    expect(recordOutcome).toHaveBeenCalledWith("r-explain", "rejected");
    expect(within(panel()).queryByRole("group", { name: /Suggested fix/ })).toBeNull();
  });

  it("opens the fix's file when it is not open, then applies the fix there", async () => {
    jest.mocked(getLatestCompile).mockResolvedValue({
      ok: true,
      data: failed("c1", [{ severity: "error", file: "intro.tex", line: 2, message: "Runaway argument" }]),
    });
    jest.mocked(explainError).mockResolvedValue({
      ok: true,
      data: explanation({ suggestedFix: { file: "intro.tex", fromLine: 2, toLine: 2, original: "\\cite{x", replacement: "\\cite{x}" } }),
    });
    await renderWorkspace();
    await explainFirst();
    await act(async () => fireEvent.click(within(panel()).getByRole("button", { name: "Apply fix (undoable)" })));
    const box = await screen.findByRole("textbox", { name: "Editing intro.tex" });
    await flush();
    expect(EditorView.findFromDOM(box)!.state.doc.toString()).toBe("\\section{Intro}\n\\cite{x}");
    expect(hub.text(main.id)).toBe(mainText);
    expect(recordOutcome).toHaveBeenCalledWith("r-explain", "accepted");
  });

  it("says when the lines around the error were not kept, and records nothing", async () => {
    jest.mocked(explainError).mockResolvedValue({ ok: false, code: "error_context_unavailable", message: "The lines around this error were not kept." });
    await renderWorkspace();
    await explainFirst();
    expect(within(panel()).getByRole("alert").textContent).toBe("The lines around this error were not kept.");
    expect(recordOutcome).not.toHaveBeenCalled();
  });
});

describe("drafts (AI-8.1, AI-8.2)", () => {
  beforeEach(() => {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: jest.fn(async () => {}) } });
  });

  function expectNoFileWritten() {
    expect(hub.text(main.id)).toBe(mainText);
    expect(saveContent).not.toHaveBeenCalled();
  }

  it("drafts an abstract as an AI-generated suggestion and Accept changes the project's abstract after a confirm", async () => {
    await renderWorkspace("editor");
    const sheet = await openDraft("Draft an abstract");
    expect(draftText).toHaveBeenCalledWith(projectID, "abstract");
    expect(sheet.className).toContain("max-[640px]:mt-auto");
    expect(within(sheet).getByText("AI-generated")).toBeTruthy();
    fireEvent.click(within(sheet).getByRole("button", { name: "Accept" }));
    expect(updateProject).not.toHaveBeenCalled();
    jest.mocked(updateProject).mockResolvedValue({ ok: true, data: project({ myRole: "editor", abstract: "We study screen use." }) });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Replace abstract" })));
    expect(updateProject).toHaveBeenCalledWith(projectID, { abstract: "We study screen use." });
    expect(recordOutcome).toHaveBeenCalledWith("r-abstract", "accepted");
    expect(within(sheet).getByText("The project’s abstract was updated.")).toBeTruthy();
    expectNoFileWritten();
  });

  it("records edited when the editor changed the draft before accepting it", async () => {
    await renderWorkspace();
    const sheet = await openDraft("Draft an abstract");
    fireEvent.change(within(sheet).getByRole("textbox", { name: "Suggested abstract" }), { target: { value: "We study screen use in students." } });
    fireEvent.click(within(sheet).getByRole("button", { name: "Accept" }));
    jest.mocked(updateProject).mockResolvedValue({ ok: true, data: project() });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Replace abstract" })));
    expect(updateProject).toHaveBeenCalledWith(projectID, { abstract: "We study screen use in students." });
    expect(recordOutcome).toHaveBeenCalledWith("r-abstract", "edited");
    expectNoFileWritten();
  });

  it("records rejected on Reject, and when the panel closes on an undecided draft", async () => {
    await renderWorkspace();
    let sheet = await openDraft("Draft an abstract");
    fireEvent.click(within(sheet).getByRole("button", { name: "Reject" }));
    expect(recordOutcome).toHaveBeenLastCalledWith("r-abstract", "rejected");
    expect(within(sheet).queryByRole("textbox", { name: "Suggested abstract" })).toBeNull();

    jest.mocked(draftText).mockResolvedValue({ ok: true, data: draft("title", { requestId: "r-title-2" }) });
    sheet = screen.getByRole("dialog", { name: "Assistant" });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Draft a title" })));
    fireEvent.click(within(sheet).getByRole("button", { name: "Close" }));
    expect(recordOutcome).toHaveBeenLastCalledWith("r-title-2", "rejected");
    expect(updateProject).not.toHaveBeenCalled();
    expectNoFileWritten();
  });

  it("lets the owner accept a title, which the bar then shows", async () => {
    await renderWorkspace("owner");
    const sheet = await openDraft("Draft a title");
    fireEvent.click(within(sheet).getByRole("button", { name: "Accept" }));
    jest.mocked(updateProject).mockResolvedValue({ ok: true, data: project({ title: "Detecting CVS early" }) });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Replace title" })));
    expect(updateProject).toHaveBeenCalledWith(projectID, { title: "Detecting CVS early" });
    expect(recordOutcome).toHaveBeenCalledWith("r-title", "accepted");
    expect(within(screen.getByRole("banner")).getByRole("link", { name: /Back to project/ }).textContent).toContain("Detecting CVS early");
    expectNoFileWritten();
  });

  it("gives an editor's title Copy and no Accept, since only the owner changes the title", async () => {
    await renderWorkspace("editor");
    const sheet = await openDraft("Draft a title");
    expect(within(sheet).queryByRole("button", { name: "Accept" })).toBeNull();
    expect(within(sheet).getByText("Only the project owner can change the title.")).toBeTruthy();
    fireEvent.change(within(sheet).getByRole("textbox", { name: "Suggested title" }), { target: { value: "Detecting CVS" } });
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Copy" })));
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith("Detecting CVS");
    expect(recordOutcome).toHaveBeenCalledWith("r-title", "edited");
    expect(updateProject).not.toHaveBeenCalled();
  });

  it("copies keywords, one a line, as a list", async () => {
    await renderWorkspace();
    const sheet = await openDraft("Suggest keywords");
    expect(draftText).toHaveBeenCalledWith(projectID, "keywords");
    const box = within(sheet).getByRole("textbox", { name: "Suggested keywords, one a line" });
    expect(box).toHaveProperty("value", "screen use\neye strain");
    expect(within(sheet).queryByRole("button", { name: "Accept" })).toBeNull();
    await act(async () => fireEvent.click(within(sheet).getByRole("button", { name: "Copy" })));
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith("screen use, eye strain");
    expect(recordOutcome).toHaveBeenCalledWith("r-keywords", "accepted");
    expect(within(sheet).getByText("Keywords copied.")).toBeTruthy();
    expectNoFileWritten();
  });

  it("says when the main file holds no text to draft from", async () => {
    jest.mocked(draftText).mockResolvedValue({ ok: false, code: "document_empty", message: "The main file has no text after the preamble." });
    await renderWorkspace();
    const sheet = await openDraft("Draft an abstract");
    expect(within(sheet).getByRole("alert").textContent).toBe("The main file has no text after the preamble.");
    expect(recordOutcome).not.toHaveBeenCalled();
  });
});

describe("daily limit and availability (AI-8.5)", () => {
  async function openPanel() {
    fireEvent.click(within(screen.getByRole("banner")).getByRole("button", { name: "Assistant" }));
    await act(async () => fireEvent.click(screen.getByRole("menuitem", { name: "Open the assistant panel" })));
    return screen.getByRole("dialog", { name: "Assistant" });
  }
  const draftButtons = (sheet: HTMLElement) => within(within(sheet).getByRole("group", { name: "Draft from the main file" })).getAllByRole("button");

  it("shows the requests left today", async () => {
    await renderWorkspace();
    const sheet = await openPanel();
    expect(within(sheet).getByTestId("assistant-quota").textContent).toBe("7 of 30 left today");
  });

  it("disables every action with the reset time when none are left; editing and compiling still work", async () => {
    jest.mocked(getStatus).mockResolvedValue({ ok: true, data: status({ used: 30, remaining: 0 }) });
    const view = await renderWorkspace();
    const sheet = await openPanel();
    expect(draftButtons(sheet).every((b) => (b as HTMLButtonElement).disabled)).toBe(true);
    expect(within(sheet).getByText(/Daily assistant limit reached/).closest("p")!.textContent).toContain(`Resets at ${resetTime(resetsAt)}`);
    fireEvent.click(within(sheet).getByRole("button", { name: "Close" }));
    expect(screen.getByRole("button", { name: "Explain this error" })).toHaveProperty("disabled", true);
    expect(screen.getByRole("button", { name: "Compile" })).toHaveProperty("disabled", false);
    expect(view.state.readOnly).toBe(false);
  });

  it("disables the actions when a request meets the limit, with the time it resets", async () => {
    const later = new Date(Date.now() + 3_600_000).toISOString();
    jest.mocked(draftText).mockResolvedValue({ ok: false, code: "assistant_limit_reached", message: "Limit reached.", resetsAt: later });
    await renderWorkspace();
    const sheet = await openDraft("Draft an abstract");
    expect(draftButtons(sheet).every((b) => (b as HTMLButtonElement).disabled)).toBe(true);
    expect(within(sheet).getByText(/Daily assistant limit reached/).closest("p")!.textContent).toContain(`Resets at ${resetTime(later)}`);
  });

  it("shows the server's words when the assistant is unavailable, and the rest keeps working", async () => {
    jest.mocked(explainError).mockResolvedValue({ ok: false, code: "assistant_unavailable", message: "The assistant has reached today's limit." });
    await renderWorkspace();
    await explainFirst();
    expect(screen.getAllByText("The assistant has reached today's limit.").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Compile" })).toHaveProperty("disabled", false);
    expect(screen.getByRole("textbox", { name: "Editing main.tex" })).toBeTruthy();
  });

  it("says the assistant is not available, and disables it, when no model is configured", async () => {
    jest.mocked(getStatus).mockResolvedValue({ ok: true, data: status({ available: false, consented: false }) });
    await renderWorkspace();
    const sheet = await openPanel();
    expect(within(sheet).getByText(unavailableText)).toBeTruthy();
    expect(within(sheet).queryByTestId("assistant-quota")).toBeNull();
    expect(draftButtons(sheet).every((b) => (b as HTMLButtonElement).disabled)).toBe(true);
  });
});

describe("viewers (SRS 2.3)", () => {
  it("see nothing of the assistant and send nothing", async () => {
    await renderWorkspace("viewer");
    await flush();
    expect(within(screen.getByRole("banner")).queryByRole("button", { name: "Assistant" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Explain this error" })).toBeNull();
    expect(screen.queryByText("AI-generated")).toBeNull();
    for (const fn of [getStatus, getConsent, explainError, draftText, recordOutcome]) expect(fn).not.toHaveBeenCalled();
  });
});
