import { networkError, unexpectedError } from "@/lib/api/call";
import { api, type components } from "@/lib/api/client";
import { aborted, postToStorage, type UploadOptions } from "@/lib/api/upload";

export type Post = components["schemas"]["Post"];
export type PostPage = components["schemas"]["PostPage"];
export type PostAttachment = components["schemas"]["PostAttachment"];
export type PostLink = components["schemas"]["PostLink"];
export type PostLinkInput = components["schemas"]["PostLinkInput"];
export type PostLikes = components["schemas"]["PostLikes"];
export type LinkPreview = components["schemas"]["LinkPreview"];
export type Comment = components["schemas"]["Comment"];
export type CommentPage = components["schemas"]["CommentPage"];
export type PostSearchPage = components["schemas"]["PostSearchPage"];
export type PostSearchResult = components["schemas"]["PostSearchResult"];
export type ReportReason = components["schemas"]["ReportReason"];
export type ReportReceipt = components["schemas"]["ProjectReportReceipt"];
export type AttachmentKind = PostAttachment["kind"];

// The limits of FR-8.1, FR-8.4 and FR-8.7, as the server applies them. The server's answer
// stays the authority; these only let the page say so before a request.
export const maxPostLength = 5000;
export const maxCommentLength = 2000;
export const maxImages = 4;
export const imageMaxBytes = 10 << 20;
export const fileMaxBytes = 20 << 20;

// The types an attachment may have, by kind. The server reads the type from the content; the
// browser's guess from the name only filters the file picker and catches the obvious mistakes.
export const imageTypes = ["image/jpeg", "image/png", "image/webp"];
export const fileTypes = [
  "application/pdf",
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  "application/vnd.openxmlformats-officedocument.presentationml.presentation",
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
];
export const imageAccept = ".jpg,.jpeg,.png,.webp,image/jpeg,image/png,image/webp";
export const fileAccept = ".pdf,.docx,.pptx,.xlsx";
const fileExtensions = /\.(pdf|docx|pptx|xlsx)$/i;

// kindOf says whether a picked file goes up as an image or a file, or null when it is
// neither (the server would refuse it with unsupported_type).
export function kindOf(file: File): AttachmentKind | null {
  if (imageTypes.includes(file.type)) return "image";
  if (fileTypes.includes(file.type) || fileExtensions.test(file.name)) return "file";
  return null;
}

// FeedFailure is a refused feed request: the error shape, the HTTP status, the Retry-After
// header of a 429 and the numbers of a 413 (StorageLimitError). call() in lib/api drops
// headers and those numbers, hence this helper.
export type FeedFailure = {
  ok: false;
  status: number;
  code: string;
  message: string;
  field?: string;
  retryAfter?: number;
  limitBytes?: number;
  usedBytes?: number;
};
export type FeedResult<T> = { ok: true; data: T } | FeedFailure;

type Answer<T> = {
  data?: T;
  error?: { code?: string; message?: string; field?: string; limitBytes?: number; usedBytes?: number };
  response: Response;
};

async function request<T>(send: () => Promise<Answer<T>>, empty?: T): Promise<FeedResult<T>> {
  try {
    const { data, error, response } = await send();
    if (response.ok) {
      const value = data ?? empty;
      return value === undefined ? { ok: false, status: response.status, ...unexpectedError } : { ok: true, data: value };
    }
    const retry = Number.parseInt(response.headers.get("Retry-After") ?? "", 10);
    if (!error?.code || !error.message) return { ok: false, status: response.status, ...unexpectedError };
    return {
      ok: false,
      status: response.status,
      code: error.code,
      message: error.message,
      ...(error.field ? { field: error.field } : {}),
      ...(Number.isFinite(retry) && retry > 0 ? { retryAfter: retry } : {}),
      ...(typeof error.limitBytes === "number" ? { limitBytes: error.limitBytes } : {}),
      ...(typeof error.usedBytes === "number" ? { usedBytes: error.usedBytes } : {}),
    };
  } catch {
    return { ok: false, status: 0, ...networkError };
  }
}

const none = undefined as unknown as undefined;

// getFeed is one page of the caller's feed, newest first (FR-8.2); cursor from the last page.
export function getFeed(cursor?: string): Promise<FeedResult<PostPage>> {
  return request(() => api.GET("/feed", { params: { query: cursor ? { cursor } : {} } }));
}

// listUserPosts is one page of a user's posts for their profile (FR-8.6).
export function listUserPosts(userId: string, cursor?: string): Promise<FeedResult<PostPage>> {
  return request(() =>
    api.GET("/users/{userId}/posts", { params: { path: { userId }, query: cursor ? { cursor } : {} } }),
  );
}

// getPost reads one post; 404 when the caller may not see it.
export function getPost(postId: string): Promise<FeedResult<Post>> {
  return request(() => api.GET("/posts/{postId}", { params: { path: { postId } } }));
}

export type PostDraft = { body: string; link: PostLinkInput | null; attachmentIds: string[] };

// createPost publishes a post (FR-8.1, FR-8.7).
export function createPost(draft: PostDraft): Promise<FeedResult<Post>> {
  return request(() =>
    api.POST("/posts", {
      body: {
        body: draft.body,
        ...(draft.link ? { link: draft.link } : {}),
        ...(draft.attachmentIds.length > 0 ? { attachmentIds: draft.attachmentIds } : {}),
      },
    }),
  );
}

// updatePost replaces the post's text, link and attachments (FR-8.5): the composer always
// sends all three, so a removed link is null and no attachments is [].
export function updatePost(postId: string, draft: PostDraft): Promise<FeedResult<Post>> {
  return request(() =>
    api.PATCH("/posts/{postId}", {
      params: { path: { postId } },
      body: { body: draft.body, link: draft.link, attachmentIds: draft.attachmentIds },
    }),
  );
}

// deletePost deletes the caller's own post (FR-8.5).
export function deletePost(postId: string): Promise<FeedResult<undefined>> {
  return request(() => api.DELETE("/posts/{postId}", { params: { path: { postId } } }), none);
}

// setLike likes or takes back a like (FR-8.3); the answer is the post's likes now.
export function setLike(postId: string, liked: boolean): Promise<FeedResult<PostLikes>> {
  const options = { params: { path: { postId } } };
  return request(() => (liked ? api.PUT("/posts/{postId}/like", options) : api.DELETE("/posts/{postId}/like", options)));
}

// listComments is one page of a post's comments, oldest first, 50 a page (FR-8.4).
export function listComments(postId: string, cursor?: string): Promise<FeedResult<CommentPage>> {
  return request(() =>
    api.GET("/posts/{postId}/comments", { params: { path: { postId }, query: cursor ? { cursor } : {} } }),
  );
}

// createComment comments on a post (FR-8.4).
export function createComment(postId: string, body: string): Promise<FeedResult<Comment>> {
  return request(() => api.POST("/posts/{postId}/comments", { params: { path: { postId } }, body: { body } }));
}

// deleteComment deletes a comment: the caller's own, or any on the caller's post (FR-8.4).
export function deleteComment(postId: string, commentId: string): Promise<FeedResult<undefined>> {
  return request(
    () => api.DELETE("/posts/{postId}/comments/{commentId}", { params: { path: { postId, commentId } } }),
    none,
  );
}

export type ReportInput = { reason: ReportReason; details?: string };

// reportPost and reportComment send a report to the administrators (FR-15.2).
export function reportPost(postId: string, body: ReportInput): Promise<FeedResult<ReportReceipt>> {
  return request(() => api.POST("/posts/{postId}/reports", { params: { path: { postId } }, body }));
}

export function reportComment(postId: string, commentId: string, body: ReportInput): Promise<FeedResult<ReportReceipt>> {
  return request(() =>
    api.POST("/posts/{postId}/comments/{commentId}/reports", { params: { path: { postId, commentId } }, body }),
  );
}

// searchPosts searches the posts the caller may see (AI-5.3), 20 a page.
export function searchPosts({ q, page, keywordOnly }: { q: string; page: number; keywordOnly: boolean }) {
  return request<PostSearchPage>(() =>
    api.GET("/search/posts", { params: { query: { q, page, mode: keywordOnly ? "keyword" : "auto" } } }),
  );
}

// The addresses of a post's files. The API redirects to storage (or streams the PDF); the
// browser follows with the cookie, so an <img> or a download link uses them as they are.
export function attachmentHref(postId: string, attachmentId: string, variant?: "display"): string {
  const base = `/api/v1/posts/${postId}/attachments/${attachmentId}`;
  return variant ? `${base}?variant=${variant}` : base;
}

export function linkPreviewImageHref(postId: string): string {
  return `/api/v1/posts/${postId}/link-preview/image`;
}

// getAttachmentPdf reads a PDF attachment for the in-app viewer (viewPostAttachmentPdf).
export function getAttachmentPdf(postId: string, attachmentId: string): Promise<FeedResult<ArrayBuffer>> {
  return request(() =>
    api.GET("/posts/{postId}/attachments/{attachmentId}/pdf", {
      params: { path: { postId, attachmentId } },
      parseAs: "arrayBuffer",
    }),
  );
}

// UploadStep is the step of an attachment upload that failed: the API's start, the POST to
// storage, the API's completion.
export type UploadStep = "start" | "storage" | "complete";
export type AttachmentUploadResult = { ok: true; data: PostAttachment } | (FeedFailure & { step: UploadStep });

// uploadAttachment sends one image or file in the server's three steps (FR-8.7,
// docs/decisions.md 2026-12-03): the API signs a POST of exactly this size, the browser sends
// the file straight to storage with progress, and the API checks and records it, pending its
// malware scan.
export async function uploadAttachment(
  kind: AttachmentKind,
  file: File,
  { onProgress, signal }: UploadOptions = {},
): Promise<AttachmentUploadResult> {
  const started = await request(() =>
    api.POST("/posts/attachments/uploads", { body: { kind, name: file.name.slice(0, 200) || "file", size: file.size } }),
  );
  if (!started.ok) return { ...started, step: "start" };
  if (signal?.aborted) return { ok: false, status: 0, ...aborted, step: "start" };
  const sent = await postToStorage(started.data.url, started.data.fields, file, { onProgress, signal });
  if (!sent.ok) return { ok: false, status: sent.status, code: sent.code, message: sent.message, step: "storage" };
  const done = await request(() =>
    api.POST("/posts/attachments/uploads/{uploadId}/complete", { params: { path: { uploadId: started.data.id } } }),
  );
  return done.ok ? done : { ...done, step: "complete" };
}

const mb = 1 << 20;

// formatBytes writes a size in MB of 2^20 bytes, as the server's messages do.
export function formatBytes(n: number): string {
  if (n < mb) return `${Math.max(1, Math.ceil(n / 1024))} KB`;
  if (n % mb === 0) return `${n / mb} MB`;
  return `${(Math.floor((n * 10) / mb) / 10).toFixed(1)} MB`;
}

function wait(seconds?: number): string {
  if (!seconds) return "later";
  if (seconds < 60) return "in a minute";
  const minutes = Math.ceil(seconds / 60);
  return minutes < 120 ? `in ${minutes} minutes` : `in ${Math.ceil(minutes / 60)} hours`;
}

const uploadErrors: Record<string, string> = {
  unsupported_type: "This type can’t be attached. Use JPG, PNG or WebP images, or one PDF, DOCX, PPTX or XLSX file.",
  type_mismatch: "This file isn’t the kind it says it is. Try another file.",
  invalid_image: "This image can’t be read, or it is larger than 8,000 pixels a side.",
  upload_incomplete: "The file didn’t reach storage. Try again.",
  storage_failed: "The file couldn’t be sent to storage. Try again.",
  account_suspended: "Your account is suspended, so you can’t post.",
  aborted: "The upload was cancelled.",
  not_found: "The upload expired. Try again.",
};

// uploadErrorText is what to tell the author about a refused attachment.
export function uploadErrorText(error: FeedFailure): string {
  switch (error.code) {
    case "file_too_large":
      return error.limitBytes ? `This file is too large. The limit is ${formatBytes(error.limitBytes)}.` : error.message;
    case "storage_limit_reached":
      return error.usedBytes !== undefined && error.limitBytes
        ? `Your post attachments use ${formatBytes(error.usedBytes)} of ${formatBytes(error.limitBytes)}. Delete some posts with files, or attach a smaller file.`
        : error.message;
    case "rate_limited":
      return `You’ve uploaded the most files allowed for now. Try again ${wait(error.retryAfter)}.`;
    default:
      return uploadErrors[error.code] ?? error.message;
  }
}

const postErrors: Record<string, string> = {
  invalid_attachment:
    "One of the attachments can’t be used: it expired, failed its virus check, or the mix isn’t allowed (up to 4 images or 1 file). Remove it and try again.",
  account_suspended: "Your account is suspended, so you can’t post.",
  not_found: "This post is no longer available.",
};

// postErrorText is what to tell the author about a refused post, edit or comment.
export function postErrorText(error: FeedFailure, what: "post" | "edit" | "comment" = "post"): string {
  if (error.code === "rate_limited") {
    const limit = { post: "posts", edit: "edits", comment: "comments" }[what];
    return `You’ve reached today’s limit of ${limit}. Try again ${wait(error.retryAfter)}.`;
  }
  if (error.code === "bad_request" && error.field === "link.id") {
    return "The linked work is no longer yours to link. Remove the link and try again.";
  }
  if (error.code === "bad_request" && error.field === "body") {
    return what === "comment"
      ? "A comment needs 1 to 2,000 characters, without control characters."
      : "A post needs 1 to 5,000 characters, without control characters.";
  }
  return postErrors[error.code] ?? error.message;
}
