package api

import (
	"slices"
	"testing"

	"github.com/cusconf/cusconf/internal/profile"
)

func TestDropSource(t *testing.T) {
	p := profile.Profile{
		Name:    "P",
		Sources: []string{"a", "b"},
		Groups: []profile.Group{
			{Name: "BBC", Nodes: &profile.Filter{Sources: []string{"a"}}},
			{Name: "Mix", MemberFilter: &profile.Filter{Sources: []string{"a", "c"}}},
			{Name: "Other"},
		},
	}
	used, only := dropSource(&p, "a")
	if !used || len(only) != 1 || only[0] != `group "BBC" of profile "P"` {
		t.Fatalf("used=%v only=%v", used, only)
	}
	if !slices.Equal(p.Sources, []string{"b"}) || !slices.Equal(p.Groups[1].MemberFilter.Sources, []string{"c"}) {
		t.Fatalf("sources not dropped: %v %v", p.Sources, p.Groups[1].MemberFilter.Sources)
	}
	if used, only := dropSource(&p, "zzz"); used || only != nil {
		t.Fatalf("unused source reported: %v %v", used, only)
	}
}
