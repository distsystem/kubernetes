// Package tenancy is Moirai's directory contract: the project tree, the roles teams hold on
// projects, and who holds which role where. It is pure: no I/O, no clock.
package tenancy

import (
	"fmt"
	"sort"
)

// Role is a team's role on a project and, as Below says, below it. A stronger role is greater.
type Role int

const (
	// Viewer sees the project and every project below it in Moirai Web.
	Viewer Role = iota + 1
	// Editor charges pods to the project; also a viewer.
	Editor
	// Admin manages the project's subtree; also a member.
	Admin
)

var roleNames = map[Role]string{Viewer: "viewer", Editor: "editor", Admin: "admin"}

func (r Role) String() string { return roleNames[r] }

// ParseRole reads a role from its name.
func ParseRole(s string) (Role, error) {
	for r, name := range roleNames {
		if name == s {
			return r, nil
		}
	}
	return 0, fmt.Errorf("unknown project role %q", s)
}

// Covers reports whether a holder of r may do what need allows.
func (r Role) Covers(need Role) bool { return r >= need }

// Below is the role a grant of r holds on the projects below: admin stays admin, others see them.
func (r Role) Below() Role {
	if r == Admin {
		return Admin
	}
	return Viewer
}

// TeamRole is a person's role within a team.
type TeamRole int

const (
	// Maintainer manages the team's membership; also a member.
	Maintainer TeamRole = iota + 1
	Member
)

var teamRoleNames = map[TeamRole]string{Maintainer: "maintainer", Member: "member"}

func (r TeamRole) String() string { return teamRoleNames[r] }

// ParseTeamRole reads a team role from its name.
func ParseTeamRole(s string) (TeamRole, error) {
	for r, name := range teamRoleNames {
		if name == s {
			return r, nil
		}
	}
	return 0, fmt.Errorf("unknown team role %q", s)
}

// Project is a node of the tree; Parent is empty only at the root.
type Project struct {
	ID     string
	Parent string
}

// Grant is a team's role on a project.
type Grant struct {
	Project string
	Team    string
	Role    Role
}

// Membership is a person's role within a team.
type Membership struct {
	Team   string
	Person string
	Role   TeamRole
}

// Tree is the project tree.
type Tree struct {
	projects map[string]Project
	children map[string][]string
}

// NewTree builds the tree of projects; the root is the one without a parent.
func NewTree(projects []Project) *Tree {
	t := &Tree{projects: map[string]Project{}, children: map[string][]string{}}
	for _, p := range projects {
		t.projects[p.ID] = p
		t.children[p.Parent] = append(t.children[p.Parent], p.ID)
	}
	for _, c := range t.children {
		sort.Strings(c)
	}
	return t
}

// Get returns the project id.
func (t *Tree) Get(id string) (Project, bool) {
	p, ok := t.projects[id]
	return p, ok
}

// Path returns the projects from the root down to id. ok is false when id is not in the tree or
// its chain of parents does not reach the root: a parent is missing or the chain is a cycle,
// which concurrent moves can create.
func (t *Tree) Path(id string) (path []Project, ok bool) {
	seen := map[string]bool{}
	for at, found := t.projects[id]; found; at, found = t.projects[at.Parent] {
		if seen[at.ID] {
			return nil, false
		}
		seen[at.ID] = true
		path = append(path, at)
		if at.Parent == "" {
			for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
				path[i], path[j] = path[j], path[i]
			}
			return path, true
		}
	}
	return nil, false
}

// Below reports whether p lies under ancestor, not counting p itself.
func (t *Tree) Below(p, ancestor string) bool {
	path, ok := t.Path(p)
	if !ok {
		return false
	}
	for _, a := range path[:len(path)-1] {
		if a.ID == ancestor {
			return true
		}
	}
	return false
}

// CommonAncestor returns the nearest project that a and b both are or lie under.
func (t *Tree) CommonAncestor(a, b string) (string, bool) {
	pa, okA := t.Path(a)
	pb, okB := t.Path(b)
	if !okA || !okB {
		return "", false
	}
	common := ""
	for i := 0; i < len(pa) && i < len(pb) && pa[i].ID == pb[i].ID; i++ {
		common = pa[i].ID
	}
	return common, common != ""
}

// Inherited returns the grants on the projects above id as they hold on id, nearest first, then
// by team.
func (t *Tree) Inherited(grants []Grant, id string) []Grant {
	path, ok := t.Path(id)
	if !ok {
		return nil
	}
	distance := map[string]int{}
	for i := len(path) - 2; i >= 0; i-- {
		distance[path[i].ID] = len(path) - 2 - i
	}
	var out []Grant
	for _, g := range grants {
		if _, above := distance[g.Project]; above {
			out = append(out, Grant{Project: g.Project, Team: g.Team, Role: g.Role.Below()})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if di, dj := distance[out[i].Project], distance[out[j].Project]; di != dj {
			return di < dj
		}
		return out[i].Team < out[j].Team
	})
	return out
}

// EffectiveRole is a person's roles on a project.
type EffectiveRole struct {
	// Role is the strongest role they hold there.
	Role Role
	// Direct is the strongest role their teams hold on the project itself; zero when none does.
	Direct Role
	// InheritedFrom is, when Role is stronger than Direct, the nearest project above whose
	// grant gives it.
	InheritedFrom string
}

// EffectiveRoles maps each project to each person holding a role on it.
type EffectiveRoles map[string]map[string]EffectiveRole

// Get returns who's effective role on project.
func (e EffectiveRoles) Get(who, project string) (EffectiveRole, bool) {
	r, ok := e[project][who]
	return r, ok
}

// Covers reports whether who holds at least need on project.
func (e EffectiveRoles) Covers(who, project string, need Role) bool {
	r, ok := e.Get(who, project)
	return ok && r.Role.Covers(need)
}

// Held returns who's effective role on each project they hold a role on.
func (e EffectiveRoles) Held(who string) map[string]EffectiveRole {
	out := map[string]EffectiveRole{}
	for p, people := range e {
		if r, ok := people[who]; ok {
			out[p] = r
		}
	}
	return out
}

type passed struct {
	role Role
	from string
}

// EffectiveRoles says who holds which role where: members hold their teams' grants, below as
// Role.Below says. Projects whose parents do not reach the root hold no roles.
func (t *Tree) EffectiveRoles(grants []Grant, members []Membership) EffectiveRoles {
	people := map[string][]string{}
	for _, m := range members {
		people[m.Team] = append(people[m.Team], m.Person)
	}
	direct := map[string]map[string]Role{}
	for _, g := range grants {
		for _, who := range people[g.Team] {
			if direct[g.Project] == nil {
				direct[g.Project] = map[string]Role{}
			}
			if g.Role > direct[g.Project][who] {
				direct[g.Project][who] = g.Role
			}
		}
	}
	out := EffectiveRoles{}
	type frame struct {
		project string
		above   map[string]passed
	}
	var stack []frame
	for _, root := range t.children[""] {
		stack = append(stack, frame{root, map[string]passed{}})
	}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		roles := map[string]EffectiveRole{}
		for who, a := range f.above {
			roles[who] = EffectiveRole{Role: a.role, InheritedFrom: a.from}
		}
		above := make(map[string]passed, len(f.above))
		for who, a := range f.above {
			above[who] = a
		}
		for who, r := range direct[f.project] {
			e, held := roles[who]
			if !held || r >= e.Role {
				e.Role, e.InheritedFrom = r, ""
			}
			e.Direct = r
			roles[who] = e
			if a, ok := above[who]; !ok || a.role <= r.Below() {
				above[who] = passed{r.Below(), f.project}
			}
		}
		for _, c := range t.children[f.project] {
			stack = append(stack, frame{c, above})
		}
		if len(roles) > 0 {
			out[f.project] = roles
		}
	}
	return out
}
