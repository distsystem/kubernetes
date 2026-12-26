// Package moirai enforces who writes which field of Moirai's objects, and the rules that span
// them: one root, live parents, no cycles, unique GitHub identities.
//
// People write as the default service account of their own namespace, which names the Person
// whose spec.home it is; their roles come from tenancy over the projects and teams in the
// informers. Rules that read the informers race with concurrent writes; kube-controller-manager
// reports the cycles and orphans such races leave.
package moirai

import (
	"context"
	"fmt"
	"io"
	"time"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/admission"
	genericadmissioninitializer "k8s.io/apiserver/pkg/admission/initializer"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	"k8s.io/client-go/informers"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	api "k8s.io/kubernetes/pkg/apis/core"
	"k8s.io/kubernetes/pkg/apis/moirai"
	"k8s.io/kubernetes/pkg/apis/scheduling"
	"k8s.io/kubernetes/pkg/moirai/directory"
	"k8s.io/kubernetes/pkg/moirai/identity"
	"k8s.io/kubernetes/pkg/moirai/tenancy"
)

// PluginName names the plugin in --enable-admission-plugins.
const PluginName = "Moirai"

// Register registers the plugin.
func Register(plugins *admission.Plugins) {
	plugins.Register(PluginName, func(io.Reader) (admission.Interface, error) {
		return &Plugin{Handler: admission.NewHandler(admission.Create, admission.Update, admission.Delete), now: time.Now}, nil
	})
}

// Plugin is the Moirai admission plugin.
type Plugin struct {
	*admission.Handler
	now      func() time.Time
	dir      *directory.Directory
	policies moirailisters.CreditPolicyLister
	authz    authorizer.Authorizer
}

var (
	_ admission.MutationInterface                                  = &Plugin{}
	_ admission.ValidationInterface                                = &Plugin{}
	_ genericadmissioninitializer.WantsExternalKubeInformerFactory = &Plugin{}
	_ genericadmissioninitializer.WantsAuthorizer                  = &Plugin{}
)

func (p *Plugin) SetExternalKubeInformerFactory(f informers.SharedInformerFactory) {
	m := f.Moirai().V1alpha1()
	p.dir = directory.New(m.Projects(), m.Persons(), m.Teams())
	policies := m.CreditPolicies()
	p.policies = policies.Lister()
	p.SetReadyFunc(func() bool { return p.dir.HasSynced() && policies.Informer().HasSynced() })
}

func (p *Plugin) SetAuthorizer(a authorizer.Authorizer) {
	p.authz = a
}

func (p *Plugin) ValidateInitialization() error {
	if p.dir == nil || p.authz == nil {
		return fmt.Errorf("%s: missing informers or authorizer", PluginName)
	}
	return nil
}

func moiraiRequest(a admission.Attributes) bool {
	return a.GetResource().Group == moirai.GroupName
}

// ours reports whether the plugin has a rule on a, so that other writes skip the directory.
func ours(a admission.Attributes) bool {
	switch a.GetResource().GroupResource() {
	case api.Resource("pods"), scheduling.Resource("podgroups"), api.Resource("secrets"):
		return true
	case api.Resource("serviceaccounts"):
		return a.GetSubresource() == "token"
	}
	return moiraiRequest(a)
}

// Admit fills in the pods and PodGroups of people's namespaces, and records who changed a limit
// or the credit policy, and when.
func (p *Plugin) Admit(ctx context.Context, a admission.Attributes, o admission.ObjectInterfaces) error {
	if !ours(a) {
		return nil
	}
	d, err := p.dir.Snapshot()
	if err != nil {
		return apierrors.NewInternalError(err)
	}
	switch a.GetResource().GroupResource() {
	case api.Resource("pods"):
		return p.admitPod(a, d)
	case scheduling.Resource("podgroups"):
		return p.admitGroup(a, d)
	}
	if !moiraiRequest(a) || a.GetSubresource() != "" || a.GetOperation() == admission.Delete {
		return nil
	}
	by := actor(d, a.GetUserInfo().GetName())
	now := metav1.NewTime(p.now())
	switch obj := a.GetObject().(type) {
	case *moirai.Project:
		l := obj.Spec.Limit
		if l == nil {
			return nil
		}
		if old, ok := a.GetOldObject().(*moirai.Project); ok && old.Spec.Limit != nil &&
			apiequality.Semantic.DeepEqual(old.Spec.Limit.Micros, l.Micros) && old.Spec.Limit.Reason == l.Reason {
			l.SetBy, l.SetAt = old.Spec.Limit.SetBy, old.Spec.Limit.SetAt
			return nil
		}
		l.SetBy, l.SetAt = by, &now
	case *moirai.CreditPolicy:
		if old, ok := a.GetOldObject().(*moirai.CreditPolicy); ok {
			changed := obj.Spec.DeepCopy()
			changed.SetBy, changed.SetAt = old.Spec.SetBy, old.Spec.SetAt
			if apiequality.Semantic.DeepEqual(*changed, old.Spec) {
				obj.Spec.SetBy, obj.Spec.SetAt = old.Spec.SetBy, old.Spec.SetAt
				return nil
			}
		}
		obj.Spec.SetBy, obj.Spec.SetAt = by, &now
	}
	return nil
}

// Validate enforces who writes Moirai's objects and the rules across them, and the rules on the
// pods, PodGroups, Secrets and tokens of people's namespaces.
func (p *Plugin) Validate(ctx context.Context, a admission.Attributes, o admission.ObjectInterfaces) error {
	if !ours(a) {
		return nil
	}
	d, err := p.dir.Snapshot()
	if err != nil {
		return apierrors.NewInternalError(err)
	}
	switch a.GetResource().GroupResource() {
	case api.Resource("pods"):
		return p.validatePod(ctx, a, d)
	case scheduling.Resource("podgroups"):
		return p.validateGroup(ctx, a, d)
	case api.Resource("secrets"):
		return p.validateSecret(ctx, a, d)
	case api.Resource("serviceaccounts"):
		return p.validateToken(ctx, a, d)
	}
	user := a.GetUserInfo().GetName()
	var refusal string
	switch a.GetResource().Resource {
	case "projects":
		if a.GetSubresource() == "status" {
			refusal = p.projectStatus(a, user)
		} else {
			refusal = p.project(a, d, user)
		}
	case "people":
		refusal = p.person(a, d, user)
	case "teams":
		refusal = p.team(a, user)
	case "creditpolicies":
		refusal = p.creditPolicy(a, d, user)
	}
	if refusal != "" {
		return admission.NewForbidden(a, fmt.Errorf("%s", refusal))
	}
	return nil
}

func (p *Plugin) project(a admission.Attributes, d *directory.Snapshot, user string) string {
	if a.GetOperation() == admission.Delete {
		return "a project is never deleted: set spec.retired to retire it"
	}
	pr := a.GetObject().(*moirai.Project)
	if a.GetOperation() == admission.Create {
		if pr.Spec.Retired {
			return "a project is created live"
		}
		if pr.Spec.Parent == "" {
			if user != identity.Moiraid {
				return "only moiraid creates the root project"
			}
			if d.Root != "" {
				return fmt.Sprintf("the root project is %s", d.Root)
			}
			return ""
		}
		if r := liveParent(d, pr.Spec.Parent); r != "" {
			return r
		}
		// moiraid makes a person's own project under the root at their first sign-in.
		if user == identity.Moiraid && pr.Spec.Parent == d.Root {
			return ""
		}
		return needAdmin(d, user, pr.Spec.Parent, "creating a project under it")
	}
	old := a.GetOldObject().(*moirai.Project)
	if old.Spec.Retired {
		return "a retired project does not change"
	}
	if pr.Spec.DisplayName != old.Spec.DisplayName || !apiequality.Semantic.DeepEqual(pr.Spec.Members, old.Spec.Members) {
		// moiraid makes the configured admins admins of the root at their sign-in.
		rootAdmins := user == identity.Moiraid && pr.Name == d.Root && pr.Spec.DisplayName == old.Spec.DisplayName
		if !rootAdmins {
			if r := needAdmin(d, user, pr.Name, "changing its members or name"); r != "" {
				return r
			}
		}
	}
	if pr.Spec.Parent != old.Spec.Parent {
		if pr.Spec.Parent == "" || old.Spec.Parent == "" {
			return "the root project stays the root"
		}
		if r := liveParent(d, pr.Spec.Parent); r != "" {
			return r
		}
		if d.Tree.Below(pr.Spec.Parent, pr.Name) {
			return fmt.Sprintf("%s lies under %s: the move would make a cycle", pr.Spec.Parent, pr.Name)
		}
		common, ok := d.Tree.CommonAncestor(old.Spec.Parent, pr.Spec.Parent)
		if !ok {
			return fmt.Sprintf("%s and %s share no project above them", old.Spec.Parent, pr.Spec.Parent)
		}
		if r := needAdmin(d, user, common, "moving a project within it"); r != "" {
			return r
		}
	}
	if !limitsEqual(pr.Spec.Limit, old.Spec.Limit) {
		over := old.Spec.Parent
		if over == "" {
			over = pr.Name
		}
		if r := needAdmin(d, user, over, "setting the limit of "+pr.Name); r != "" {
			return r
		}
	}
	if pr.Spec.Retired {
		if old.Spec.Parent == "" {
			return "the root project is never retired"
		}
		if r := needAdmin(d, user, old.Spec.Parent, "retiring a project under it"); r != "" {
			return r
		}
		for _, c := range d.Projects {
			if c.Spec.Parent == pr.Name && !c.Spec.Retired {
				return fmt.Sprintf("%s has the live project %s under it", pr.Name, c.Name)
			}
		}
		for _, who := range d.People {
			if who.Spec.Home == pr.Name {
				return fmt.Sprintf("%s is the own project of %s, which goes only with them", pr.Name, who.Name)
			}
		}
	}
	return ""
}

func limitsEqual(a, b *moirai.ProjectLimit) bool {
	if a == nil || b == nil {
		return a == b
	}
	return apiequality.Semantic.DeepEqual(a.Micros, b.Micros) && a.Reason == b.Reason
}

func (p *Plugin) projectStatus(a admission.Attributes, user string) string {
	pr, old := a.GetObject().(*moirai.Project), a.GetOldObject().(*moirai.Project)
	billed := func(s moirai.ProjectStatus) moirai.ProjectStatus {
		return moirai.ProjectStatus{Spent: s.Spent, Rate: s.Rate, At: s.At, RunsOut: s.RunsOut}
	}
	if !apiequality.Semantic.DeepEqual(billed(pr.Status), billed(old.Status)) && user != identity.History {
		return "status.spent, rate, at and runsOut are written by moirai-history"
	}
	if (!apiequality.Semantic.DeepEqual(pr.Status.Roles, old.Status.Roles) ||
		!apiequality.Semantic.DeepEqual(pr.Status.Conditions, old.Status.Conditions)) && user != identity.ProjectController {
		return "status.roles and conditions are written by kube-controller-manager"
	}
	return ""
}

func (p *Plugin) person(a admission.Attributes, d *directory.Snapshot, user string) string {
	switch a.GetOperation() {
	case admission.Delete:
		if old, _ := a.GetOldObject().(*moirai.Person); user == identity.Moiraid && old != nil && old.Spec.Home == "" {
			return ""
		}
		return needAdmin(d, user, d.Root, "deleting a person")
	case admission.Create:
		if user != identity.Moiraid {
			return "people are created by moiraid"
		}
		return unique(d, a.GetObject().(*moirai.Person))
	}
	pr, old := a.GetObject().(*moirai.Person), a.GetOldObject().(*moirai.Person)
	mirrored := func(s moirai.PersonSpec) moirai.PersonSpec {
		return moirai.PersonSpec{GitHubID: s.GitHubID, Login: s.Login, Email: s.Email, DisplayName: s.DisplayName, Home: s.Home}
	}
	if !apiequality.Semantic.DeepEqual(mirrored(pr.Spec), mirrored(old.Spec)) && user != identity.Moiraid {
		return "spec.githubID, login, email, displayName and home are written by moiraid"
	}
	if pr.Spec.DefaultProject != old.Spec.DefaultProject || !apiequality.Semantic.DeepEqual(pr.Spec.InboxReadAt, old.Spec.InboxReadAt) {
		if d.Person(user) != pr.Name {
			return "spec.defaultProject and inboxReadAt are written by the person"
		}
		if dp := pr.Spec.DefaultProject; dp != "" {
			if _, ok := d.Projects[dp]; !ok {
				return fmt.Sprintf("project %s does not exist", dp)
			}
		}
	}
	return unique(d, pr)
}

func (p *Plugin) team(a admission.Attributes, user string) string {
	if user == identity.Moiraid || a.GetOperation() == admission.Delete && user == identity.GarbageCollector {
		return ""
	}
	return "teams are mirrored from GitHub by moiraid"
}

func (p *Plugin) creditPolicy(a admission.Attributes, d *directory.Snapshot, user string) string {
	switch a.GetOperation() {
	case admission.Delete:
		return "the credit policy is never deleted"
	case admission.Create:
		if user == identity.Moiraid {
			return ""
		}
	}
	return needAdmin(d, user, d.Root, "changing the credit policy")
}

// actor names who made a change: their Person, else their user name.
func actor(d *directory.Snapshot, user string) string {
	if who := d.Person(user); who != "" {
		return who
	}
	return user
}

// needAdmin refuses doing unless user is an admin of project.
func needAdmin(d *directory.Snapshot, user, project, doing string) string {
	if d.Covers(user, project, tenancy.Admin) {
		return ""
	}
	return fmt.Sprintf("%s takes admin on %s", doing, project)
}

func liveParent(d *directory.Snapshot, parent string) string {
	pr, ok := d.Projects[parent]
	switch {
	case !ok:
		return fmt.Sprintf("parent %s does not exist", parent)
	case pr.Spec.Retired:
		return fmt.Sprintf("parent %s is retired", parent)
	}
	return ""
}

func unique(d *directory.Snapshot, pr *moirai.Person) string {
	for _, other := range d.People {
		if other.Name == pr.Name {
			continue
		}
		if other.Spec.GitHubID == pr.Spec.GitHubID {
			return fmt.Sprintf("GitHub user %d is %s", pr.Spec.GitHubID, other.Name)
		}
		if pr.Spec.Login != "" && other.Spec.Login == pr.Spec.Login {
			return fmt.Sprintf("GitHub login %s is %s's", pr.Spec.Login, other.Name)
		}
	}
	return ""
}
