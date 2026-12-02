import { RequireAdmin } from "@/features/auth/require-admin";
import { PostReportDetailPage } from "@/features/moderation/post-report-detail";

// One reported post or comment (FR-15.2). Only an administrator sees it.
export default async function Page({ params }: PageProps<"/admin/post-reports/[reportId]">) {
  const { reportId } = await params;
  return (
    <RequireAdmin>
      <PostReportDetailPage reportId={reportId} />
    </RequireAdmin>
  );
}
