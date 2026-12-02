import type { Comment, Post, PostAttachment, PostPage } from "./api";

// Fixtures for the feed tests: Ada is the viewer, Bob a connection.
export const adaId = "11111111-1111-4111-8111-111111111111";
export const bobId = "22222222-2222-4222-8222-222222222222";

export const ada = { userId: adaId, fullName: "Ada Rahman", headline: "MSc student · Explainable ML", photoUrl: null };
export const bob = { userId: bobId, fullName: "Bob Uddin", headline: "PhD student in Computer Vision", photoUrl: null };
export const viewer = { id: adaId, fullName: ada.fullName, photoUrl: null, author: ada };

let n = 0;

export function post(over: Partial<Post> = {}): Post {
  n++;
  return {
    id: `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`,
    author: bob,
    body: `Post number ${n}`,
    attachments: [],
    likeCount: 0,
    likedByMe: false,
    commentCount: 0,
    edited: false,
    editedAt: null,
    createdAt: new Date(Date.now() - 2 * 3_600_000).toISOString(),
    ...over,
  };
}

export function page(items: Post[], nextCursor: string | null = null): { ok: true; data: PostPage } {
  return { ok: true, data: { items, nextCursor } };
}

export function image(over: Partial<PostAttachment> = {}): PostAttachment {
  n++;
  return {
    id: `aaaaaaaa-0000-4000-8000-${String(n).padStart(12, "0")}`,
    kind: "image",
    name: `photo-${n}.jpg`,
    size: 200_000,
    contentType: "image/jpeg",
    status: "clean",
    width: 1600,
    height: 900,
    ...over,
  };
}

export function file(over: Partial<PostAttachment> = {}): PostAttachment {
  n++;
  return {
    id: `bbbbbbbb-0000-4000-8000-${String(n).padStart(12, "0")}`,
    kind: "file",
    name: "paper.pdf",
    size: 3 * 1024 * 1024,
    contentType: "application/pdf",
    status: "clean",
    width: null,
    height: null,
    ...over,
  };
}

export function comment(over: Partial<Comment> = {}): Comment {
  n++;
  return {
    id: `cccccccc-0000-4000-8000-${String(n).padStart(12, "0")}`,
    postId: "",
    author: bob,
    body: `Comment ${n}`,
    createdAt: new Date(Date.now() - 3_600_000).toISOString(),
    canDelete: false,
    ...over,
  };
}

export function failure(code: string, status: number, extra: Record<string, unknown> = {}) {
  return { ok: false as const, status, code, message: `server says ${code}`, ...extra };
}
