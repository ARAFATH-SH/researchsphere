//go:build integration

// End-to-end tests of the feed (FR-8.1 to FR-8.6), its notifications (FR-9.3, FR-9.7), post
// and comment reports and removal (FR-15.2), the admin users filters (FR-15.3) and post
// search (AI-5.3), through the real router, the PostgreSQL adapters and Redis, on the test
// database.
package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/aiclient"
	"github.com/ARAFATH-SH/researchsphere/backend/internal/platform/testenv"
)

// post publishes body as userID and returns the post.
func (e mediaEnv) post(t *testing.T, userID, body string) map[string]any {
	t.Helper()
	code, p := e.call(t, userID, http.MethodPost, "/api/v1/posts", fmt.Sprintf(`{"body":%q}`, body))
	if code != http.StatusCreated {
		t.Fatalf("post: %d %v", code, p)
	}
	return p
}

// friends connects a and b.
func (e mediaEnv) friends(t *testing.T, a, b string) {
	t.Helper()
	e.accept(t, b, e.connect(t, a, b))
}

// postIDs returns the IDs of a page's items, in order, and its next cursor.
func postIDs(t *testing.T, body map[string]any) ([]string, string) {
	t.Helper()
	items, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("no items in %v", body)
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.(map[string]any)["id"].(string)
	}
	next, _ := body["nextCursor"].(string)
	return ids, next
}

func (e mediaEnv) feedIDs(t *testing.T, userID, path string) []string {
	t.Helper()
	code, body := e.call(t, userID, http.MethodGet, path, "")
	if code != http.StatusOK {
		t.Fatalf("GET %s: %d %v", path, code, body)
	}
	ids, _ := postIDs(t, body)
	return ids
}

func has(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// FR-8.2, FR-8.6: the feed holds the user's and their connections' posts, newest first;
// a single post and a user's posts follow the same rule; deleted, blocked and suspended
// authors' posts are hidden. FR-8.5: only the author edits or deletes.
func TestFeedVisibility(t *testing.T) {
	e := newMediaEnv(t)
	ada, bob, cat, dan := e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	e.friends(t, ada, dan)
	own := e.post(t, ada, "My first post")["id"].(string)
	bobs := e.post(t, bob, "Bob's news")["id"].(string)
	cats := e.post(t, cat, "Cat is not connected")["id"].(string)
	dans := e.post(t, dan, "Dan's thoughts")["id"].(string)

	feed := e.feedIDs(t, ada, "/api/v1/feed")
	if len(feed) != 3 || feed[0] != dans || feed[1] != bobs || feed[2] != own {
		t.Errorf("feed = %v, want dan's, bob's, ada's newest first", feed)
	}
	if code, _ := e.call(t, cat, http.MethodGet, "/api/v1/posts/"+own, ""); code != http.StatusNotFound {
		t.Errorf("a non-connection reads the post: %d, want 404", code)
	}
	if code, p := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+own, ""); code != http.StatusOK || p["body"] != "My first post" || p["edited"] != false {
		t.Errorf("a connection reads the post: %d %v", code, p)
	}
	if ids := e.feedIDs(t, cat, "/api/v1/users/"+ada+"/posts"); len(ids) != 0 {
		t.Errorf("a non-connection's view of ada's posts = %v, want none", ids)
	}
	if ids := e.feedIDs(t, bob, "/api/v1/users/"+ada+"/posts"); len(ids) != 1 || ids[0] != own {
		t.Errorf("a connection's view of ada's posts = %v", ids)
	}
	if has(e.feedIDs(t, ada, "/api/v1/feed"), cats) {
		t.Error("a non-connection's post is in the feed")
	}

	// Edit and delete: the author only; anyone else gets 404.
	if code, _ := e.call(t, bob, http.MethodPatch, "/api/v1/posts/"+own, `{"body":"hijacked"}`); code != http.StatusNotFound {
		t.Errorf("bob edits ada's post: %d", code)
	}
	if code, p := e.call(t, ada, http.MethodPatch, "/api/v1/posts/"+own, `{"body":"  My edited post  "}`); code != http.StatusOK || p["body"] != "My edited post" || p["edited"] != true {
		t.Errorf("edit: %d %v", code, p)
	}
	for _, body := range []string{`{"body":"   "}`, `{"body":"bell \u0007"}`, fmt.Sprintf(`{"body":%q}`, strings.Repeat("a", 5001))} {
		if code, p := e.call(t, ada, http.MethodPost, "/api/v1/posts", body); code != http.StatusBadRequest || p["field"] != "body" {
			t.Errorf("post %.30s: %d %v, want 400 body", body, code, p)
		}
	}
	if code, _ := e.call(t, bob, http.MethodDelete, "/api/v1/posts/"+own, ""); code != http.StatusNotFound {
		t.Errorf("bob deletes ada's post: %d", code)
	}
	if code, _ := e.call(t, ada, http.MethodDelete, "/api/v1/posts/"+own, ""); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	if code, _ := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+own, ""); code != http.StatusNotFound {
		t.Errorf("a deleted post: %d, want 404", code)
	}
	var deleted bool
	if err := e.pool.QueryRow(t.Context(), "SELECT deleted_at IS NOT NULL FROM posts WHERE id = $1", own).Scan(&deleted); err != nil || !deleted {
		t.Errorf("the row stays, marked deleted: %v %v", deleted, err)
	}

	// A suspended author's posts are hidden while the suspension lasts.
	if _, err := e.pool.Exec(t.Context(), "UPDATE users SET suspended_at = now(), suspended_until = now() + interval '1 hour' WHERE id = $1", bob); err != nil {
		t.Fatal(err)
	}
	if has(e.feedIDs(t, ada, "/api/v1/feed"), bobs) {
		t.Error("a suspended author's post is in the feed")
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE users SET suspended_at = now() - interval '2 hours', suspended_until = now() - interval '1 second' WHERE id = $1", bob); err != nil {
		t.Fatal(err)
	}
	if !has(e.feedIDs(t, ada, "/api/v1/feed"), bobs) {
		t.Error("a suspension that ended still hides the post")
	}

	// A block either way hides the other's posts.
	e.block(t, dan, ada)
	if has(e.feedIDs(t, ada, "/api/v1/feed"), dans) {
		t.Error("a blocker's post is in the feed")
	}
	if code, _ := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+dans, ""); code != http.StatusNotFound {
		t.Errorf("a blocker's post: %d", code)
	}
}

// FR-8.2: 20 a page, newest first; the cursor keeps its place while new posts arrive.
func TestFeedKeysetPaging(t *testing.T) {
	e := newMediaEnv(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO posts (author_id, body, created_at)
		SELECT $1, 'Post ' || i, now() - make_interval(mins => i) FROM generate_series(1, 25) i`, bob); err != nil {
		t.Fatal(err)
	}
	code, body := e.call(t, ada, http.MethodGet, "/api/v1/feed", "")
	if code != http.StatusOK {
		t.Fatalf("feed: %d %v", code, body)
	}
	first, next := postIDs(t, body)
	if len(first) != 20 || next == "" {
		t.Fatalf("first page: %d items, cursor %q", len(first), next)
	}
	newest := e.post(t, bob, "Arrived meanwhile")["id"].(string)
	code, body = e.call(t, ada, http.MethodGet, "/api/v1/feed?cursor="+url.QueryEscape(next), "")
	if code != http.StatusOK {
		t.Fatalf("second page: %d %v", code, body)
	}
	second, last := postIDs(t, body)
	if len(second) != 5 || last != "" || has(second, newest) {
		t.Errorf("second page = %d items, cursor %q", len(second), last)
	}
	for _, id := range second {
		if has(first, id) {
			t.Errorf("%s on both pages", id)
		}
	}
	if code, body := e.call(t, ada, http.MethodGet, "/api/v1/feed?cursor=nonsense", ""); code != http.StatusBadRequest || body["field"] != "cursor" {
		t.Errorf("bad cursor: %d %v", code, body)
	}
}

// FR-8.1: a link names one of the author's own confirmed publications or projects; it is
// dropped when the publication is unlinked or the author leaves the project, and an
// archived project's link shows only to its members.
func TestPostLinks(t *testing.T) {
	e := newMediaEnv(t)
	ada, bob := e.projectUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	var pub, other string
	if err := e.pool.QueryRow(t.Context(), "INSERT INTO publications (title) VALUES ('Graph learning at scale') RETURNING id").Scan(&pub); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(t.Context(), "INSERT INTO publications (title) VALUES ('Not hers') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), "INSERT INTO user_publications (user_id, publication_id, confirmed_at) VALUES ($1, $2, now()), ($3, $4, now())", ada, pub, bob, other); err != nil {
		t.Fatal(err)
	}
	link := func(kind, id string) string {
		return fmt.Sprintf(`{"body":"See this","link":{"type":%q,"id":%q}}`, kind, id)
	}
	code, p := e.call(t, ada, http.MethodPost, "/api/v1/posts", link("publication", pub))
	if code != http.StatusCreated {
		t.Fatalf("post with link: %d %v", code, p)
	}
	l, _ := p["link"].(map[string]any)
	if l == nil || l["title"] != "Graph learning at scale" || l["type"] != "publication" || l["id"] != pub {
		t.Errorf("link = %v", p["link"])
	}
	pubPost := p["id"].(string)
	if code, p := e.call(t, ada, http.MethodPost, "/api/v1/posts", link("publication", other)); code != http.StatusBadRequest || p["field"] != "link.id" {
		t.Errorf("another's publication: %d %v", code, p)
	}
	projectID, _ := e.ownProject(t, ada, "Graph study")
	if code, p := e.call(t, bob, http.MethodPost, "/api/v1/posts", link("project", projectID)); code != http.StatusBadRequest || p["field"] != "link.id" {
		t.Errorf("a project bob is not in: %d %v", code, p)
	}
	code, p = e.call(t, ada, http.MethodPost, "/api/v1/posts", link("project", projectID))
	if code != http.StatusCreated || p["link"] == nil {
		t.Fatalf("own project: %d %v", code, p)
	}
	projectPost := p["id"].(string)

	// Archived: members still see the link, others do not.
	if _, err := e.pool.Exec(t.Context(), "UPDATE projects SET status = 'archived' WHERE id = $1", projectID); err != nil {
		t.Fatal(err)
	}
	if _, p := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+projectPost, ""); p["link"] != nil {
		t.Errorf("a non-member sees an archived project's link: %v", p["link"])
	}
	if _, p := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+projectPost, ""); p["link"] == nil {
		t.Error("a member does not see the archived project's link")
	}

	// Unlinked publication: the post stays, its link goes.
	if _, err := e.pool.Exec(t.Context(), "DELETE FROM user_publications WHERE user_id = $1 AND publication_id = $2", ada, pub); err != nil {
		t.Fatal(err)
	}
	if code, p := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+pubPost, ""); code != http.StatusOK || p["link"] != nil {
		t.Errorf("after unlinking: %d %v", code, p["link"])
	}

	// Leaving a project drops the link of the member's posts.
	if _, err := e.pool.Exec(t.Context(), "INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'editor')", projectID, bob); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE projects SET status = 'open' WHERE id = $1", projectID); err != nil {
		t.Fatal(err)
	}
	code, p = e.call(t, bob, http.MethodPost, "/api/v1/posts", link("project", projectID))
	if code != http.StatusCreated {
		t.Fatalf("member's post: %d %v", code, p)
	}
	bobsPost := p["id"].(string)
	if _, err := e.pool.Exec(t.Context(), "DELETE FROM project_members WHERE project_id = $1 AND user_id = $2", projectID, bob); err != nil {
		t.Fatal(err)
	}
	if code, p := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+bobsPost, ""); code != http.StatusOK || p["link"] != nil {
		t.Errorf("after leaving: %d %v", code, p["link"])
	}
	// The link can be cleared by an edit.
	if code, p := e.call(t, ada, http.MethodPatch, "/api/v1/posts/"+projectPost, `{"link":null}`); code != http.StatusOK || p["link"] != nil || p["edited"] != true {
		t.Errorf("clear link: %d %v", code, p)
	}
}

// rawNotices returns userID's notifications as the API shows them.
func (e mediaEnv) rawNotices(t *testing.T, userID string) []map[string]any {
	t.Helper()
	code, body := e.call(t, userID, http.MethodGet, "/api/v1/notifications?limit=50", "")
	if code != http.StatusOK {
		t.Fatalf("notifications: %d %v", code, body)
	}
	var out []map[string]any
	for _, it := range body["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func ofType(items []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, it := range items {
		if it["type"] == typ {
			out = append(out, it)
		}
	}
	return out
}

// FR-8.3, FR-9.7: likes are idempotent and counted; the author gets one notification per
// post naming the latest liker and how many others. FR-8.4, FR-9.3: comments oldest first;
// the comment's author and the post's author may delete one.
func TestLikesAndComments(t *testing.T) {
	e := newMediaEnv(t)
	ada, bob, cat, dan := e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	e.friends(t, ada, cat)
	id := e.post(t, ada, "Like me")["id"].(string)
	like := "/api/v1/posts/" + id + "/like"
	for i := 0; i < 2; i++ {
		if code, p := e.call(t, bob, http.MethodPut, like, ""); code != http.StatusOK || p["likeCount"] != float64(1) || p["likedByMe"] != true {
			t.Errorf("like %d: %d %v", i, code, p)
		}
	}
	if code, p := e.call(t, cat, http.MethodPut, like, ""); code != http.StatusOK || p["likeCount"] != float64(2) {
		t.Errorf("second liker: %d %v", code, p)
	}
	if code, _ := e.call(t, dan, http.MethodPut, like, ""); code != http.StatusNotFound {
		t.Errorf("a non-connection likes: %d", code)
	}
	likes := ofType(e.rawNotices(t, ada), "post_like")
	if len(likes) != 1 || likes[0]["actor"].(map[string]any)["userId"] != cat || likes[0]["othersCount"] != float64(1) || likes[0]["link"] != "/posts/"+id {
		t.Fatalf("like notifications = %v", likes)
	}
	// cat takes the like back: the notification names bob again; bob too: it goes.
	for i := 0; i < 2; i++ {
		if code, p := e.call(t, cat, http.MethodDelete, like, ""); code != http.StatusOK || p["likeCount"] != float64(1) || p["likedByMe"] != false {
			t.Errorf("unlike %d: %d %v", i, code, p)
		}
	}
	likes = ofType(e.rawNotices(t, ada), "post_like")
	if len(likes) != 1 || likes[0]["actor"].(map[string]any)["userId"] != bob || likes[0]["othersCount"] != float64(0) {
		t.Errorf("after cat's unlike = %v", likes)
	}
	e.call(t, bob, http.MethodDelete, like, "")
	if likes = ofType(e.rawNotices(t, ada), "post_like"); len(likes) != 0 {
		t.Errorf("after every unlike = %v", likes)
	}
	// Liking one's own post notifies nobody.
	e.call(t, ada, http.MethodPut, like, "")
	if likes = ofType(e.rawNotices(t, ada), "post_like"); len(likes) != 0 {
		t.Errorf("own like notified: %v", likes)
	}

	comments := "/api/v1/posts/" + id + "/comments"
	code, c1 := e.call(t, bob, http.MethodPost, comments, `{"body":"First!"}`)
	if code != http.StatusCreated || c1["canDelete"] != true {
		t.Fatalf("comment: %d %v", code, c1)
	}
	_, c2 := e.call(t, cat, http.MethodPost, comments, `{"body":"Second"}`)
	if code, _ := e.call(t, dan, http.MethodPost, comments, `{"body":"Hi"}`); code != http.StatusNotFound {
		t.Errorf("a non-connection comments: %d", code)
	}
	if code, p := e.call(t, bob, http.MethodPost, comments, fmt.Sprintf(`{"body":%q}`, strings.Repeat("a", 2001))); code != http.StatusBadRequest || p["field"] != "body" {
		t.Errorf("long comment: %d %v", code, p)
	}
	code, list := e.call(t, ada, http.MethodGet, comments, "")
	ids, _ := postIDs(t, list)
	if code != http.StatusOK || len(ids) != 2 || ids[0] != c1["id"] || ids[1] != c2["id"] {
		t.Errorf("comments = %d %v", code, ids)
	}
	if n := ofType(e.rawNotices(t, ada), "post_comment"); len(n) != 2 {
		t.Errorf("comment notifications = %v", n)
	}
	if _, p := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+id, ""); p["commentCount"] != float64(2) || p["likeCount"] != float64(1) {
		t.Errorf("counts = %v", p)
	}
	// cat may not delete bob's comment; bob may; ada, the post's author, may delete cat's.
	if code, _ := e.call(t, cat, http.MethodDelete, comments+"/"+c1["id"].(string), ""); code != http.StatusNotFound {
		t.Errorf("another's comment: %d", code)
	}
	if code, _ := e.call(t, bob, http.MethodDelete, comments+"/"+c1["id"].(string), ""); code != http.StatusNoContent {
		t.Errorf("own comment: %d", code)
	}
	if code, _ := e.call(t, ada, http.MethodDelete, comments+"/"+c2["id"].(string), ""); code != http.StatusNoContent {
		t.Errorf("post author deletes a comment: %d", code)
	}
	if _, p := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+id, ""); p["commentCount"] != float64(0) {
		t.Errorf("count after deletes = %v", p["commentCount"])
	}
	// Deleting the post takes its notifications back.
	e.call(t, bob, http.MethodPost, comments, `{"body":"Again"}`)
	e.call(t, ada, http.MethodDelete, "/api/v1/posts/"+id, "")
	if n := ofType(e.rawNotices(t, ada), "post_comment"); len(n) != 0 {
		t.Errorf("notifications of a deleted post = %v", n)
	}
}

// FR-15.2: users report posts and comments, once each while open; an administrator removes
// an item with a reason, which hides it everywhere, keeps it for audit, records the action,
// resolves the report and tells the author the reason only.
func TestPostReportsAndRemoval(t *testing.T) {
	e := newModEnv(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	const spam = "Buy cheap pills at example dot com"
	id := e.post(t, ada, spam)["id"].(string)
	e.call(t, bob, http.MethodPut, "/api/v1/posts/"+id+"/like", "")
	_, c := e.call(t, ada, http.MethodPost, "/api/v1/posts/"+id+"/comments", `{"body":"My own comment"}`)
	reports := "/api/v1/posts/" + id + "/reports"

	if code, p := e.call(t, ada, http.MethodPost, reports, `{"reason":"spam"}`); code != http.StatusBadRequest || p["code"] != "cannot_report_own_content" {
		t.Errorf("own post: %d %v", code, p)
	}
	if code, p := e.call(t, bob, http.MethodPost, reports, `{"reason":"bogus"}`); code != http.StatusBadRequest || p["field"] != "reason" {
		t.Errorf("bad reason: %d %v", code, p)
	}
	code, r := e.call(t, bob, http.MethodPost, reports, `{"reason":"spam","details":"Selling pills"}`)
	if code != http.StatusCreated {
		t.Fatalf("report: %d %v", code, r)
	}
	if code, p := e.call(t, bob, http.MethodPost, reports, `{"reason":"spam"}`); code != http.StatusConflict || p["code"] != "already_reported" {
		t.Errorf("second report: %d %v", code, p)
	}
	// A comment is a separate item.
	if code, p := e.call(t, bob, http.MethodPost, "/api/v1/posts/"+id+"/comments/"+c["id"].(string)+"/reports", `{"reason":"harassment"}`); code != http.StatusCreated {
		t.Errorf("comment report: %d %v", code, p)
	}
	if code, _ := e.call(t, bob, http.MethodGet, "/api/v1/admin/post-reports", ""); code != http.StatusForbidden {
		t.Errorf("a researcher lists reports: %d", code)
	}
	code, list := e.adminDo(t, http.MethodGet, "/api/v1/admin/post-reports?status=open", "")
	if code != http.StatusOK || list["total"] != float64(2) {
		t.Errorf("open reports: %d %v", code, list)
	}
	code, detail := e.adminDo(t, http.MethodGet, "/api/v1/admin/post-reports/"+r["id"].(string), "")
	if code != http.StatusOK || detail["post"].(map[string]any)["body"] != spam {
		t.Errorf("report detail: %d %v", code, detail)
	}

	// Removal needs a reason; a report about another item is refused and undoes nothing.
	removal := "/api/v1/admin/posts/" + id + "/removal"
	if code, p := e.adminDo(t, http.MethodPost, removal, `{"reason":"short"}`); code != http.StatusBadRequest || p["field"] != "reason" {
		t.Errorf("short reason: %d %v", code, p)
	}
	code, act := e.adminDo(t, http.MethodPost, removal, `{"reason":"Advertising is not allowed","note":"`+modSecret+`","reportId":"`+r["id"].(string)+`"}`)
	if code != http.StatusOK || act["action"] != "post_removed" || act["contentId"] != id || act["userId"] != ada {
		t.Fatalf("remove: %d %v", code, act)
	}
	if code, p := e.adminDo(t, http.MethodPost, removal, `{"reason":"Advertising is not allowed"}`); code != http.StatusConflict || p["code"] != "already_removed" {
		t.Errorf("second removal: %d %v", code, p)
	}
	// Hidden everywhere, kept for audit.
	if code, _ := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+id, ""); code != http.StatusNotFound {
		t.Errorf("removed post: %d", code)
	}
	if code, _ := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+id, ""); code != http.StatusNotFound {
		t.Errorf("removed post, by its author: %d", code)
	}
	if has(e.feedIDs(t, bob, "/api/v1/feed"), id) || has(e.feedIDs(t, bob, "/api/v1/users/"+ada+"/posts"), id) {
		t.Error("a removed post is listed")
	}
	if code, _ := e.call(t, bob, http.MethodGet, "/api/v1/posts/"+id+"/comments", ""); code != http.StatusNotFound {
		t.Errorf("comments of a removed post: %d", code)
	}
	if code, p := e.call(t, bob, http.MethodGet, "/api/v1/search/posts?mode=keyword&q=pills", ""); code != http.StatusOK || p["total"] != float64(0) {
		t.Errorf("search finds a removed post: %d %v", code, p)
	}
	var removedBy string
	if err := e.pool.QueryRow(t.Context(), "SELECT removed_by::text FROM posts WHERE id = $1 AND removal_reason = 'Advertising is not allowed'", id).Scan(&removedBy); err != nil || removedBy != e.admin {
		t.Errorf("audit: %q %v", removedBy, err)
	}
	_, detail = e.adminDo(t, http.MethodGet, "/api/v1/admin/post-reports/"+r["id"].(string), "")
	if rep := detail["report"].(map[string]any); rep["status"] != "resolved" || rep["outcome"] != "action_taken" {
		t.Errorf("report after removal = %v", rep)
	}
	_, hist := e.adminDo(t, http.MethodGet, userPath(ada, "moderation"), "")
	items, _ := hist["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["action"] != "post_removed" || items[0].(map[string]any)["report"] == nil {
		t.Errorf("history = %v", hist["items"])
	}
	// The author is told the reason, never the note or the post's text.
	n := ofType(e.rawNotices(t, ada), "post_removed")
	if len(n) != 1 || n[0]["reason"] != "Advertising is not allowed" || n[0]["actor"] != nil {
		t.Errorf("removal notification = %v", n)
	}
	mail := strings.Join(e.mail.all(), "\n")
	if !strings.Contains(mail, "Advertising is not allowed") || strings.Contains(mail, spam) || strings.Contains(mail, modSecret) {
		t.Errorf("email = %q", mail)
	}

	// A comment: removed for everyone, counted by no one.
	id2 := e.post(t, ada, "A clean post")["id"].(string)
	_, bc := e.call(t, bob, http.MethodPost, "/api/v1/posts/"+id2+"/comments", `{"body":"A rude comment"}`)
	code, act = e.adminDo(t, http.MethodPost, "/api/v1/admin/comments/"+bc["id"].(string)+"/removal", `{"reason":"Insults are not allowed"}`)
	if code != http.StatusOK || act["action"] != "comment_removed" || act["userId"] != bob {
		t.Fatalf("remove comment: %d %v", code, act)
	}
	if _, p := e.call(t, ada, http.MethodGet, "/api/v1/posts/"+id2, ""); p["commentCount"] != float64(0) {
		t.Errorf("count after removal = %v", p["commentCount"])
	}
	if n := ofType(e.rawNotices(t, bob), "comment_removed"); len(n) != 1 || n[0]["reason"] != "Insults are not allowed" {
		t.Errorf("comment removal notification = %v", n)
	}

	// FR-15.10: an administrator's post is not removed.
	adminPost := e.post(t, e.admin, "Announcement")["id"].(string)
	if code, p := e.adminDo(t, http.MethodPost, "/api/v1/admin/posts/"+adminPost+"/removal", `{"reason":"Advertising is not allowed"}`); code != http.StatusForbidden {
		t.Errorf("admin's post: %d %v", code, p)
	}
	if code, _ := e.call(t, bob, http.MethodPost, "/api/v1/admin/posts/"+id2+"/removal", `{"reason":"Advertising is not allowed"}`); code != http.StatusForbidden {
		t.Errorf("a researcher removes: %d", code)
	}
}

// FR-15.3: the users list searches names and addresses and filters by state now.
func TestAdminUsersFilter(t *testing.T) {
	e := newModEnv(t)
	ada, bob := e.newProfileUser(t), e.newProfileUser(t)
	name := "Zed" + testenv.Word(t)
	if _, err := e.pool.Exec(t.Context(), "UPDATE profiles SET full_name = $1 WHERE user_id = $2", name, ada); err != nil {
		t.Fatal(err)
	}
	e.suspend(t, bob, `{"reason":"`+modReason+`"}`)
	users := func(query string) map[string]bool {
		t.Helper()
		code, body := e.adminDo(t, http.MethodGet, "/api/v1/admin/users?"+query, "")
		if code != http.StatusOK {
			t.Fatalf("users %s: %d %v", query, code, body)
		}
		out := map[string]bool{}
		for _, it := range body["items"].([]any) {
			out[it.(map[string]any)["id"].(string)] = true
		}
		return out
	}
	if got := users("q=" + url.QueryEscape(strings.ToLower(name))); len(got) != 1 || !got[ada] {
		t.Errorf("by name = %v", got)
	}
	if got := users("status=suspended"); len(got) != 1 || !got[bob] {
		t.Errorf("suspended = %v", got)
	}
	if got := users("status=active"); got[bob] || !got[ada] {
		t.Errorf("active = %v", got)
	}
	if code, body := e.adminDo(t, http.MethodGet, "/api/v1/admin/users?status=banned", ""); code != http.StatusBadRequest || body["field"] != "status" {
		t.Errorf("bad status: %d %v", code, body)
	}
}

// FR-8.1: 20 posts a day, then 429 with Retry-After.
func TestPostRateLimit(t *testing.T) {
	e := newMediaEnv(t)
	ada := e.newProfileUser(t)
	for i := 1; i <= 20; i++ {
		e.post(t, ada, fmt.Sprintf("Post %d", i))
	}
	rec := e.send(t, ada, http.MethodPost, "/api/v1/posts", strings.NewReader(`{"body":"One too many"}`), "application/json")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("post 21: %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

// AI-5.3: post search finds only posts the viewer may see, by keyword and by meaning; with
// the AI service down it falls back to keywords and says so (AI-5.4).
func TestSearchPosts(t *testing.T) {
	ai := newFakeAIService(t)
	e := newMediaEnvOnPool(t, testenv.DB(t), "", "", envOptions{ai: ai.client()})
	ada, bob, cat := e.newProfileUser(t), e.newProfileUser(t), e.newProfileUser(t)
	e.friends(t, ada, bob)
	w := strings.ToLower(testenv.Word(t))
	byWord := e.post(t, bob, "Notes on "+w+" sampling")["id"].(string)
	stranger := e.post(t, cat, "Also about "+w)["id"].(string)
	// near shares no word with the query; its embedding is the query's own vector.
	near := e.post(t, bob, "Radiology with deep networks")["id"].(string)
	q := "Medical IMAGING " + w
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO post_embeddings (post_id, model, content_hash, embedding, chunk_count)
		VALUES ($1, $2, repeat('b', 64), CAST($3::text AS vector), 1)`,
		near, fakeServiceModel, vectorLiteral(aiclient.FakeVector(aiclient.KindQuery, strings.ToLower(q)))); err != nil {
		t.Fatal(err)
	}
	search := func(query string) (int, map[string]any) {
		t.Helper()
		return e.call(t, ada, http.MethodGet, "/api/v1/search/posts?"+query, "")
	}
	matched := func(body map[string]any) map[string]string {
		out := map[string]string{}
		items, _ := body["items"].([]any)
		for _, it := range items {
			m := it.(map[string]any)
			out[m["id"].(string)] = m["matchedOn"].(string)
		}
		return out
	}
	code, body := search("mode=keyword&q=" + url.QueryEscape(strings.ToUpper(w)))
	if got := matched(body); code != http.StatusOK || body["mode"] != "keyword" || len(got) != 1 || got[byWord] != "text" {
		t.Errorf("keyword: %d %v", code, body)
	}
	code, body = search("q=" + url.QueryEscape(q))
	got := matched(body)
	if code != http.StatusOK || body["mode"] != "hybrid" || got[near] != "meaning" || got[stranger] != "" {
		t.Errorf("hybrid: %d %v", code, body)
	}
	if code, body := search("q=a"); code != http.StatusBadRequest || body["code"] != "invalid_query" {
		t.Errorf("short: %d %v", code, body)
	}
	if code, body := search("mode=meaning&q=abc"); code != http.StatusBadRequest || body["field"] != "mode" {
		t.Errorf("bad mode: %d %v", code, body)
	}
	// A deleted post leaves search at once, its embedding with it.
	e.call(t, bob, http.MethodDelete, "/api/v1/posts/"+near, "")
	var left int
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM post_embeddings WHERE post_id = $1", near).Scan(&left); err != nil || left != 0 {
		t.Errorf("embedding after delete: %d %v", left, err)
	}
	_, body = search("q=" + url.QueryEscape(q))
	if matched(body)[near] != "" {
		t.Errorf("a deleted post is found: %v", body)
	}
	ai.down.Store(true)
	_, body = search("q=" + url.QueryEscape(w))
	if body["mode"] != "keyword_fallback" || matched(body)[byWord] != "text" {
		t.Errorf("AI down: %v", body)
	}
}
