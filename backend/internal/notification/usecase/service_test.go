package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ARAFATH-SH/researchsphere/backend/internal/notification/domain"
)

var ctx = context.Background()

// fakeStore keeps notifications in memory and applies the schema's rule of one
// notification per recipient, actor and connection type (an upsert). hidden holds actors
// who are suspended or not verified. A test sets err to make every call fail.
type fakeStore struct {
	rows    []*domain.Notification
	hidden  map[string]bool
	pending map[string]bool // connection requests still pending, by ID
	clock   time.Time
	next    int
	err     error
	lastLim int
}

var _ domain.Store = (*fakeStore)(nil)

func newFakeStore() *fakeStore {
	return &fakeStore{hidden: map[string]bool{}, pending: map[string]bool{},
		clock: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)}
}

func (s *fakeStore) visible(n *domain.Notification) bool { return !s.hidden[n.ActorID] }

func (s *fakeStore) DeleteBetween(_ context.Context, a, b string) error {
	if s.err != nil {
		return s.err
	}
	s.rows = slices.DeleteFunc(s.rows, func(n *domain.Notification) bool {
		return (n.RecipientID == a && n.ActorID == b) || (n.RecipientID == b && n.ActorID == a)
	})
	return nil
}

func (s *fakeStore) Put(_ context.Context, n domain.Notification) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.clock = s.clock.Add(time.Second)
	for _, r := range s.rows {
		connection := n.Type == domain.TypeConnectionRequestReceived || n.Type == domain.TypeConnectionRequestAccepted
		project := domain.IsProjectType(n.Type) && r.SubjectID == n.SubjectID
		if (connection || project) && r.RecipientID == n.RecipientID && r.ActorID == n.ActorID && r.Type == n.Type {
			r.SubjectID, r.CreatedAt, r.ReadAt = n.SubjectID, s.clock, nil
			return r.ID, nil
		}
	}
	s.next++
	n.ID = fmt.Sprintf("00000000-0000-0000-0000-%012d", s.next)
	n.CreatedAt, n.ReadAt = s.clock, nil
	s.rows = append(s.rows, &n)
	return n.ID, nil
}

// PostUnliked deletes the post_like notification; the hand-over is tested on the database.
func (s *fakeStore) PostUnliked(ctx context.Context, postID, recipientID, _ string) (bool, error) {
	return s.DeleteFor(ctx, domain.TypePostLike, postID, recipientID)
}

func (s *fakeStore) Find(_ context.Context, recipientID, id string) (domain.Item, error) {
	for _, r := range s.rows {
		if r.ID == id && r.RecipientID == recipientID && s.visible(r) {
			return domain.Item{Notification: *r}, nil
		}
	}
	return domain.Item{}, domain.ErrNotFound
}

func (s *fakeStore) DeleteFor(_ context.Context, t domain.Type, subjectID, recipientID string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	before := len(s.rows)
	s.rows = slices.DeleteFunc(s.rows, func(r *domain.Notification) bool {
		return r.Type == t && r.SubjectID == subjectID && r.RecipientID == recipientID
	})
	return len(s.rows) < before, nil
}

func (s *fakeStore) DeleteFrom(_ context.Context, t domain.Type, subjectID, actorID string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	var recipients []string
	s.rows = slices.DeleteFunc(s.rows, func(r *domain.Notification) bool {
		hit := r.Type == t && r.SubjectID == subjectID && r.ActorID == actorID
		if hit {
			recipients = append(recipients, r.RecipientID)
		}
		return hit
	})
	return recipients, nil
}

func (s *fakeStore) DeleteBySubject(_ context.Context, t domain.Type, subjectID string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	var recipients []string
	s.rows = slices.DeleteFunc(s.rows, func(r *domain.Notification) bool {
		hit := r.Type == t && r.SubjectID == subjectID
		if hit {
			recipients = append(recipients, r.RecipientID)
		}
		return hit
	})
	return recipients, nil
}

func (s *fakeStore) List(_ context.Context, recipientID string, after *domain.Cursor, limit int) ([]domain.Item, error) {
	if s.err != nil {
		return nil, s.err
	}
	s.lastLim = limit
	var mine []*domain.Notification
	for _, r := range s.rows {
		if r.RecipientID == recipientID && s.visible(r) {
			mine = append(mine, r)
		}
	}
	slices.SortFunc(mine, func(a, b *domain.Notification) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	var out []domain.Item
	for _, r := range mine {
		if after != nil && !olderThan(r, after) {
			continue
		}
		if len(out) == limit {
			break
		}
		p := s.pending[r.SubjectID]
		item := domain.Item{Notification: *r, RequestPending: &p}
		if r.ActorID != "" {
			item.Actor = &domain.Actor{UserID: r.ActorID, FullName: "Name of " + r.ActorID}
		}
		out = append(out, item)
	}
	return out, nil
}

// olderThan reports whether r comes after the cursor in the list order.
func olderThan(r *domain.Notification, c *domain.Cursor) bool {
	return r.CreatedAt.Before(c.CreatedAt) || r.CreatedAt.Equal(c.CreatedAt) && r.ID < c.ID
}

func (s *fakeStore) CountUnread(_ context.Context, recipientID string) (int, error) {
	n := 0
	for _, r := range s.rows {
		if r.RecipientID == recipientID && r.ReadAt == nil && s.visible(r) {
			n++
		}
	}
	return n, s.err
}

func (s *fakeStore) MarkRead(_ context.Context, id, recipientID string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	for _, r := range s.rows {
		if r.ID == id && r.RecipientID == recipientID && s.visible(r) {
			if r.ReadAt == nil {
				t := s.clock
				r.ReadAt = &t
			}
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) MarkAllRead(_ context.Context, recipientID string) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n := 0
	for _, r := range s.rows {
		if r.RecipientID == recipientID && r.ReadAt == nil && s.visible(r) {
			t := s.clock
			r.ReadAt = &t
			n++
		}
	}
	return n, nil
}

const (
	ada  = "00000000-0000-0000-0000-00000000000a"
	bob  = "00000000-0000-0000-0000-00000000000b"
	cy   = "00000000-0000-0000-0000-00000000000c"
	req1 = "00000000-0000-0000-0000-0000000000d1"
	req2 = "00000000-0000-0000-0000-0000000000d2"
)

func newEnv() (*Service, *fakeStore) {
	s := newFakeStore()
	return New(s), s
}

func list(t *testing.T, svc *Service, user string) []domain.Item {
	t.Helper()
	p, err := svc.List(ctx, user, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p.Items
}

func count(t *testing.T, svc *Service, user string) int {
	t.Helper()
	n, err := svc.UnreadCount(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Every type has a registry entry with a subject kind and a link (FR-9.5).
func TestRegistryCoversEveryType(t *testing.T) {
	for _, typ := range []domain.Type{domain.TypeConnectionRequestReceived, domain.TypeConnectionRequestAccepted, domain.TypeAccountWarning, domain.TypeGroupAdded,
		domain.TypeAttachmentBlocked, domain.TypeProjectJoinRequest, domain.TypeProjectJoinRequestAccepted, domain.TypeProjectJoinRequestRejected,
		domain.TypeProjectInvitation, domain.TypeProjectInvitationAccepted, domain.TypeProjectInvitationRejected,
		domain.TypeProjectMemberRoleChanged, domain.TypeProjectMemberRemoved, domain.TypeProjectOwnershipTransferred} {
		spec, ok := domain.Registry[typ]
		if !ok || spec.SubjectKind == "" || spec.Link == nil {
			t.Errorf("type %s has no complete registry entry", typ)
		}
	}
}

// A sent request notifies the receiver, from the sender (FR-9.1).
func TestConnectionRequestSent(t *testing.T) {
	svc, s := newEnv()
	s.pending[req1] = true
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	items := list(t, svc, bob)
	if len(items) != 1 {
		t.Fatalf("bob has %d notifications, want 1", len(items))
	}
	it := items[0]
	if it.Type != domain.TypeConnectionRequestReceived || it.ActorID != ada || it.SubjectID != req1 || it.Link != "/network" ||
		it.RequestPending == nil || !*it.RequestPending || it.ReadAt != nil {
		t.Errorf("bob's notification %+v, want an unread pending request from ada linking to /network", it)
	}
	if len(list(t, svc, ada)) != 0 {
		t.Error("the sender was notified")
	}
	if count(t, svc, bob) != 1 {
		t.Error("bob's unread count is not 1")
	}
}

// An accepted request notifies the original sender, from the receiver (FR-9.1).
func TestConnectionRequestAccepted(t *testing.T) {
	svc, s := newEnv()
	s.pending[req1] = true
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	s.pending[req1] = false
	if err := svc.ConnectionRequestAccepted(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	items := list(t, svc, ada)
	if len(items) != 1 {
		t.Fatalf("ada has %d notifications, want 1", len(items))
	}
	it := items[0]
	if it.Type != domain.TypeConnectionRequestAccepted || it.ActorID != bob || it.Link != "/profile/"+bob || it.RequestPending != nil {
		t.Errorf("ada's notification %+v, want accepted by bob linking to bob's profile, without requestPending", it)
	}
	if got := list(t, svc, bob); len(got) != 1 || *got[0].RequestPending {
		t.Errorf("bob's received notification %+v, want it kept and no longer pending", got)
	}
}

// Cancelling or rejecting removes the received notification, and re-sending afterwards,
// or while a stale one remains, leaves exactly one.
func TestWithdrawAndResend(t *testing.T) {
	svc, _ := newEnv()
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectionRequestWithdrawn(ctx, req1); err != nil {
		t.Fatal(err)
	}
	if n := len(list(t, svc, bob)); n != 0 {
		t.Fatalf("bob has %d notifications after the withdrawal, want 0", n)
	}
	if count(t, svc, bob) != 0 {
		t.Error("the withdrawn notification is still counted")
	}
	if err := svc.ConnectionRequestSent(ctx, req2, ada, bob); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil { // a stale one is replaced
		t.Fatal(err)
	}
	items := list(t, svc, bob)
	if len(items) != 1 || items[0].SubjectID != req1 {
		t.Errorf("bob has %+v, want one notification about the latest request", items)
	}
	if err := svc.ConnectionRequestWithdrawn(ctx, req2); err != nil {
		t.Fatal(err)
	}
	if len(list(t, svc, bob)) != 1 {
		t.Error("withdrawing another request removed this one")
	}
}

// A re-sent request after the first was read is unread again.
func TestResendIsUnread(t *testing.T) {
	svc, _ := newEnv()
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkAllRead(ctx, bob); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectionRequestSent(ctx, req2, ada, bob); err != nil {
		t.Fatal(err)
	}
	if count(t, svc, bob) != 1 {
		t.Error("the replaced notification is not unread")
	}
}

// Actors who are suspended or unverified are left out of the list and the count.
func TestHiddenActor(t *testing.T) {
	svc, s := newEnv()
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	s.hidden[ada] = true
	if len(list(t, svc, bob)) != 0 || count(t, svc, bob) != 0 {
		t.Error("a hidden actor's notification is shown or counted")
	}
}

// Pages are newest first, follow the cursor without overlap, and the last one has no
// cursor (FR-9.5).
func TestListPaging(t *testing.T) {
	svc, s := newEnv()
	for i := range 25 {
		actor := fmt.Sprintf("00000000-0000-0000-0001-%012d", i)
		if err := svc.ConnectionRequestSent(ctx, fmt.Sprintf("00000000-0000-0000-0002-%012d", i), actor, bob); err != nil {
			t.Fatal(err)
		}
	}
	p1, err := svc.List(ctx, bob, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p1.Items) != DefaultLimit || p1.NextCursor == nil || s.lastLim != DefaultLimit+1 {
		t.Fatalf("first page has %d items, cursor %v, asked for %d; want %d with a cursor", len(p1.Items), p1.NextCursor, s.lastLim, DefaultLimit)
	}
	p2, err := svc.List(ctx, bob, *p1.NextCursor, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Items) != 5 || p2.NextCursor != nil {
		t.Fatalf("second page has %d items, cursor %v; want 5 and none", len(p2.Items), p2.NextCursor)
	}
	all := append(p1.Items, p2.Items...)
	seen := map[string]bool{}
	for i, it := range all {
		if seen[it.ID] {
			t.Errorf("%s is on both pages", it.ID)
		}
		seen[it.ID] = true
		if i > 0 && it.CreatedAt.After(all[i-1].CreatedAt) {
			t.Errorf("item %d is newer than the one before", i)
		}
	}
}

func TestListLimit(t *testing.T) {
	svc, s := newEnv()
	ptr := func(n int) *int { return &n }
	for _, tc := range []struct {
		limit *int
		want  int
	}{{nil, DefaultLimit}, {ptr(1), 1}, {ptr(50), 50}, {ptr(51), 50}, {ptr(1000), 50}} {
		if _, err := svc.List(ctx, bob, "", tc.limit); err != nil {
			t.Fatal(err)
		}
		if s.lastLim != tc.want+1 {
			t.Errorf("limit %v asked the store for %d, want %d", tc.limit, s.lastLim, tc.want+1)
		}
	}
	for _, n := range []int{0, -1} {
		if _, err := svc.List(ctx, bob, "", ptr(n)); !errors.Is(err, domain.ErrInvalidLimit) {
			t.Errorf("limit %d: %v, want ErrInvalidLimit", n, err)
		}
	}
}

func TestCursor(t *testing.T) {
	c := domain.Cursor{CreatedAt: time.Date(2026, 11, 2, 9, 0, 0, 123456000, time.UTC), ID: req1}
	got, err := DecodeCursor(EncodeCursor(c))
	if err != nil || !got.CreatedAt.Equal(c.CreatedAt) || got.ID != c.ID {
		t.Errorf("round trip gave %+v, %v; want %+v", got, err, c)
	}
	svc, _ := newEnv()
	for _, bad := range []string{"!!", "bm90aGluZw", EncodeCursor(domain.Cursor{CreatedAt: c.CreatedAt, ID: "x"}),
		"MjAyNi0xMS0wMnwwMDAwMDAwMC0wMDAwLTAwMDAtMDAwMC0wMDAwMDAwMDAwZDE"} {
		if _, err := svc.List(ctx, bob, bad, nil); !errors.Is(err, domain.ErrInvalidCursor) {
			t.Errorf("cursor %q: %v, want ErrInvalidCursor", bad, err)
		}
	}
}

// Marking one read is idempotent; another user's, a hidden one or an unknown ID is
// ErrNotFound (FR-9.6).
func TestMarkRead(t *testing.T) {
	svc, s := newEnv()
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); err != nil {
		t.Fatal(err)
	}
	id := list(t, svc, bob)[0].ID
	for range 2 {
		if err := svc.MarkRead(ctx, bob, id); err != nil {
			t.Fatalf("MarkRead: %v", err)
		}
	}
	if count(t, svc, bob) != 0 || list(t, svc, bob)[0].ReadAt == nil {
		t.Error("the notification is not read")
	}
	for _, tc := range []struct{ user, id string }{{ada, id}, {cy, id}, {bob, req2}, {bob, "not-a-uuid"}} {
		if err := svc.MarkRead(ctx, tc.user, tc.id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("MarkRead(%s, %s): %v, want ErrNotFound", tc.user, tc.id, err)
		}
	}
	s.hidden[ada] = true
	if err := svc.MarkRead(ctx, bob, id); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("MarkRead of a hidden actor's notification: %v, want ErrNotFound", err)
	}
}

// Marking all read marks only the caller's visible unread ones and says how many (FR-9.6).
func TestMarkAllRead(t *testing.T) {
	svc, s := newEnv()
	for _, n := range [][3]string{{req1, ada, bob}, {req2, cy, bob}, {req1, bob, ada}} {
		if err := svc.ConnectionRequestSent(ctx, n[0], n[1], n[2]); err != nil {
			t.Fatal(err)
		}
	}
	s.hidden[cy] = true
	n, err := svc.MarkAllRead(ctx, bob)
	if err != nil || n != 1 {
		t.Fatalf("MarkAllRead = %d, %v; want 1", n, err)
	}
	if n, _ := svc.MarkAllRead(ctx, bob); n != 0 {
		t.Errorf("second MarkAllRead = %d, want 0", n)
	}
	if count(t, svc, ada) != 1 {
		t.Error("another user's notification was marked")
	}
}

func TestStoreErrors(t *testing.T) {
	svc, s := newEnv()
	boom := errors.New("boom")
	s.err = boom
	if err := svc.ConnectionRequestSent(ctx, req1, ada, bob); !errors.Is(err, boom) {
		t.Errorf("ConnectionRequestSent: %v", err)
	}
	if err := svc.ConnectionRequestAccepted(ctx, req1, ada, bob); !errors.Is(err, boom) {
		t.Errorf("ConnectionRequestAccepted: %v", err)
	}
	if err := svc.ConnectionRequestWithdrawn(ctx, req1); !errors.Is(err, boom) {
		t.Errorf("ConnectionRequestWithdrawn: %v", err)
	}
	if _, err := svc.List(ctx, bob, "", nil); !errors.Is(err, boom) {
		t.Errorf("List: %v", err)
	}
	if _, err := svc.UnreadCount(ctx, bob); !errors.Is(err, boom) {
		t.Errorf("UnreadCount: %v", err)
	}
	if err := svc.MarkRead(ctx, bob, req1); !errors.Is(err, boom) {
		t.Errorf("MarkRead: %v", err)
	}
	if _, err := svc.MarkAllRead(ctx, bob); !errors.Is(err, boom) {
		t.Errorf("MarkAllRead: %v", err)
	}
}

// A stored type without a registry entry fails the list instead of sending no link.
func TestUnknownTypeFails(t *testing.T) {
	svc, s := newEnv()
	s.rows = append(s.rows, &domain.Notification{ID: req1, RecipientID: bob, ActorID: ada, Type: "no_such_type", SubjectID: req2, CreatedAt: s.clock})
	if _, err := svc.List(ctx, bob, "", nil); err == nil || !strings.Contains(err.Error(), "registry") {
		t.Errorf("List: %v, want a missing registry entry error", err)
	}
}

// FR-16.9: a block takes back what the two were told about each other, both ways and of
// every type, and nothing about anyone else.
func TestRemoveBetween(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	ctx := t.Context()
	for _, n := range []domain.Notification{
		{RecipientID: "ada", ActorID: "bob", Type: domain.TypeConnectionRequestAccepted, SubjectID: "1"},
		{RecipientID: "bob", ActorID: "ada", Type: domain.TypeConnectionRequestReceived, SubjectID: "2"},
		{RecipientID: "ada", ActorID: "cy", Type: domain.TypeConnectionRequestAccepted, SubjectID: "3"},
	} {
		if _, err := store.Put(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RemoveBetween(ctx, "bob", "ada"); err != nil {
		t.Fatal(err)
	}
	if len(store.rows) != 1 || store.rows[0].ActorID != "cy" {
		t.Errorf("rows left: %+v, want only cy's", store.rows)
	}
}

// A warning is a system notification that links to the warning (FR-15.5).
func TestAccountWarned(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	if err := svc.AccountWarned(context.Background(), "warning-1", "ada"); err != nil {
		t.Fatal(err)
	}
	page, err := svc.List(context.Background(), "ada", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
	it := page.Items[0]
	if it.Type != domain.TypeAccountWarning || it.Actor != nil || it.ActorID != "" || it.Link != "/warnings/warning-1" {
		t.Errorf("item = %+v", it)
	}
	if it.RequestPending != nil {
		t.Errorf("RequestPending = %v, want nil", *it.RequestPending)
	}
}

// fakePublisher records what it hears, one string per event.
type fakePublisher struct{ events []string }

func (p *fakePublisher) Created(_ context.Context, id, recipientID string) {
	p.events = append(p.events, "created "+id+" for "+recipientID)
}

func (p *fakePublisher) UnreadChanged(_ context.Context, recipientID string) {
	p.events = append(p.events, "unread "+recipientID)
}

// The bell updates at once: everything that can change the count reports it (FR-9.4).
func TestPublisherHearsWhatChangesTheBell(t *testing.T) {
	ctx := t.Context()
	first := "00000000-0000-0000-0000-000000000001"
	tests := []struct {
		name string
		act  func(t *testing.T, svc *Service, p *fakePublisher)
		want []string
	}{
		{
			name: "a new notification",
			act: func(t *testing.T, svc *Service, _ *fakePublisher) {
				if err := svc.ConnectionRequestSent(ctx, "r1", "ada", "bob"); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"created " + first + " for bob", "unread bob"},
		},
		{
			name: "a withdrawn request",
			act: func(t *testing.T, svc *Service, p *fakePublisher) {
				if err := svc.ConnectionRequestSent(ctx, "r1", "ada", "bob"); err != nil {
					t.Fatal(err)
				}
				p.events = nil
				if err := svc.ConnectionRequestWithdrawn(ctx, "r1"); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"unread bob"},
		},
		{
			name: "a block removes both sides",
			act: func(t *testing.T, svc *Service, _ *fakePublisher) {
				if err := svc.RemoveBetween(ctx, "ada", "bob"); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"unread ada", "unread bob"},
		},
		{
			name: "marking read",
			act: func(t *testing.T, svc *Service, p *fakePublisher) {
				if err := svc.ConnectionRequestSent(ctx, "r1", "ada", "bob"); err != nil {
					t.Fatal(err)
				}
				p.events = nil
				if err := svc.MarkRead(ctx, "bob", first); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.MarkAllRead(ctx, "bob"); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"unread bob", "unread bob"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &fakePublisher{}
			tt.act(t, New(newFakeStore(), WithPublisher(p)), p)
			if !slices.Equal(p.events, tt.want) {
				t.Errorf("events = %v, want %v", p.events, tt.want)
			}
		})
	}
}

func TestFailedChangesPublishNothing(t *testing.T) {
	store := newFakeStore()
	store.err = errors.New("boom")
	p := &fakePublisher{}
	svc := New(store, WithPublisher(p))
	_ = svc.ConnectionRequestSent(t.Context(), "r1", "ada", "bob")
	_ = svc.ConnectionRequestWithdrawn(t.Context(), "r1")
	_ = svc.RemoveBetween(t.Context(), "ada", "bob")
	if len(p.events) != 0 {
		t.Errorf("events = %v", p.events)
	}
}

func TestGet(t *testing.T) {
	store := newFakeStore()
	svc := New(store)
	if err := svc.ConnectionRequestSent(t.Context(), "r1", "ada", "bob"); err != nil {
		t.Fatal(err)
	}
	id := store.rows[0].ID
	it, err := svc.Get(t.Context(), "bob", id)
	if err != nil {
		t.Fatal(err)
	}
	if it.Link != "/network" {
		t.Errorf("link = %q", it.Link)
	}
	if _, err := svc.Get(t.Context(), "cy", id); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another user's: %v", err)
	}
}

// Being added to a group notifies each new member, from the owner, linking to the group; leaving
// or removal takes it back, for that member only (FR-16.6).
func TestGroupAddedAndAccessLost(t *testing.T) {
	const group = "00000000-0000-0000-0000-0000000000c1"
	p := &fakePublisher{}
	svc := New(newFakeStore(), WithPublisher(p))
	if err := svc.GroupMembersAdded(ctx, group, ada, []string{bob, cy}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{bob, cy} {
		items := list(t, svc, u)
		if len(items) != 1 || items[0].Type != domain.TypeGroupAdded || items[0].ActorID != ada || items[0].SubjectID != group ||
			items[0].Link != "/messaging/"+group || items[0].ReadAt != nil {
			t.Errorf("%s: %+v", u, items)
		}
	}
	p.events = nil
	if err := svc.GroupAccessLost(ctx, group, bob); err != nil {
		t.Fatal(err)
	}
	if len(list(t, svc, bob)) != 0 || len(list(t, svc, cy)) != 1 {
		t.Error("the wrong notification was taken back")
	}
	if !slices.Equal(p.events, []string{"unread " + bob}) {
		t.Errorf("events = %v", p.events)
	}
	p.events = nil
	if err := svc.GroupAccessLost(ctx, group, bob); err != nil || len(p.events) != 0 {
		t.Errorf("nothing to take back: %v %v", err, p.events)
	}
}

// fakeTitles knows the titles each viewer may see, by kind and ID, and records each call.
type fakeTitles struct {
	titles map[string]string // viewer|kind|id -> title
	calls  []string
	err    error
}

func (f *fakeTitles) Titles(_ context.Context, viewerID, kind string, ids []string) (map[string]string, error) {
	f.calls = append(f.calls, fmt.Sprintf("%s %s %v", viewerID, kind, ids))
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]string{}
	for _, id := range ids {
		if title, ok := f.titles[viewerID+"|"+kind+"|"+id]; ok {
			out[id] = title
		}
	}
	return out, nil
}

// FR-9.5: group_added carries the group's current name, asked once for the whole page; a group
// the recipient cannot see has no subject, and other types never have one.
func TestSubjects(t *testing.T) {
	const g1, g2, g3 = "00000000-0000-0000-0000-0000000000c1", "00000000-0000-0000-0000-0000000000c2", "00000000-0000-0000-0000-0000000000c3"
	titles := &fakeTitles{titles: map[string]string{
		bob + "|conversation|" + g1: "Lab", bob + "|conversation|" + g2: "Reading group",
		bob + "|conversation|" + "00000000-0000-0000-0000-0000000000aa": "never asked",
	}}
	svc := New(newFakeStore(), WithSubjectTitles(titles))
	for _, g := range []string{g1, g2, g3} {
		if err := svc.GroupMembersAdded(ctx, g, ada, []string{bob}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.AttachmentBlocked(ctx, g1, bob); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectionRequestSent(ctx, "00000000-0000-0000-0000-0000000000aa", cy, bob); err != nil {
		t.Fatal(err)
	}
	items := list(t, svc, bob)
	if len(titles.calls) != 1 || titles.calls[0] != fmt.Sprintf("%s conversation [%s %s %s]", bob, g3, g2, g1) {
		t.Errorf("calls = %v", titles.calls)
	}
	got := map[string]string{}
	for _, it := range items {
		if it.Subject != nil {
			if it.Type != domain.TypeGroupAdded || it.Subject.Kind != domain.SubjectConversation || it.Subject.ID != it.SubjectID {
				t.Errorf("subject on %+v", it)
			}
			got[it.SubjectID] = it.Subject.Title
		}
	}
	if len(got) != 2 || got[g1] != "Lab" || got[g2] != "Reading group" {
		t.Errorf("subjects = %v", got)
	}

	// Get, which the real-time event uses, fills it too.
	one, err := svc.Get(ctx, bob, items[len(items)-1].ID) // the oldest: g1's
	if err != nil || one.Subject == nil || one.Subject.Title != "Lab" {
		t.Errorf("Get = %+v, %v", one.Subject, err)
	}
	// A failure to read the titles fails the list.
	titles.err = errors.New("down")
	if _, err := svc.List(ctx, bob, "", nil); err == nil {
		t.Error("the list ignored the failure")
	}
	// Without a reader, nothing has a subject.
	plain := New(newFakeStore())
	if err := plain.GroupMembersAdded(ctx, g1, ada, []string{bob}); err != nil {
		t.Fatal(err)
	}
	if it := list(t, plain, bob); it[0].Subject != nil {
		t.Errorf("subject without a reader: %+v", it[0].Subject)
	}
}

// FR-9.2: every project type names the project, links to its page and carries its current
// title; telling the same thing again replaces the earlier notification; only project types
// are accepted.
func TestProjectEvents(t *testing.T) {
	const p1, p2 = "00000000-0000-0000-0000-0000000000d1", "00000000-0000-0000-0000-0000000000d2"
	titles := &fakeTitles{titles: map[string]string{bob + "|project|" + p1: "Corpus"}}
	pub := &fakePublisher{}
	svc := New(newFakeStore(), WithSubjectTitles(titles), WithPublisher(pub))
	types := []domain.Type{
		domain.TypeProjectJoinRequest, domain.TypeProjectJoinRequestAccepted, domain.TypeProjectJoinRequestRejected,
		domain.TypeProjectInvitation, domain.TypeProjectInvitationAccepted, domain.TypeProjectInvitationRejected,
		domain.TypeProjectMemberRoleChanged, domain.TypeProjectMemberRemoved, domain.TypeProjectOwnershipTransferred,
	}
	for _, typ := range types {
		if err := svc.ProjectEvent(ctx, typ, p1, bob, ada); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
	}
	items := list(t, svc, bob)
	if len(items) != len(types) {
		t.Fatalf("bob has %d notifications, want %d", len(items), len(types))
	}
	for _, it := range items {
		if it.ActorID != ada || it.SubjectID != p1 || it.Link != "/projects/"+p1 ||
			it.Subject == nil || it.Subject.Kind != domain.SubjectProject || it.Subject.Title != "Corpus" {
			t.Errorf("%s: %+v subject %+v", it.Type, it.Notification, it.Subject)
		}
	}
	// Again: replaced, not added. About another project: a second one, without a title the
	// recipient may see.
	if err := svc.ProjectEvent(ctx, domain.TypeProjectMemberRoleChanged, p1, bob, ada); err != nil {
		t.Fatal(err)
	}
	if err := svc.ProjectEvent(ctx, domain.TypeProjectMemberRoleChanged, p2, bob, ada); err != nil {
		t.Fatal(err)
	}
	items = list(t, svc, bob)
	if len(items) != len(types)+1 {
		t.Errorf("bob has %d notifications, want %d", len(items), len(types)+1)
	}
	if items[0].SubjectID != p2 || items[0].Subject != nil || items[1].Type != domain.TypeProjectMemberRoleChanged {
		t.Errorf("newest = %+v, next = %+v", items[0], items[1])
	}
	if err := svc.ProjectEvent(ctx, domain.TypeGroupAdded, p1, bob, ada); err == nil {
		t.Error("a type that is not a project type was stored")
	}
}

// A cancelled or decided request takes back the notice of whoever was owner; an answered or
// cancelled invitation takes back the invitee's.
func TestProjectNoticesTakenBack(t *testing.T) {
	const p1 = "00000000-0000-0000-0000-0000000000d1"
	pub := &fakePublisher{}
	svc := New(newFakeStore(), WithPublisher(pub))
	for _, n := range []struct {
		typ              domain.Type
		recipient, actor string
	}{
		{domain.TypeProjectJoinRequest, ada, bob}, // bob asked ada's project
		{domain.TypeProjectJoinRequest, ada, cy},  // cy too
		{domain.TypeProjectInvitation, bob, ada},  // ada invited bob
		{domain.TypeProjectInvitation, cy, ada},   // and cy
	} {
		if err := svc.ProjectEvent(ctx, n.typ, p1, n.recipient, n.actor); err != nil {
			t.Fatal(err)
		}
	}
	pub.events = nil
	if err := svc.ProjectRequestHandled(ctx, p1, bob); err != nil {
		t.Fatal(err)
	}
	if got := list(t, svc, ada); len(got) != 1 || got[0].ActorID != cy {
		t.Errorf("ada keeps %+v, want only cy's request", got)
	}
	if !slices.Equal(pub.events, []string{"unread " + ada}) {
		t.Errorf("events = %v", pub.events)
	}
	pub.events = nil
	if err := svc.ProjectInvitationHandled(ctx, p1, bob); err != nil {
		t.Fatal(err)
	}
	if len(list(t, svc, bob)) != 0 || len(list(t, svc, cy)) != 1 {
		t.Error("the wrong invitation was taken back")
	}
	if !slices.Equal(pub.events, []string{"unread " + bob}) {
		t.Errorf("events = %v", pub.events)
	}
	pub.events = nil
	if err := svc.ProjectInvitationHandled(ctx, p1, bob); err != nil || len(pub.events) != 0 {
		t.Errorf("nothing to take back: %v %v", err, pub.events)
	}
}

type fakeReasons map[string]string

func (r fakeReasons) RemovalReasons(_ context.Context, _ string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		if v, ok := r[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

// FR-9.3, FR-9.7, FR-15.2: likes and comments notify the post's author with a link to the
// post, a deleted post takes them back, and a removal notification carries its reason and
// links to the feed.
func TestPostNotifications(t *testing.T) {
	const (
		author = "00000000-0000-0000-0000-00000000a001"
		liker  = "00000000-0000-0000-0000-00000000a002"
		post   = "00000000-0000-0000-0000-00000000b001"
		other  = "00000000-0000-0000-0000-00000000b002"
	)
	store := newFakeStore()
	svc := New(store, WithRemovalReasons(fakeReasons{other: "Spam links in the post"}))
	ctx := t.Context()
	if err := svc.PostLiked(ctx, post, author, liker); err != nil {
		t.Fatal(err)
	}
	if err := svc.PostCommented(ctx, post, author, liker); err != nil {
		t.Fatal(err)
	}
	if err := svc.ContentRemoved(ctx, domain.TypePostRemoved, other, author); err != nil {
		t.Fatal(err)
	}
	if err := svc.ContentRemoved(ctx, domain.TypePostLike, other, author); err == nil {
		t.Error("ContentRemoved accepted a type that is not a removal")
	}
	page, err := svc.List(ctx, author, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(page.Items))
	}
	for _, it := range page.Items {
		switch it.Type {
		case domain.TypePostLike, domain.TypePostComment:
			if it.Link != "/posts/"+post || it.Reason != nil {
				t.Errorf("%s: link %q, reason %v", it.Type, it.Link, it.Reason)
			}
		case domain.TypePostRemoved:
			if it.Link != "/feed" || it.Reason == nil || *it.Reason != "Spam links in the post" || it.ActorID != "" {
				t.Errorf("removal: %+v", it)
			}
		}
	}
	if err := svc.PostUnliked(ctx, post, author, liker); err != nil {
		t.Fatal(err)
	}
	if err := svc.PostGone(ctx, post); err != nil {
		t.Fatal(err)
	}
	page, err = svc.List(ctx, author, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Type != domain.TypePostRemoved {
		t.Errorf("after the post went: %+v", page.Items)
	}
}
