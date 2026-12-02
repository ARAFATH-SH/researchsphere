import { diffLines, fixChange } from "./fix";

const doc = "\\documentclass{article}\n\\begin{document}\n\\shapplot{fig}\nText.\n\\end{document}";

describe("fixChange", () => {
  it("replaces whole lines when they still read as the compile read them", () => {
    const fix = { fromLine: 3, toLine: 3, original: "\\shapplot{fig}", replacement: "\\includegraphics{fig}" };
    const change = fixChange(doc, fix);
    expect(change).toEqual({ from: doc.indexOf("\\shapplot"), to: doc.indexOf("\nText."), insert: "\\includegraphics{fig}" });
    if (change === "stale") throw new Error("stale");
    expect(doc.slice(0, change.from) + change.insert + doc.slice(change.to)).toBe(doc.replace("\\shapplot{fig}", "\\includegraphics{fig}"));
  });

  it("replaces several lines, the last one without a newline", () => {
    const fix = { fromLine: 4, toLine: 5, original: "Text.\n\\end{document}", replacement: "Text.\n\n\\end{document}" };
    expect(fixChange(doc, fix)).toEqual({ from: doc.indexOf("Text."), to: doc.length, insert: "Text.\n\n\\end{document}" });
  });

  it("matches a file with CRLF line ends and keeps the CR outside the change", () => {
    const crlf = "a\r\nold\r\nc";
    const change = fixChange(crlf, { fromLine: 2, toLine: 2, original: "old", replacement: "new" });
    expect(change).toEqual({ from: 3, to: 6, insert: "new" });
  });

  it.each([
    ["the lines changed", { fromLine: 3, toLine: 3, original: "\\shapplot{other}" }],
    ["a line was added above", { fromLine: 2, toLine: 2, original: "\\shapplot{fig}" }],
    ["the range is past the end", { fromLine: 5, toLine: 6, original: "\\end{document}\n" }],
    ["the range starts at 0", { fromLine: 0, toLine: 1, original: "" }],
    ["the range is backwards", { fromLine: 3, toLine: 2, original: "" }],
  ])("is stale when %s", (_name, fix) => {
    expect(fixChange(doc, { ...fix, replacement: "x" })).toBe("stale");
  });
});

describe("diffLines", () => {
  it("splits the old and the new lines", () => {
    expect(diffLines({ original: "a\nb", replacement: "c" })).toEqual({ removed: ["a", "b"], added: ["c"] });
  });
});
