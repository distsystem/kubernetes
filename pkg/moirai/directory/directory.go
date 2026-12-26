// Package directory keeps a snapshot of Moirai's directory from the informers: the project
// tree, who holds which role where, and whose namespace is whose. The snapshot is rebuilt on the
// first read after any project, person or team changes.
package directory

import (
	"sync"
	"sync/atomic"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apiserver/pkg/authentication/serviceaccount"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/kubernetes/pkg/moirai/tenancy"
)

// Directory serves snapshots of the directory.
type Directory struct {
	projects moirailisters.ProjectLister
	people   moirailisters.PersonLister
	teams    moirailisters.TeamLister
	synced   []cache.InformerSynced

	changes atomic.Uint64
	mu      sync.Mutex
	built   uint64
	current *Snapshot
}

// New returns a Directory over the informers, which the caller starts.
func New(projects moiraiinformers.ProjectInformer, people moiraiinformers.PersonInformer, teams moiraiinformers.TeamInformer) *Directory {
	d := &Directory{projects: projects.Lister(), people: people.Lister(), teams: teams.Lister()}
	changed := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { d.changes.Add(1) },
		UpdateFunc: func(any, any) { d.changes.Add(1) },
		DeleteFunc: func(any) { d.changes.Add(1) },
	}
	for _, i := range []cache.SharedIndexInformer{projects.Informer(), people.Informer(), teams.Informer()} {
		// AddEventHandler fails only on a stopped informer, and these start later.
		_, _ = i.AddEventHandler(changed)
		d.synced = append(d.synced, i.HasSynced)
	}
	d.changes.Add(1)
	return d
}

// Invalidating returns key, which first marks the snapshot stale, for queueing work on changes of
// the directory's informers. An informer stores a change before it notifies its handlers, but
// notifies the snapshot's handler and a controller's in no set order, so work queued without it
// can read the snapshot from before the change and never see the change.
func (d *Directory) Invalidating(key func(obj any) string) func(obj any) string {
	return func(obj any) string {
		d.changes.Add(1)
		return key(obj)
	}
}

// HasSynced reports whether the informers have synced.
func (d *Directory) HasSynced() bool {
	for _, s := range d.synced {
		if !s() {
			return false
		}
	}
	return true
}

// Snapshot returns the directory as the informers see it.
func (d *Directory) Snapshot() (*Snapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if seen := d.changes.Load(); seen != d.built {
		s, err := d.build()
		if err != nil {
			return nil, err
		}
		d.current, d.built = s, seen
	}
	return d.current, nil
}

// Snapshot is the directory at one moment. It is shared: callers do not modify it.
type Snapshot struct {
	Projects map[string]*moiraiv1alpha1.Project
	People   map[string]*moiraiv1alpha1.Person
	// Root is the project without a parent; empty before moiraid makes it.
	Root  string
	Tree  *tenancy.Tree
	Roles tenancy.EffectiveRoles
	// owners maps a personal namespace to its Person.
	owners map[string]string
}

func (d *Directory) build() (*Snapshot, error) {
	projects, err := d.projects.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	people, err := d.people.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	teams, err := d.teams.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	s := &Snapshot{Projects: map[string]*moiraiv1alpha1.Project{}, People: map[string]*moiraiv1alpha1.Person{}, owners: map[string]string{}}
	var nodes []tenancy.Project
	var grants []tenancy.Grant
	for _, p := range projects {
		s.Projects[p.Name] = p
		nodes = append(nodes, tenancy.Project{ID: p.Name, Parent: p.Spec.Parent})
		if p.Spec.Parent == "" {
			s.Root = p.Name
		}
		for _, m := range p.Spec.Members {
			if r, err := tenancy.ParseRole(string(m.Role)); err == nil {
				grants = append(grants, tenancy.Grant{Project: p.Name, Team: m.Team, Role: r})
			}
		}
	}
	for _, p := range people {
		s.People[p.Name] = p
		if p.Spec.Home != "" {
			s.owners[p.Spec.Home] = p.Name
		}
	}
	var members []tenancy.Membership
	for _, t := range teams {
		if t.Spec.Person != "" {
			members = append(members, tenancy.Membership{Team: t.Name, Person: t.Spec.Person, Role: tenancy.Member})
		}
		for _, m := range t.Spec.Members {
			if r, err := tenancy.ParseTeamRole(string(m.Role)); err == nil {
				members = append(members, tenancy.Membership{Team: t.Name, Person: m.Person, Role: r})
			}
		}
	}
	s.Tree = tenancy.NewTree(nodes)
	s.Roles = s.Tree.EffectiveRoles(grants, members)
	return s, nil
}

// Owner returns the Person whose own namespace namespace is.
func (s *Snapshot) Owner(namespace string) string {
	return s.owners[namespace]
}

// Person returns the Person user acts as: people act as the default service account of their
// own namespace.
func (s *Snapshot) Person(user string) string {
	ns, name, err := serviceaccount.SplitUsername(user)
	if err != nil || name != "default" {
		return ""
	}
	return s.owners[ns]
}

// Covers reports whether user acts as a Person holding at least need on project.
func (s *Snapshot) Covers(user, project string, need tenancy.Role) bool {
	who := s.Person(user)
	return who != "" && s.Roles.Covers(who, project, need)
}

// AdminAnywhere reports whether user acts as a Person holding admin on some project.
func (s *Snapshot) AdminAnywhere(user string) bool {
	who := s.Person(user)
	if who == "" {
		return false
	}
	for _, r := range s.Roles.Held(who) {
		if r.Role == tenancy.Admin {
			return true
		}
	}
	return false
}
