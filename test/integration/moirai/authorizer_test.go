package moirai

import (
	"context"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/kubernetes/pkg/moirai/identity"
)

func TestAuthorizer(t *testing.T) {
	ctx := context.Background()
	base := start(t, withAdmission, "--authorization-mode=Node,Moirai,RBAC")
	asMoiraid, asAlice := as(t, base, moiraid), as(t, base, alice)
	write := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	created := func(_ any, err error) error { return err }
	// The directory: alice admins the root; bob is in the team vision, an editor of cv and of the
	// retired old.
	expect(t, "", func(dry []string) error {
		return created(asMoiraid.Projects().Create(ctx, project("lab", ""), metav1.CreateOptions{DryRun: dry}))
	})
	for _, p := range []*moiraiv1alpha1.Person{person("u-alice", "alice", 1), person("u-bob", "bob", 2)} {
		write(created(asMoiraid.Persons().Create(ctx, p, metav1.CreateOptions{})))
		write(created(asMoiraid.Teams().Create(ctx, &moiraiv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: p.Name}, Spec: moiraiv1alpha1.TeamSpec{DisplayName: p.Spec.Login, Person: p.Name}}, metav1.CreateOptions{})))
		expect(t, "", func(dry []string) error {
			return created(asMoiraid.Projects().Create(ctx, project(p.Spec.Home, "lab"), metav1.CreateOptions{DryRun: dry}))
		})
	}
	carol := person("u-carol", "carol", 3)
	carol.Spec.Home = ""
	write(created(asMoiraid.Persons().Create(ctx, carol, metav1.CreateOptions{})))
	write(created(asMoiraid.Teams().Create(ctx, &moiraiv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "vision"},
		Spec: moiraiv1alpha1.TeamSpec{DisplayName: "Vision", GitHub: &moiraiv1alpha1.GitHubTeam{ID: 7, Slug: "vision"},
			Members: []moiraiv1alpha1.TeamMember{{Person: "u-bob", Role: moiraiv1alpha1.TeamRoleMember}}},
	}, metav1.CreateOptions{})))
	root, err := asMoiraid.Projects().Get(ctx, "lab", metav1.GetOptions{})
	write(err)
	root.Spec.Members = []moiraiv1alpha1.ProjectMember{{Team: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin}}
	write(created(asMoiraid.Projects().Update(ctx, root, metav1.UpdateOptions{})))
	editors := []moiraiv1alpha1.ProjectMember{{Team: "vision", Role: moiraiv1alpha1.ProjectRoleEditor}}
	for _, name := range []string{"cv", "old"} {
		expect(t, "", func(dry []string) error {
			return created(asAlice.Projects().Create(ctx, project(name, "lab", editors...), metav1.CreateOptions{DryRun: dry}))
		})
	}
	expect(t, "", func(dry []string) error {
		p, err := asAlice.Projects().Get(ctx, "old", metav1.GetOptions{})
		if err != nil {
			return err
		}
		p.Spec.Retired = true
		return created(asAlice.Projects().Update(ctx, p, metav1.UpdateOptions{DryRun: dry}))
	})

	admin, err := clientset.NewForConfig(base)
	write(err)
	type access struct {
		user, verb, group, resource, subresource, namespace, name string
		want                                                      bool
	}
	const m = moiraiv1alpha1.GroupName
	for _, c := range []access{
		{bob, "use", m, "projects", "", "", "cv", true},
		{alice, "use", m, "projects", "", "", "cv", true},
		{bob, "use", m, "projects", "", "", "lab", false},
		{bob, "use", m, "projects", "", "", "old", false},
		{bob, "get", m, "projects", "", "", "cv", true},
		{bob, "get", m, "projects", "", "", "lab", false},
		{bob, "list", m, "projects", "", "", "", false},
		{identity.History, "list", m, "projects", "", "", "", true},
		{identity.Scheduler, "watch", m, "creditpolicies", "", "", "", true},
		{bob, "get", m, "creditpolicies", "", "", moiraiv1alpha1.CreditPolicyName, true},
		{"system:serviceaccount:elsewhere:default", "get", m, "creditpolicies", "", "", moiraiv1alpha1.CreditPolicyName, false},
		{bob, "get", m, "people", "", "", "u-bob", true},
		{bob, "update", m, "people", "", "", "u-bob", true},
		{bob, "get", m, "people", "", "", "u-alice", false},
		{bob, "delete", m, "people", "", "", "u-alice", false},
		{alice, "delete", m, "people", "", "", "u-bob", true},
		{moiraid, "delete", m, "people", "", "", "u-carol", true},
		{moiraid, "delete", m, "people", "", "", "u-bob", false},
		{alice, "create", m, "projects", "", "", "", true},
		{bob, "create", m, "projects", "", "", "", false},
		{identity.History, "update", m, "projects", "status", "", "cv", true},
		{identity.History, "update", m, "projects", "", "", "cv", false},
		{identity.ProjectController, "patch", m, "projects", "status", "", "cv", true},
		{alice, "update", m, "creditpolicies", "", "", moiraiv1alpha1.CreditPolicyName, true},
		{bob, "update", m, "creditpolicies", "", "", moiraiv1alpha1.CreditPolicyName, false},
		{moiraid, "create", m, "teams", "", "", "", true},
		{alice, "create", m, "teams", "", "", "", false},
		{alice, "create", "events.k8s.io", "events", "", "project-bob", "", true},
		{bob, "create", "events.k8s.io", "events", "", "project-alice", "", false},
		{moiraid, "create", "", "secrets", "", "project-bob", "", true},
		{moiraid, "get", "", "secrets", "", "project-bob", "", false},
		{moiraid, "create", "", "secrets", "", "kube-system", "", false},
		{moiraid, "create", "", "serviceaccounts", "token", "project-bob", "default", true},
	} {
		var got bool
		err := wait.PollUntilContextTimeout(ctx, 50*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
			r, err := admin.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
				User: c.user,
				ResourceAttributes: &authorizationv1.ResourceAttributes{
					Verb: c.verb, Group: c.group, Resource: c.resource, Subresource: c.subresource, Namespace: c.namespace, Name: c.name,
				},
			}}, metav1.CreateOptions{})
			if err != nil {
				return false, err
			}
			got = r.Status.Allowed
			return got == c.want, nil
		})
		if err != nil {
			t.Errorf("%s %s %s/%s in %q named %q: allowed %v, want %v", c.user, c.verb, c.resource, c.subresource, c.namespace, c.name, got, c.want)
		}
	}
}
