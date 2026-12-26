package moirai

import (
	"context"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/informers"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/kubernetes/pkg/controller/moirai"
	"k8s.io/kubernetes/pkg/moirai/identity"
)

// eventually polls check until it returns nil.
func eventually(t *testing.T, what string, check func() error) {
	t.Helper()
	var last error
	if err := wait.PollUntilContextTimeout(context.Background(), 100*time.Millisecond, 20*time.Second, true, func(context.Context) (bool, error) {
		last = check()
		return last == nil, nil
	}); err != nil {
		t.Fatalf("%s: %v", what, last)
	}
}

// TestControllers seeds the directory without the admission plugin, so that it can hold the
// cycle and the orphan that concurrent writes leave, and checks what the controllers write.
func TestControllers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := start(t)
	admin, err := clientset.NewForConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	m := admin.MoiraiV1alpha1()
	editors := moiraiv1alpha1.ProjectMember{Team: "vision", Role: moiraiv1alpha1.ProjectRoleEditor}
	for _, p := range []*moiraiv1alpha1.Project{
		project("lab", "", moiraiv1alpha1.ProjectMember{Team: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin}),
		project("cv", "lab", editors),
		project("old", "lab"),
		project("under-old", "old"),
		project("a", "b"),
		project("b", "a"),
	} {
		if p.Name == "old" {
			p.Spec.Retired = true
		}
		must(m.Projects().Create(ctx, p, metav1.CreateOptions{}))
	}
	for _, p := range []*moiraiv1alpha1.Person{person("u-alice", "alice", 1), person("u-bob", "bob", 2)} {
		must(m.Persons().Create(ctx, p, metav1.CreateOptions{}))
		must(m.Teams().Create(ctx, &moiraiv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: p.Name}, Spec: moiraiv1alpha1.TeamSpec{DisplayName: p.Spec.Login, Person: p.Name}}, metav1.CreateOptions{}))
	}
	must(m.Teams().Create(ctx, &moiraiv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "vision"},
		Spec: moiraiv1alpha1.TeamSpec{DisplayName: "Vision", GitHub: &moiraiv1alpha1.GitHubTeam{ID: 7, Slug: "vision"},
			Members: []moiraiv1alpha1.TeamMember{{Person: "u-bob", Role: moiraiv1alpha1.TeamRoleMember}}},
	}, metav1.CreateOptions{}))
	must(m.CreditPolicies().Create(ctx, &moiraiv1alpha1.CreditPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: moiraiv1alpha1.CreditPolicyName},
		Spec: moiraiv1alpha1.CreditPolicySpec{Reason: "test", Enforcement: moiraiv1alpha1.EnforcementShadow, Classes: []moiraiv1alpha1.ServiceClass{
			{Name: "standard", Guarantee: moiraiv1alpha1.GuaranteeExclusive, Default: true},
			{Name: "spot", Guarantee: moiraiv1alpha1.GuaranteePreemptible},
		}},
	}, metav1.CreateOptions{}))

	factory := informers.NewSharedInformerFactory(admin, 0)
	directory := factory.Moirai().V1alpha1()
	projects := moirai.NewProjectController(clientAs(t, base, identity.ProjectController), directory)
	people := moirai.NewPersonController(clientAs(t, base, identity.PersonController), directory)
	classes := moirai.NewClassController(clientAs(t, base, identity.ClassController), directory, factory.Scheduling().V1().PriorityClasses())
	factory.Start(ctx.Done())
	go projects.Run(ctx)
	go people.Run(ctx)
	go classes.Run(ctx)

	eventually(t, "roles on cv", func() error {
		p, err := m.Projects().Get(ctx, "cv", metav1.GetOptions{})
		if err != nil {
			return err
		}
		want := []moiraiv1alpha1.EffectiveRole{
			{Person: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin, InheritedFrom: "lab"},
			{Person: "u-bob", Role: moiraiv1alpha1.ProjectRoleEditor, Direct: moiraiv1alpha1.ProjectRoleEditor},
		}
		if !apiequality.Semantic.DeepEqual(p.Status.Roles, want) {
			return fmt.Errorf("roles %+v, want %+v", p.Status.Roles, want)
		}
		return nil
	})
	for project, reason := range map[string]string{"cv": "Attached", "under-old": "ParentRetired", "a": "Detached", "b": "Detached"} {
		eventually(t, "Attached on "+project, func() error {
			p, err := m.Projects().Get(ctx, project, metav1.GetOptions{})
			if err != nil {
				return err
			}
			c := apimeta.FindStatusCondition(p.Status.Conditions, moirai.ConditionAttached)
			if c == nil || c.Reason != reason || (c.Status == metav1.ConditionTrue) != (reason == "Attached") {
				return fmt.Errorf("condition %+v, want reason %s", c, reason)
			}
			return nil
		})
	}

	eventually(t, "bob's namespace", func() error {
		ns, err := admin.CoreV1().Namespaces().Get(ctx, "project-bob", metav1.GetOptions{})
		if err != nil {
			return err
		}
		if len(ns.OwnerReferences) != 1 || ns.OwnerReferences[0].Name != "u-bob" || ns.Labels["pod-security.kubernetes.io/enforce"] != "baseline" {
			return fmt.Errorf("namespace %+v", ns.ObjectMeta)
		}
		rb, err := admin.RbacV1().RoleBindings("project-bob").Get(ctx, "edit", metav1.GetOptions{})
		if err != nil {
			return err
		}
		if rb.RoleRef.Name != "edit" || len(rb.Subjects) != 1 || rb.Subjects[0].Name != "default" || rb.Subjects[0].Namespace != "project-bob" {
			return fmt.Errorf("role binding %+v", rb)
		}
		sa, err := admin.CoreV1().ServiceAccounts("project-bob").Get(ctx, "default", metav1.GetOptions{})
		if err != nil {
			return err
		}
		if sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken {
			return fmt.Errorf("service account mounts its token")
		}
		lr, err := admin.CoreV1().LimitRanges("project-bob").Get(ctx, "moirai-defaults", metav1.GetOptions{})
		if err != nil {
			return err
		}
		if d := lr.Spec.Limits[0].DefaultRequest[corev1.ResourceCPU]; d.String() != "1" {
			return fmt.Errorf("default CPU request %s", d.String())
		}
		return nil
	})

	eventually(t, "the classes' PriorityClasses", func() error {
		for name, want := range map[string]corev1.PreemptionPolicy{"moirai-standard": corev1.PreemptLowerPriority, "moirai-spot": corev1.PreemptNever} {
			pc, err := admin.SchedulingV1().PriorityClasses().Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			if pc.PreemptionPolicy == nil || *pc.PreemptionPolicy != want {
				return fmt.Errorf("%s preempts %v, want %v", name, pc.PreemptionPolicy, want)
			}
		}
		return nil
	})
	c, err := m.CreditPolicies().Get(ctx, moiraiv1alpha1.CreditPolicyName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c.Spec.Classes = c.Spec.Classes[:1]
	must(m.CreditPolicies().Update(ctx, c, metav1.UpdateOptions{}))
	eventually(t, "spot's PriorityClass deleted", func() error {
		_, err := admin.SchedulingV1().PriorityClasses().Get(ctx, "moirai-spot", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("still there: %v", err)
	})
}
