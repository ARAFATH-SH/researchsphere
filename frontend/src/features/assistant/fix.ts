import type { AssistantFix } from "./api";

// A suggested fix (AI-7.3) replaces whole lines fromLine to toLine (1-based, inclusive) of its
// file. original is those lines as the compile read them, joined by "\n" with no final newline;
// the fix applies only while the file still holds exactly that text there.

export type FixChange = { from: number; to: number; insert: string };

// lineStarts gives the offset at which each line of text begins.
function lineStarts(text: string): number[] {
  const starts = [0];
  for (let i = text.indexOf("\n"); i !== -1; i = text.indexOf("\n", i + 1)) starts.push(i + 1);
  return starts;
}

const noCR = (s: string) => s.replace(/\r$/gm, "");

// fixChange is the edit that applies fix to text, or "stale" when the lines it replaces are
// not there or no longer read as the compile read them.
export function fixChange(text: string, fix: Pick<AssistantFix, "fromLine" | "toLine" | "original" | "replacement">): FixChange | "stale" {
  const starts = lineStarts(text);
  const { fromLine, toLine } = fix;
  if (!Number.isInteger(fromLine) || !Number.isInteger(toLine) || fromLine < 1 || toLine < fromLine || toLine > starts.length) {
    return "stale";
  }
  const from = starts[fromLine - 1];
  // The end of toLine, before its line break (and a CR before it).
  let to = toLine < starts.length ? starts[toLine] - 1 : text.length;
  if (to > from && text[to - 1] === "\r") to--;
  if (noCR(text.slice(from, to)) !== noCR(fix.original)) return "stale";
  return { from, to, insert: fix.replacement };
}

// diffLines are the lines a fix removes and the lines it puts in, for showing it.
export function diffLines(fix: Pick<AssistantFix, "original" | "replacement">): { removed: string[]; added: string[] } {
  return { removed: noCR(fix.original).split("\n"), added: noCR(fix.replacement).split("\n") };
}
