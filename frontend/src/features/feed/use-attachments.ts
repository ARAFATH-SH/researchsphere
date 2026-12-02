"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import {
  type AttachmentKind,
  fileMaxBytes,
  formatBytes,
  imageMaxBytes,
  kindOf,
  maxImages,
  type PostAttachment,
  uploadAttachment,
  uploadErrorText,
} from "./api";

// Draft is one attachment in the composer: being sent (progress 0 to 1), sent and pending its
// malware scan or clean (attachment), or refused (error).
export type Draft = {
  key: string;
  kind: AttachmentKind;
  name: string;
  // preview is a local object URL of a picked image, for its thumbnail.
  preview: string | null;
  progress: number;
  attachment: PostAttachment | null;
  error: string | null;
};

let next = 0;

function previewOf(file: File): string | null {
  return typeof URL.createObjectURL === "function" ? URL.createObjectURL(file) : null;
}

function revoke(url: string | null) {
  if (url && typeof URL.revokeObjectURL === "function") URL.revokeObjectURL(url);
}

// fromAttachment is a draft for an attachment the post already has (editing).
export function fromAttachment(a: PostAttachment): Draft {
  return { key: a.id, kind: a.kind, name: a.name, preview: null, progress: 1, attachment: a, error: null };
}

// useAttachments keeps the composer's attachments (FR-8.7): up to 4 images or exactly one file,
// never both. A picked file is checked here first (type, size, how many) so the obvious
// mistakes need no request; each one then goes up on its own with progress. The server's checks
// stay the authority and its refusals show on the file. add returns the message of a file
// refused before upload, or null.
export function useAttachments(initial: Draft[] = []) {
  const [drafts, setDrafts] = useState<Draft[]>(initial);
  const [notice, setNotice] = useState<string | null>(null);
  const controllers = useRef(new Map<string, AbortController>());
  const draftsRef = useRef(drafts);
  useEffect(() => {
    draftsRef.current = drafts;
  });

  useEffect(() => {
    const running = controllers.current;
    return () => {
      for (const c of running.values()) c.abort();
      for (const d of draftsRef.current) revoke(d.preview);
    };
  }, []);

  const update = useCallback((key: string, change: Partial<Draft>) => {
    setDrafts((ds) => ds.map((d) => (d.key === key ? { ...d, ...change } : d)));
  }, []);

  const start = useCallback(
    (draft: Draft, file: File) => {
      const controller = new AbortController();
      controllers.current.set(draft.key, controller);
      void uploadAttachment(draft.kind, file, {
        signal: controller.signal,
        onProgress: (p) => update(draft.key, { progress: p }),
      }).then((res) => {
        controllers.current.delete(draft.key);
        if (controller.signal.aborted) return;
        if (res.ok) update(draft.key, { progress: 1, attachment: res.data });
        else update(draft.key, { error: uploadErrorText(res) });
      });
    },
    [update],
  );

  const add = useCallback(
    (files: File[]) => {
      setNotice(null);
      const current = draftsRef.current;
      const added: { draft: Draft; file: File }[] = [];
      let images = current.filter((d) => d.kind === "image").length;
      let hasFile = current.some((d) => d.kind === "file");
      for (const file of files) {
        const kind = kindOf(file);
        if (!kind) {
          setNotice(`“${file.name}” can’t be attached. Use JPG, PNG or WebP images, or one PDF, DOCX, PPTX or XLSX file.`);
          continue;
        }
        if (kind === "image" && hasFile) {
          setNotice("A post has images or one file, not both. Remove the file to add images.");
          continue;
        }
        if (kind === "file" && (images > 0 || hasFile)) {
          setNotice(images > 0 ? "A post has images or one file, not both. Remove the images to add a file." : "A post can have only one file.");
          continue;
        }
        if (kind === "image" && images >= maxImages) {
          setNotice(`A post can have up to ${maxImages} images.`);
          continue;
        }
        const limit = kind === "image" ? imageMaxBytes : fileMaxBytes;
        if (file.size > limit) {
          setNotice(`“${file.name}” is too large. ${kind === "image" ? "Images" : "Files"} can be up to ${formatBytes(limit)}.`);
          continue;
        }
        if (file.size === 0) {
          setNotice(`“${file.name}” is empty.`);
          continue;
        }
        if (kind === "image") images++;
        else hasFile = true;
        added.push({
          draft: {
            key: `upload-${++next}`,
            kind,
            name: file.name,
            preview: kind === "image" ? previewOf(file) : null,
            progress: 0,
            attachment: null,
            error: null,
          },
          file,
        });
      }
      if (added.length === 0) return;
      setDrafts((ds) => [...ds, ...added.map((a) => a.draft)]);
      for (const a of added) start(a.draft, a.file);
    },
    [start],
  );

  const remove = useCallback((key: string) => {
    controllers.current.get(key)?.abort();
    controllers.current.delete(key);
    setDrafts((ds) => {
      revoke(ds.find((d) => d.key === key)?.preview ?? null);
      return ds.filter((d) => d.key !== key);
    });
    setNotice(null);
  }, []);

  // reset sets the composer's attachments: none after a post, the draft again after a failed one.
  const reset = useCallback((next: Draft[] = []) => {
    setDrafts(next);
    setNotice(null);
  }, []);

  const uploading = drafts.some((d) => !d.attachment && !d.error);
  const failed = drafts.some((d) => d.error);
  const ready = drafts.flatMap((d) => (d.attachment ? [d.attachment] : []));
  return { drafts, notice, add, remove, reset, uploading, failed, ready };
}
