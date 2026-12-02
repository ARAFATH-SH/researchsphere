import { PostPage } from "@/features/feed/post-page";

// One post with all its comments (FR-8.2, FR-8.4); like and comment notifications link here
// (FR-9.3, FR-9.7).
export default async function Page({ params }: PageProps<"/posts/[postId]">) {
  const { postId } = await params;
  return <PostPage postId={postId} />;
}
