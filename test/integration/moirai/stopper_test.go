package moirai

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/kubernetes/pkg/controller/moirai"
	"k8s.io/kubernetes/pkg/moirai/identity"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
)

// TestStopperAndSessions seeds the directory without the admission plugin, so that pods can be
// made already bound to a node.
func TestStopperAndSessions(t *testing.T) {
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
	now := time.Now()
	editors := func(team string) moiraiv1alpha1.ProjectMember {
		return moiraiv1alpha1.ProjectMember{Team: team, Role: moiraiv1alpha1.ProjectRoleEditor}
	}
	for name, runsOut := range map[string]*time.Time{"cv": nil, "out": ptrTime(now.Add(-time.Minute)), "soon": ptrTime(now.Add(3 * time.Second)), "beneath": nil, "old": nil, "lost": nil} {
		team, parent := "vision", "lab"
		if name == "lost" {
			team = "leaving"
		}
		if name == "beneath" {
			parent = "soon"
		}
		p := project(name, parent, editors(team))
		p.Spec.Retired = name == "old"
		p, err := m.Projects().Create(ctx, p, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		p.Status.At = &metav1.MicroTime{Time: now}
		if runsOut != nil {
			p.Status.RunsOut = &metav1.MicroTime{Time: *runsOut}
		}
		must(m.Projects().UpdateStatus(ctx, p, metav1.UpdateOptions{}))
	}
	must(m.Projects().Create(ctx, project("lab", ""), metav1.CreateOptions{}))
	for _, p := range []*moiraiv1alpha1.Person{person("u-bob", "bob", 2), person("u-carol", "carol", 3)} {
		must(m.Persons().Create(ctx, p, metav1.CreateOptions{}))
		must(m.Teams().Create(ctx, &moiraiv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: p.Name}, Spec: moiraiv1alpha1.TeamSpec{DisplayName: p.Spec.Login, Person: p.Name}}, metav1.CreateOptions{}))
		must(admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Spec.Home}}, metav1.CreateOptions{}))
	}
	for i, name := range []string{"vision", "leaving"} {
		must(m.Teams().Create(ctx, &moiraiv1alpha1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: moiraiv1alpha1.TeamSpec{DisplayName: name, GitHub: &moiraiv1alpha1.GitHubTeam{ID: int64(i + 10), Slug: name},
				Members: []moiraiv1alpha1.TeamMember{{Person: "u-bob", Role: moiraiv1alpha1.TeamRoleMember}}},
		}, metav1.CreateOptions{}))
	}
	must(m.CreditPolicies().Create(ctx, &moiraiv1alpha1.CreditPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: moiraiv1alpha1.CreditPolicyName},
		Spec:       moiraiv1alpha1.CreditPolicySpec{Reason: "test", Enforcement: moiraiv1alpha1.EnforcementShadow},
	}, metav1.CreateOptions{}))
	for _, project := range []string{"cv", "out", "soon", "beneath", "old", "lost"} {
		must(admin.CoreV1().Pods("project-bob").Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "on-" + project, Labels: map[string]string{k8smeta.LabelProject: project}, Finalizers: []string{k8smeta.FinalizerMetered}},
			Spec:       corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "main", Image: "registry.k8s.io/pause:3.10.2"}}},
		}, metav1.CreateOptions{}))
	}
	for name, ends := range map[string]time.Time{"project-bob/live": now.Add(time.Hour), "project-bob/ended": now.Add(-time.Hour), "project-carol/no-roles": now.Add(time.Hour)} {
		ns, n, _ := strings.Cut(name, "/")
		must(admin.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: n, Annotations: map[string]string{k8smeta.AnnotationExpires: ends.UTC().Format(time.RFC3339)}},
			Type:       k8smeta.SessionType,
		}, metav1.CreateOptions{}))
	}

	factory := informers.NewSharedInformerFactory(admin, 0)
	stopper := moirai.NewStopperController(clientAs(t, base, identity.StopperController), factory.Moirai().V1alpha1(), factory.Core().V1().Pods())
	sessions := moirai.NewSessionController(clientAs(t, base, identity.SessionController), factory.Moirai().V1alpha1())
	factory.Start(ctx.Done())
	go stopper.Run(ctx)
	go sessions.Run(ctx)

	stopped := func(name, reason string) func() error {
		return func() error {
			p, err := admin.CoreV1().Pods("project-bob").Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return err
			}
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.DisruptionTarget && c.Reason == reason && p.DeletionTimestamp != nil {
					return nil
				}
			}
			return fmt.Errorf("%s not stopped for %s: %+v", name, reason, p.Status.Conditions)
		}
	}
	running := func(name string) error {
		p, err := admin.CoreV1().Pods("project-bob").Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if p.DeletionTimestamp != nil {
			return fmt.Errorf("%s was stopped", name)
		}
		return nil
	}

	// Shadow enforcement stops nothing.
	eventually(t, "the sessions swept", func() error {
		for name, want := range map[string]bool{"project-bob/live": true, "project-bob/ended": false, "project-carol/no-roles": false} {
			ns, n, _ := strings.Cut(name, "/")
			_, err := admin.CoreV1().Secrets(ns).Get(ctx, n, metav1.GetOptions{})
			if got := !apierrors.IsNotFound(err); got != want {
				return fmt.Errorf("session %s there: %v, want %v", name, got, want)
			}
		}
		return nil
	})
	if err := running("on-out"); err != nil {
		t.Fatalf("under Shadow enforcement: %v", err)
	}

	policy, err := m.CreditPolicies().Get(ctx, moiraiv1alpha1.CreditPolicyName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	policy.Spec.Enforcement = moiraiv1alpha1.EnforcementEnforce
	must(m.CreditPolicies().Update(ctx, policy, metav1.UpdateOptions{}))
	eventually(t, "the used-up project's pod stopped", stopped("on-out", k8smeta.ReasonOutOfCredit))
	eventually(t, "the retired project's pod stopped", stopped("on-old", k8smeta.ReasonOutOfCredit))
	eventually(t, "the pod stopped when its project ran out", stopped("on-soon", k8smeta.ReasonOutOfCredit))
	eventually(t, "the pod stopped when the project above its own ran out", stopped("on-beneath", k8smeta.ReasonOutOfCredit))
	if err := running("on-cv"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the stop reported", func() error {
		events, err := admin.EventsV1().Events("project-bob").List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		for _, e := range events.Items {
			if e.Reason == k8smeta.ReasonOutOfCredit && e.ReportingController == k8smeta.ReportingController {
				return nil
			}
		}
		return fmt.Errorf("no stop among %d events", len(events.Items))
	})

	leaving, err := m.Teams().Get(ctx, "leaving", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	leaving.Spec.Members = nil
	must(m.Teams().Update(ctx, leaving, metav1.UpdateOptions{}))
	eventually(t, "the pod of a person who left the project stopped", stopped("on-lost", k8smeta.ReasonNotAMember))
}

func ptrTime(t time.Time) *time.Time { return &t }
