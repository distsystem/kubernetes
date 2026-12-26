package moirai

import (
	"context"
	"strings"
	"testing"
	"time"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	clientset "k8s.io/client-go/kubernetes"
	typed "k8s.io/client-go/kubernetes/typed/moirai/v1alpha1"
	"k8s.io/client-go/rest"
	kubeapiservertesting "k8s.io/kubernetes/cmd/kube-apiserver/app/testing"
	"k8s.io/kubernetes/test/integration/framework"
	"k8s.io/utils/ptr"
)

const (
	moiraid    = "system:serviceaccount:moirai-system:moiraid"
	history    = "system:serviceaccount:moirai-system:moirai-history"
	controller = "system:serviceaccount:kube-system:moirai-project-controller"
	alice      = "system:serviceaccount:project-alice:default"
	bob        = "system:serviceaccount:project-bob:default"
)

// withAdmission enables the Moirai admission plugin.
const withAdmission = "--enable-admission-plugins=Moirai"

func start(t *testing.T, args ...string) *rest.Config {
	s := kubeapiservertesting.StartTestServerOrDie(t, nil, append([]string{
		"--runtime-config=moirai.dist.systems/v1alpha1=true",
		"--disable-admission-plugins=ServiceAccount",
	}, args...), framework.SharedEtcd())
	t.Cleanup(s.TearDownFn)
	return s.ClientConfig
}

// clientAs returns a client acting as user. system:masters lets RBAC allow every request, so what
// refuses one is the Moirai admission plugin.
func clientAs(t *testing.T, base *rest.Config, user string) clientset.Interface {
	c := rest.CopyConfig(base)
	c.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: []string{"system:masters", "system:authenticated"}}
	cs, err := clientset.NewForConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func as(t *testing.T, base *rest.Config, user string) typed.MoiraiV1alpha1Interface {
	return clientAs(t, base, user).MoiraiV1alpha1()
}

func project(name, parent string, members ...moiraiv1alpha1.ProjectMember) *moiraiv1alpha1.Project {
	return &moiraiv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       moiraiv1alpha1.ProjectSpec{DisplayName: name, Parent: parent, Members: members},
	}
}

func person(name, login string, github int64) *moiraiv1alpha1.Person {
	return &moiraiv1alpha1.Person{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       moiraiv1alpha1.PersonSpec{GitHubID: github, Login: login, Email: login + "@example.com", DisplayName: login, Home: "project-" + login},
	}
}

// expect runs op once its dry run gets what want says: a refusal containing want, or success
// when want is empty. The plugin reads informers, which see earlier writes a moment later.
func expect(t *testing.T, want string, op func(dryRun []string) error) {
	t.Helper()
	matches := func(err error) bool {
		if want == "" {
			return err == nil
		}
		return err != nil && strings.Contains(err.Error(), want)
	}
	var err error
	if pollErr := wait.PollUntilContextTimeout(context.Background(), 50*time.Millisecond, 10*time.Second, true, func(context.Context) (bool, error) {
		err = op([]string{metav1.DryRunAll})
		return matches(err), nil
	}); pollErr != nil {
		t.Fatalf("got %v, want %q", err, want)
	}
	if err = op(nil); !matches(err) {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestWritersAndRules(t *testing.T) {
	ctx := context.Background()
	base := start(t, withAdmission)
	asMoiraid, asHistory, asController := as(t, base, moiraid), as(t, base, history), as(t, base, controller)
	asAlice, asBob := as(t, base, alice), as(t, base, bob)
	create := func(c typed.MoiraiV1alpha1Interface, p *moiraiv1alpha1.Project) func([]string) error {
		return func(dry []string) error {
			_, err := c.Projects().Create(ctx, p, metav1.CreateOptions{DryRun: dry})
			return err
		}
	}
	update := func(c typed.MoiraiV1alpha1Interface, name string, change func(*moiraiv1alpha1.Project)) func([]string) error {
		return func(dry []string) error {
			p, err := c.Projects().Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			change(p)
			_, err = c.Projects().Update(ctx, p, metav1.UpdateOptions{DryRun: dry})
			return err
		}
	}
	updateStatus := func(c typed.MoiraiV1alpha1Interface, name string, change func(*moiraiv1alpha1.ProjectStatus)) func([]string) error {
		return func(dry []string) error {
			p, err := c.Projects().Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			change(&p.Status)
			_, err = c.Projects().UpdateStatus(ctx, p, metav1.UpdateOptions{DryRun: dry})
			return err
		}
	}
	setPerson := func(c typed.MoiraiV1alpha1Interface, name string, change func(*moiraiv1alpha1.PersonSpec)) func([]string) error {
		return func(dry []string) error {
			p, err := c.Persons().Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			change(&p.Spec)
			_, err = c.Persons().Update(ctx, p, metav1.UpdateOptions{DryRun: dry})
			return err
		}
	}
	createPerson := func(c typed.MoiraiV1alpha1Interface, p *moiraiv1alpha1.Person) func([]string) error {
		return func(dry []string) error {
			_, err := c.Persons().Create(ctx, p, metav1.CreateOptions{DryRun: dry})
			return err
		}
	}
	createTeam := func(c typed.MoiraiV1alpha1Interface, team *moiraiv1alpha1.Team) func([]string) error {
		return func(dry []string) error {
			_, err := c.Teams().Create(ctx, team, metav1.CreateOptions{DryRun: dry})
			return err
		}
	}

	// The root, people and their teams and own projects, as moiraid makes them at sign-in.
	expect(t, "only moiraid creates the root project", create(asAlice, project("lab", "")))
	expect(t, "", create(asMoiraid, project("lab", "")))
	expect(t, "the root project is lab", create(asMoiraid, project("other-root", "")))
	expect(t, "people are created by moiraid", createPerson(asAlice, person("u-alice", "alice", 1)))
	for _, p := range []*moiraiv1alpha1.Person{person("u-alice", "alice", 1), person("u-bob", "bob", 2)} {
		expect(t, "", createPerson(asMoiraid, p))
		team := &moiraiv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: p.Name}, Spec: moiraiv1alpha1.TeamSpec{DisplayName: p.Spec.Login, Person: p.Name}}
		expect(t, "teams are mirrored from GitHub by moiraid", createTeam(asAlice, team))
		expect(t, "", createTeam(asMoiraid, team))
		expect(t, "", create(asMoiraid, project(p.Spec.Home, "lab")))
	}
	expect(t, "GitHub login alice is u-alice's", createPerson(asMoiraid, person("u-carol", "alice", 3)))
	expect(t, "GitHub user 1 is u-alice", createPerson(asMoiraid, person("u-carol", "carol", 1)))
	expect(t, "", update(asMoiraid, "lab", func(p *moiraiv1alpha1.Project) {
		p.Spec.Members = []moiraiv1alpha1.ProjectMember{{Team: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin}}
	}))

	// Projects under the root are made by its admins.
	expect(t, "creating a project under it takes admin on lab", create(asBob, project("cv", "lab")))
	expect(t, "parent missing does not exist", create(asAlice, project("cv", "missing")))
	expect(t, "", create(asAlice, project("cv", "lab")))
	expect(t, "", create(asAlice, project("detect", "cv")))

	// A limit records who set it and when, whatever the client says.
	expect(t, "", update(asAlice, "cv", func(p *moiraiv1alpha1.Project) {
		p.Spec.Limit = &moiraiv1alpha1.ProjectLimit{Micros: ptr.To[int64](5_000_000), Reason: "pilot", SetBy: "someone else"}
	}))
	cv, err := asAlice.Projects().Get(ctx, "cv", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l := cv.Spec.Limit; l.SetBy != "u-alice" || l.SetAt == nil {
		t.Fatalf("limit recorded as set by %q at %v, want u-alice and a time", l.SetBy, l.SetAt)
	}
	expect(t, "setting the limit of cv takes admin on lab", update(asBob, "cv", func(p *moiraiv1alpha1.Project) { p.Spec.Limit.Micros = ptr.To[int64](9) }))

	// Each part of the status has its writer.
	expect(t, "written by moirai-history", updateStatus(asAlice, "cv", func(s *moiraiv1alpha1.ProjectStatus) { s.Spent = ptr.To[int64](1) }))
	expect(t, "", updateStatus(asHistory, "cv", func(s *moiraiv1alpha1.ProjectStatus) { s.Spent = ptr.To[int64](1) }))
	roles := []moiraiv1alpha1.EffectiveRole{{Person: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin, InheritedFrom: "lab"}}
	expect(t, "written by kube-controller-manager", updateStatus(asHistory, "cv", func(s *moiraiv1alpha1.ProjectStatus) { s.Roles = roles }))
	expect(t, "", updateStatus(asController, "cv", func(s *moiraiv1alpha1.ProjectStatus) { s.Roles = roles }))

	// The tree stays a tree.
	expect(t, "the move would make a cycle", update(asAlice, "cv", func(p *moiraiv1alpha1.Project) { p.Spec.Parent = "detect" }))
	expect(t, "the root project stays the root", update(asAlice, "lab", func(p *moiraiv1alpha1.Project) { p.Spec.Parent = "cv" }))

	// Retiring: not with live projects under it, not someone's own project, then frozen.
	expect(t, "cv has the live project detect under it", update(asAlice, "cv", func(p *moiraiv1alpha1.Project) { p.Spec.Retired = true }))
	expect(t, "project-bob is the own project of u-bob", update(asAlice, "project-bob", func(p *moiraiv1alpha1.Project) { p.Spec.Retired = true }))
	expect(t, "", update(asAlice, "detect", func(p *moiraiv1alpha1.Project) { p.Spec.Retired = true }))
	expect(t, "parent detect is retired", create(asAlice, project("boxes", "detect")))
	expect(t, "a retired project does not change", update(asAlice, "detect", func(p *moiraiv1alpha1.Project) { p.Spec.DisplayName = "again" }))
	expect(t, "a project is never deleted", func(dry []string) error {
		return asAlice.Projects().Delete(ctx, "detect", metav1.DeleteOptions{DryRun: dry})
	})

	// People: GitHub's fields are moiraid's, the rest the person's own.
	expect(t, "written by moiraid", setPerson(asAlice, "u-alice", func(s *moiraiv1alpha1.PersonSpec) { s.Login = "queen" }))
	expect(t, "", setPerson(asAlice, "u-alice", func(s *moiraiv1alpha1.PersonSpec) { s.DefaultProject = "cv" }))
	expect(t, "written by the person", setPerson(asBob, "u-alice", func(s *moiraiv1alpha1.PersonSpec) { s.DefaultProject = "lab" }))
	expect(t, "project nowhere does not exist", setPerson(asBob, "u-bob", func(s *moiraiv1alpha1.PersonSpec) { s.DefaultProject = "nowhere" }))
	expect(t, "deleting a person takes admin on lab", func(dry []string) error {
		return asMoiraid.Persons().Delete(ctx, "u-alice", metav1.DeleteOptions{DryRun: dry})
	})
	gone := person("u-dana", "dana", 4)
	gone.Spec.Home, gone.Spec.Email = "", ""
	expect(t, "", createPerson(asMoiraid, gone))
	expect(t, "", func(dry []string) error {
		return asMoiraid.Persons().Delete(ctx, "u-dana", metav1.DeleteOptions{DryRun: dry})
	})

	// The credit policy: made by moiraid, changed by the root's admins, who are recorded.
	policy := &moiraiv1alpha1.CreditPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: moiraiv1alpha1.CreditPolicyName},
		Spec:       moiraiv1alpha1.CreditPolicySpec{SignupCredit: 1_000_000_000, Reason: "default", Enforcement: moiraiv1alpha1.EnforcementEnforce},
	}
	createPolicy := func(c typed.MoiraiV1alpha1Interface) func([]string) error {
		return func(dry []string) error {
			_, err := c.CreditPolicies().Create(ctx, policy, metav1.CreateOptions{DryRun: dry})
			return err
		}
	}
	expect(t, "changing the credit policy takes admin on lab", createPolicy(asBob))
	expect(t, "", createPolicy(asMoiraid))
	expect(t, "", func(dry []string) error {
		c, err := asAlice.CreditPolicies().Get(ctx, moiraiv1alpha1.CreditPolicyName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		c.Spec.Models = []moiraiv1alpha1.ResourceModel{{Name: "cpu", MicrosPerUnitHour: ptr.To[int64](20_000)}}
		c.Spec.Reason = "cpu priced"
		_, err = asAlice.CreditPolicies().Update(ctx, c, metav1.UpdateOptions{DryRun: dry})
		return err
	})
	c, err := asAlice.CreditPolicies().Get(ctx, moiraiv1alpha1.CreditPolicyName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Spec.SetBy != "u-alice" {
		t.Fatalf("policy recorded as set by %q, want u-alice", c.Spec.SetBy)
	}
	expect(t, "the credit policy is never deleted", func(dry []string) error {
		return asAlice.CreditPolicies().Delete(ctx, moiraiv1alpha1.CreditPolicyName, metav1.DeleteOptions{DryRun: dry})
	})
}
