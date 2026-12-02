import { UserPostsPage } from "@/features/feed/user-posts";

// All of a user's posts, newest first (FR-8.6); "Show all posts" on the profile links here.
export default async function Page({ params }: PageProps<"/profile/[userId]/posts">) {
  const { userId } = await params;
  return <UserPostsPage userId={userId} />;
}
