"use client";

import { useSession } from "@/features/auth/session";
import { useMyProfile } from "@/features/profile/my-profile";

import type { Author } from "./composer";
import type { Viewer } from "./post-card";

// useViewer is the signed-in user as posts need them: their ID (whose posts and comments are
// theirs), and their name, headline and photo for the composer and an optimistic post. The
// profile fills in once it is loaded; until then the session's name stands in.
export function useViewer(): (Viewer & { author: Author }) | null {
  const session = useSession();
  const result = useMyProfile();
  if (session.status !== "signedIn") return null;
  const profile = result?.status === "ok" ? result.profile : null;
  const fullName = profile?.fullName || session.user.fullName;
  const photoUrl = profile?.photoUrl ?? null;
  return {
    id: session.user.id,
    fullName,
    photoUrl,
    author: { userId: session.user.id, fullName, headline: profile?.headline ?? null, photoUrl },
  };
}
