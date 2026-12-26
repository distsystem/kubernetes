package tenancy

import (
	"reflect"
	"testing"
)

func tree() *Tree {
	return NewTree([]Project{
		{ID: "lab"},
		{ID: "cv", Parent: "lab"},
		{ID: "detect", Parent: "cv"},
		{ID: "boxes", Parent: "detect"},
		{ID: "home-bob", Parent: "lab"},
	})
}

func TestStrongerRolesCoverWeakerOnes(t *testing.T) {
	for _, c := range []struct {
		have, need Role
		want       bool
	}{
		{Admin, Viewer, true},
		{Admin, Admin, true},
		{Editor, Viewer, true},
		{Editor, Admin, false},
		{Viewer, Editor, false},
	} {
		if got := c.have.Covers(c.need); got != c.want {
			t.Errorf("%v covers %v: got %v", c.have, c.need, got)
		}
	}
	for _, r := range []Role{Viewer, Editor, Admin} {
		if parsed, err := ParseRole(r.String()); err != nil || parsed != r {
			t.Errorf("ParseRole(%q) = %v, %v", r, parsed, err)
		}
	}
	if _, err := ParseRole("owner"); err == nil {
		t.Error("ParseRole accepted an unknown role")
	}
}

func ids(path []Project) []string {
	var out []string
	for _, p := range path {
		out = append(out, p.ID)
	}
	return out
}

func TestTheTree(t *testing.T) {
	tr := tree()
	if path, ok := tr.Path("boxes"); !ok || !reflect.DeepEqual(ids(path), []string{"lab", "cv", "detect", "boxes"}) {
		t.Errorf("Path(boxes) = %v, %v", ids(path), ok)
	}
	if _, ok := tr.Path("nowhere"); ok {
		t.Error("Path(nowhere) found a path")
	}
	if !tr.Below("boxes", "cv") || tr.Below("cv", "cv") || tr.Below("cv", "boxes") {
		t.Error("Below")
	}
	for _, c := range []struct{ a, b, want string }{
		{"boxes", "home-bob", "lab"},
		{"boxes", "detect", "detect"},
		{"boxes", "nowhere", ""},
	} {
		if got, _ := tr.CommonAncestor(c.a, c.b); got != c.want {
			t.Errorf("CommonAncestor(%s, %s) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

func TestACycleReachesNoRoot(t *testing.T) {
	tr := NewTree([]Project{{ID: "lab"}, {ID: "a", Parent: "b"}, {ID: "b", Parent: "a"}, {ID: "c", Parent: "a"}})
	for _, id := range []string{"a", "b", "c"} {
		if _, ok := tr.Path(id); ok {
			t.Errorf("Path(%s) reached the root through a cycle", id)
		}
	}
	roles := tr.EffectiveRoles([]Grant{{Project: "a", Team: "t", Role: Admin}}, []Membership{{Team: "t", Person: "alice", Role: Member}})
	if _, ok := roles.Get("alice", "c"); ok {
		t.Error("a grant inside a cycle held below it")
	}
}

func TestAdminHoldsTheSubtreeAndAnyRoleSeesIt(t *testing.T) {
	grants := []Grant{
		{"cv", "u-alice", Admin},
		{"cv", "vision", Editor},
		{"detect", "vision", Viewer},
		{"home-bob", "u-bob", Admin},
	}
	members := []Membership{
		{"u-alice", "alice", Member},
		{"u-bob", "bob", Member},
		{"vision", "bob", Member},
		{"vision", "alice", Member},
	}
	tr := tree()
	roles := tr.EffectiveRoles(grants, members)
	type want struct {
		ok bool
		EffectiveRole
	}
	er := func(role, direct Role, from string) want { return want{true, EffectiveRole{role, direct, from}} }
	for _, c := range []struct {
		who, project string
		want         want
	}{
		{"alice", "cv", er(Admin, Admin, "")},
		{"alice", "detect", er(Admin, Viewer, "cv")},
		{"alice", "boxes", er(Admin, 0, "cv")},
		{"alice", "lab", want{}},
		{"bob", "cv", er(Editor, Editor, "")},
		{"bob", "detect", er(Viewer, Viewer, "")},
		{"bob", "boxes", er(Viewer, 0, "detect")},
	} {
		got, ok := roles.Get(c.who, c.project)
		if ok != c.want.ok || got != c.want.EffectiveRole {
			t.Errorf("%s on %s = %+v, %v; want %+v", c.who, c.project, got, ok, c.want)
		}
	}
	bobs := roles.Held("bob")
	if len(bobs) != 4 || bobs["detect"] != (EffectiveRole{Viewer, Viewer, ""}) {
		t.Errorf("Held(bob) = %+v", bobs)
	}

	grants = append(grants, Grant{"lab", "vision", Admin}, Grant{"boxes", "u-alice", Admin})
	roles = tr.EffectiveRoles(grants, members)
	if got, _ := roles.Get("alice", "boxes"); got != (EffectiveRole{Admin, Admin, ""}) {
		t.Errorf("alice on boxes = %+v", got)
	}
	if got, _ := roles.Get("alice", "detect"); got.InheritedFrom != "cv" {
		t.Errorf("alice on detect inherits from %q, want the nearest admin grant above, cv", got.InheritedFrom)
	}
	if got, _ := roles.Get("bob", "boxes"); got.InheritedFrom != "lab" {
		t.Errorf("bob on boxes inherits from %q, want lab", got.InheritedFrom)
	}
	wantInherited := []Grant{
		{"detect", "vision", Viewer},
		{"cv", "u-alice", Admin},
		{"cv", "vision", Viewer},
		{"lab", "vision", Admin},
	}
	if got := tr.Inherited(grants, "boxes"); !reflect.DeepEqual(got, wantInherited) {
		t.Errorf("Inherited(boxes) = %+v, want the nearest first, other roles as viewer", got)
	}
}
