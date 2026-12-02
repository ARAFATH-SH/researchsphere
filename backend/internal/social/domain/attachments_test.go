package domain

import (
	"reflect"
	"testing"
)

func TestPostForViewer(t *testing.T) {
	all := []PostAttachment{
		{ID: "a", Status: StatusClean},
		{ID: "b", Status: StatusPending},
		{ID: "c", Status: StatusInfected},
		{ID: "d", Status: StatusFailed},
		{ID: "e", Status: StatusClean},
	}
	ids := func(as []PostAttachment) []string {
		out := []string{}
		for _, a := range as {
			out = append(out, a.ID)
		}
		return out
	}
	tests := []struct {
		name   string
		viewer string
		in     []PostAttachment
		want   []string
	}{
		{"the author sees every attachment, in order", "author", all, []string{"a", "b", "c", "d", "e"}},
		{"another viewer sees only the clean ones, in order", "friend", all, []string{"a", "e"}},
		{"another viewer of a post whose files are all pending sees none", "friend", all[1:4], []string{}},
		{"no attachments stay none", "friend", []PostAttachment{}, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Post{Author: Person{UserID: "author"}, Attachments: append([]PostAttachment(nil), tt.in...)}
			p.HideUnscannedFrom(tt.viewer)
			if got := ids(p.Attachments); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("attachments = %v, want %v", got, tt.want)
			}
			if p.Attachments == nil {
				t.Error("attachments became nil, want an empty list")
			}
		})
	}
}
