import { redirect } from "next/navigation";

// The feed is on Home. The API links a removal notification (FR-15.2) to /feed.
export default function Page() {
  redirect("/home");
}
