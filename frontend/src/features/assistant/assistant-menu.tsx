"use client";

import { useEffect, useId, useRef, useState } from "react";

import { barButton } from "@/features/project/workspace/compile/downloads";

import type { AssistantDraftKind } from "./api";
import { draftActions } from "./assistant-panel";

// AssistantMenu is the workspace bar's "Assistant" menu (AI-8.1): the three drafts, and the
// panel itself, where the requests left today and the agreement are.
export function AssistantMenu({
  buttonId,
  onDraft,
  onOpenPanel,
}: {
  buttonId: string;
  onDraft: (kind: AssistantDraftKind) => void;
  onOpenPanel: () => void;
}) {
  const [open, setOpen] = useState(false);
  const menuId = useId();
  const button = useRef<HTMLButtonElement>(null);
  const items = useRef<(HTMLButtonElement | null)[]>([]);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    items.current[0]?.focus();
    const onDown = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [open]);

  function close(focus = true) {
    setOpen(false);
    if (focus) button.current?.focus();
  }

  const entries: readonly (readonly [string, () => void])[] = [
    ...draftActions.map(([kind, label]) => [label, () => onDraft(kind)] as const),
    ["Open the assistant panel", onOpenPanel],
  ];

  return (
    <div ref={box} className="relative">
      <button
        id={buttonId}
        ref={button}
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") {
            e.preventDefault();
            setOpen(true);
          }
        }}
        className={barButton}
      >
        Assistant
      </button>
      {open && (
        <div
          id={menuId}
          role="menu"
          aria-label="Assistant"
          onKeyDown={(e) => {
            const list = items.current.filter((x): x is HTMLButtonElement => x !== null);
            const at = list.indexOf(document.activeElement as HTMLButtonElement);
            if (e.key === "Escape") {
              e.preventDefault();
              close();
            } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
              e.preventDefault();
              const step = e.key === "ArrowDown" ? 1 : -1;
              list[(at + step + list.length) % list.length]?.focus();
            } else if (e.key === "Home" || e.key === "End") {
              e.preventDefault();
              list[e.key === "Home" ? 0 : list.length - 1]?.focus();
            } else if (e.key === "Tab") {
              close(false);
            }
          }}
          className="absolute right-0 z-50 mt-1 flex min-w-[220px] flex-col rounded-control border border-rs-border bg-rs-surface py-1 text-rs-text shadow-menu"
        >
          {entries.map(([label, action], i) => (
            <button
              key={label}
              ref={(el) => {
                items.current[i] = el;
              }}
              type="button"
              role="menuitem"
              tabIndex={-1}
              onClick={() => {
                close();
                action();
              }}
              className="px-3 py-2 text-left text-rs-body hover:bg-rs-subtle focus-visible:bg-rs-subtle focus-visible:outline-none"
            >
              {label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
