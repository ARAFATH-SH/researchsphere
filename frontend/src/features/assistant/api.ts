import { call, type Result, unexpectedError } from "@/lib/api/call";
import { api, type components } from "@/lib/api/client";

// The writing assistant's operations (slice 26, AI-7, AI-8). The API builds every prompt
// itself; the client never sends project text, only which action the editor asked for.

export type AssistantConsent = components["schemas"]["AssistantConsent"];
export type AssistantStatus = components["schemas"]["AssistantStatus"];
export type AssistantExplanation = components["schemas"]["AssistantExplanation"];
export type AssistantFix = components["schemas"]["AssistantFix"];
export type AssistantDraft = components["schemas"]["AssistantDraft"];
export type AssistantDraftKind = components["schemas"]["AssistantDraftKind"];
export type AssistantOutcome = components["schemas"]["AssistantOutcome"]["outcome"];

function withData<T>(res: Result<T | undefined>): Result<T> {
  if (!res.ok) return res;
  return res.data !== undefined ? { ok: true, data: res.data } : { ok: false, ...unexpectedError };
}

function done(res: Result<unknown>): Result<null> {
  return res.ok ? { ok: true, data: null } : res;
}

// getConsent reads whether the caller accepted the current notice, and the notice (AI-8.3).
export async function getConsent(): Promise<Result<AssistantConsent>> {
  return withData(await call(() => api.GET("/me/assistant-consent")));
}

// acceptConsent records the caller's agreement to the notice it read; 409 notice_changed when
// the notice reads differently since.
export async function acceptConsent(noticeVersion: string): Promise<Result<AssistantConsent>> {
  return withData(await call(() => api.POST("/me/assistant-consent", { body: { noticeVersion } })));
}

export async function withdrawConsent(): Promise<Result<null>> {
  return done(await call(() => api.DELETE("/me/assistant-consent")));
}

// getStatus reads whether the assistant is available and the caller's requests today (AI-8.5).
export async function getStatus(): Promise<Result<AssistantStatus>> {
  return withData(await call(() => api.GET("/me/assistant")));
}

// explainError asks for a plain-language explanation of a compile's first error (AI-7.1).
export async function explainError(projectId: string, compileId: string): Promise<Result<AssistantExplanation>> {
  return withData(
    await call(() => api.POST("/projects/{projectId}/compiles/{compileId}/explain", { params: { path: { projectId, compileId } } })),
  );
}

// draftText asks for a title, an abstract or keywords drafted from the main file (AI-8.1).
export async function draftText(projectId: string, kind: AssistantDraftKind): Promise<Result<AssistantDraft>> {
  return withData(
    await call(() => api.POST("/projects/{projectId}/assistant/drafts", { params: { path: { projectId } }, body: { kind } })),
  );
}

// recordOutcome says whether a suggestion was accepted, changed or rejected (AI-8.6), once.
export async function recordOutcome(requestId: string, outcome: AssistantOutcome): Promise<Result<null>> {
  return done(
    await call(() => api.POST("/assistant/requests/{requestId}/outcome", { params: { path: { requestId } }, body: { outcome } })),
  );
}
