"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import type { Result } from "@/lib/api/call";

import {
  acceptConsent,
  type AssistantConsent,
  type AssistantOutcome,
  type AssistantStatus,
  getConsent,
  getStatus,
  recordOutcome,
  withdrawConsent,
} from "./api";

// unavailableText is said when the assistant cannot be used and the API gave no words of its
// own (AI-8.5, NFR-10.2). When it answers assistant_unavailable with a message, that message
// is shown instead, so a limit for the whole platform can be added on the server alone.
export const unavailableText = "The assistant is not available right now";

// Gate is the consent dialog while it waits for the user (AI-8.3): the notice to show, whether
// it changed since the user last read it, and an error from Agree.
export type Gate = { consent: AssistantConsent; changed: boolean; error: string | null; busy: boolean };

export type Assistant = {
  // status is the caller's requests today; null until read.
  status: AssistantStatus | null;
  // limitResetsAt is when the daily limit resets once it is reached (AI-8.5); null otherwise.
  limitResetsAt: string | null;
  // unavailable is what to say when the assistant cannot be used; null when it can.
  unavailable: string | null;
  // disabled is true when no assistant action can start now (limit reached, not configured).
  disabled: boolean;
  gate: Gate | null;
  agree: () => Promise<void>;
  decline: () => void;
  // request runs one assistant action once the user accepted the current notice: it asks first
  // when they have not, and again when the notice changed. null when the user said Not now or
  // the assistant cannot be used.
  request: <T>(run: () => Promise<Result<T>>) => Promise<Result<T> | null>;
  // report records what the user did with a suggestion (AI-8.6), once per request.
  report: (requestId: string, outcome: AssistantOutcome) => void;
  withdraw: () => Promise<boolean>;
  refresh: () => Promise<void>;
};

// useAssistant holds the writing assistant's state for one workspace (AI-7, AI-8), for editors
// and the owner only: enabled false (a viewer) reads nothing and sends nothing.
export function useAssistant(enabled: boolean): Assistant {
  const [status, setStatus] = useState<AssistantStatus | null>(null);
  const [limitResetsAt, setLimitResetsAt] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [gate, setGate] = useState<Gate | null>(null);
  const answer = useRef<((agreed: boolean) => void) | null>(null);
  const reported = useRef(new Set<string>());
  const live = useRef(true);

  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
      answer.current?.(false);
      answer.current = null;
    };
  }, []);

  const refresh = useCallback(async () => {
    const res = await getStatus();
    if (!live.current || !res.ok) return;
    setStatus(res.data);
    // A limit met by a request holds until it resets, even if a count read since says otherwise.
    if (res.data.remaining > 0) setLimitResetsAt((at) => (at && Date.parse(at) > Date.now() ? at : null));
  }, []);

  useEffect(() => {
    if (!enabled) return;
    let current = true;
    void getStatus().then((res) => {
      if (current && res.ok) setStatus(res.data);
    });
    return () => {
      current = false;
    };
  }, [enabled]);

  // ask shows the notice and waits for Agree or Not now.
  const ask = useCallback((consent: AssistantConsent, changed: boolean) => {
    answer.current?.(false);
    setGate({ consent, changed, error: null, busy: false });
    return new Promise<boolean>((resolve) => {
      answer.current = resolve;
    });
  }, []);

  const finish = useCallback((agreed: boolean) => {
    const resolve = answer.current;
    answer.current = null;
    setGate(null);
    resolve?.(agreed);
  }, []);

  // ensureConsent is true once the caller accepted the current notice, asking when needed.
  const ensureConsent = useCallback(
    async (changed: boolean): Promise<boolean> => {
      const res = await getConsent();
      if (!live.current) return false;
      if (!res.ok) {
        setFailure(res.message);
        return false;
      }
      if (!res.data.available) {
        setStatus((s) => (s ? { ...s, available: false } : s));
        setFailure(unavailableText);
        return false;
      }
      if (res.data.accepted) return true;
      return ask(res.data, changed);
    },
    [ask],
  );

  const agree = useCallback(async () => {
    const current = gate;
    if (!current || current.busy) return;
    setGate({ ...current, busy: true, error: null });
    const res = await acceptConsent(current.consent.noticeVersion);
    if (!live.current) return;
    if (res.ok) {
      finish(true);
      return;
    }
    if (res.code === "notice_changed") {
      // The notice reads differently since it was shown: show the new one and ask again.
      const next = await getConsent();
      if (!live.current) return;
      if (next.ok) {
        setGate({ consent: next.data, changed: true, error: null, busy: false });
        return;
      }
      setGate({ ...current, busy: false, error: next.message });
      return;
    }
    if (res.code === "assistant_unavailable") {
      setFailure(res.message || unavailableText);
      finish(false);
      return;
    }
    setGate({ ...current, busy: false, error: res.message });
  }, [gate, finish]);

  const decline = useCallback(() => finish(false), [finish]);

  const request = useCallback(
    async <T>(run: () => Promise<Result<T>>): Promise<Result<T> | null> => {
      if (!(await ensureConsent(false))) return null;
      setFailure(null);
      let res = await run();
      // The notice changed since the user agreed (another provider, limit or wording): ask
      // again, then try once more.
      if (!res.ok && res.code === "consent_required") {
        if (!(await ensureConsent(true))) return null;
        res = await run();
      }
      if (!live.current) return res;
      if (!res.ok && res.code === "assistant_limit_reached") {
        setLimitResetsAt(res.resetsAt ?? status?.resetsAt ?? null);
      } else if (!res.ok && res.code === "assistant_unavailable") {
        setFailure(res.message || unavailableText);
      }
      void refresh();
      return res;
    },
    [ensureConsent, refresh, status?.resetsAt],
  );

  const report = useCallback((requestId: string, outcome: AssistantOutcome) => {
    if (reported.current.has(requestId)) return;
    reported.current.add(requestId);
    void recordOutcome(requestId, outcome);
  }, []);

  const withdraw = useCallback(async () => {
    const res = await withdrawConsent();
    if (live.current) await refresh();
    return res.ok;
  }, [refresh]);

  const notConfigured = status !== null && !status.available;
  const limited = limitResetsAt !== null || (status !== null && status.available && status.remaining <= 0);
  const unavailable = notConfigured ? unavailableText : failure;
  return {
    status,
    limitResetsAt: limited ? (limitResetsAt ?? status?.resetsAt ?? null) : null,
    unavailable,
    disabled: notConfigured || limited,
    gate,
    agree,
    decline,
    request,
    report,
    withdraw,
    refresh,
  };
}

// resetTime is when the daily limit resets, in the user's own clock ("00:00").
export function resetTime(iso: string): string {
  return new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
}

// useElapsed counts whole seconds since startedAt (a Date.now() value), every second.
export function useElapsed(startedAt: number | null): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (startedAt === null) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [startedAt]);
  return startedAt === null ? 0 : Math.max(0, Math.floor((now - startedAt) / 1000));
}
