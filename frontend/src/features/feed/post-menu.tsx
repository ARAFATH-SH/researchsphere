"use client";

import { type KeyboardEvent, useEffect, useId, useRef, useState } from "react";

export type PostMenuItem = { label: string; danger?: boolean; onSelect: () => void };

// PostMenu is the post's "•••" button and its menu (design/screens/Home.html): Edit post and
// Delete post for the author, Report post for anyone else. Escape or a click outside closes
// it; the arrow keys move between the items; the focus goes back to the button.
export function PostMenu({ id, items }: { id: string; items: PostMenuItem[] }) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    menu.current?.querySelector<HTMLButtonElement>("button")?.focus();
    function onPointer(event: MouseEvent) {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    }
    document.addEventListener("mousedown", onPointer);
    return () => document.removeEventListener("mousedown", onPointer);
  }, [open]);

  function close() {
    setOpen(false);
    button.current?.focus();
  }

  function onMenuKey(event: KeyboardEvent<HTMLDivElement>) {
    const buttons = [...(menu.current?.querySelectorAll<HTMLButtonElement>("button") ?? [])];
    const at = buttons.indexOf(document.activeElement as HTMLButtonElement);
    if (event.key === "Escape" || event.key === "Tab") {
      if (event.key === "Escape") event.preventDefault();
      close();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : buttons.length - 1;
      buttons[(at + step) % buttons.length]?.focus();
    }
  }

  return (
    <div ref={root} className="relative flex-none">
      <button
        ref={button}
        id={id}
        type="button"
        aria-label="More options for this post"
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
        className="flex size-8 items-center justify-center rounded-full text-rs-caption font-bold tracking-[1px] text-rs-text-muted hover:bg-rs-accent-soft hover:text-rs-accent-strong focus-visible:shadow-focus focus-visible:outline-none aria-expanded:bg-rs-accent-soft aria-expanded:text-rs-accent-strong"
      >
        •••
      </button>
      {open && (
        <div
          ref={menu}
          id={menuId}
          role="menu"
          aria-label="Post options"
          onKeyDown={onMenuKey}
          className="absolute top-9 right-0 z-10 w-[220px] rounded-rs-md rounded-tr-none border border-rs-border bg-rs-surface py-1.5 shadow-menu"
        >
          {items.map((item) => (
            <button
              key={item.label}
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false);
                item.onSelect();
              }}
              className={`flex min-h-10 w-full items-center px-4 text-left text-rs-body font-medium hover:bg-rs-accent-soft focus-visible:bg-rs-accent-soft focus-visible:outline-none ${
                item.danger ? "text-rs-danger" : "text-rs-text hover:text-rs-accent-strong"
              }`}
            >
              {item.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
