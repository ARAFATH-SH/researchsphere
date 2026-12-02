import { formatBytes, kindOf, postErrorText, uploadErrorText } from "./api";
import { failure } from "./test-posts";

function named(name: string, type: string): File {
  return new File(["x"], name, { type });
}

describe("kindOf", () => {
  it.each([
    ["photo.jpg", "image/jpeg", "image"],
    ["photo.png", "image/png", "image"],
    ["photo.webp", "image/webp", "image"],
    ["paper.pdf", "application/pdf", "file"],
    ["notes.docx", "", "file"],
    ["slides.pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation", "file"],
    ["sheet.xlsx", "", "file"],
  ])("takes %s as an %s attachment", (name, type, kind) => {
    expect(kindOf(named(name, type))).toBe(kind);
  });

  it.each([
    ["anim.gif", "image/gif"],
    ["macro.docm", "application/vnd.ms-word.document.macroEnabled.12"],
    ["old.doc", "application/msword"],
    ["script.html", "text/html"],
    ["vector.svg", "image/svg+xml"],
  ])("refuses %s", (name, type) => {
    expect(kindOf(named(name, type))).toBeNull();
  });
});

describe("uploadErrorText", () => {
  it("names the size limit and the storage in use", () => {
    expect(uploadErrorText(failure("file_too_large", 413, { limitBytes: 10 << 20 }))).toBe(
      "This file is too large. The limit is 10 MB.",
    );
    expect(uploadErrorText(failure("storage_limit_reached", 413, { usedBytes: 1000 << 20, limitBytes: 1024 << 20 }))).toMatch(
      /^Your post attachments use 1000 MB of 1024 MB\./,
    );
  });

  it("explains a refused type, a damaged image and the upload limit", () => {
    expect(uploadErrorText(failure("unsupported_type", 415))).toMatch(/can’t be attached/);
    expect(uploadErrorText(failure("invalid_image", 400))).toMatch(/can’t be read/);
    expect(uploadErrorText(failure("rate_limited", 429, { retryAfter: 600 }))).toBe(
      "You’ve uploaded the most files allowed for now. Try again in 10 minutes.",
    );
  });

  it("falls back to the server's words for a code it does not know", () => {
    expect(uploadErrorText(failure("something_new", 400))).toBe("server says something_new");
  });
});

describe("postErrorText", () => {
  it("words the limits and the field refused", () => {
    expect(postErrorText(failure("rate_limited", 429, { retryAfter: 7200 }), "comment")).toBe(
      "You’ve reached today’s limit of comments. Try again in 2 hours.",
    );
    expect(postErrorText(failure("bad_request", 400, { field: "link.id" }))).toMatch(/no longer yours to link/);
    expect(postErrorText(failure("invalid_attachment", 400, { field: "attachmentIds" }))).toMatch(/can’t be used/);
  });
});

describe("formatBytes", () => {
  it.each([
    [1, "1 KB"],
    [2048, "2 KB"],
    [10 << 20, "10 MB"],
    [3.25 * (1 << 20), "3.2 MB"],
  ])("writes %d bytes as %s", (n, text) => {
    expect(formatBytes(n)).toBe(text);
  });
});
