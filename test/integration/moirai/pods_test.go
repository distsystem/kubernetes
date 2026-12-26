package moirai

import (
	"context"
	"slices"
	"strings"
	"testing"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	schedulingv1beta1 "k8s.io/api/scheduling/v1beta1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/kubernetes/pkg/moirai/identity"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
	"k8s.io/utils/ptr"
)

func pod(name string, change ...func(*corev1.Pod)) *corev1.Pod {
	res := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")}
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main", Image: "registry.k8s.io/pause:3.10.2",
			Resources: corev1.ResourceRequirements{Requests: res.DeepCopy(), Limits: res.DeepCopy()},
		}}},
	}
	for _, c := range change {
		c(p)
	}
	return p
}

func TestPodRules(t *testing.T) {
	ctx := context.Background()
	base := start(t, withAdmission, "--authorization-mode=Node,Moirai,RBAC", "--runtime-config=scheduling.k8s.io/v1beta1=true", "--feature-gates=GenericWorkload=true")
	admin, err := clientset.NewForConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	asMoiraid, asAlice := as(t, base, moiraid), as(t, base, alice)
	bob := clientAs(t, base, bob)
	created := func(_ any, err error) error { return err }
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// The directory: alice admins the root, bob is an editor of cv through vision, and the
	// credit policy prices one GPU model.
	expect(t, "", func(dry []string) error {
		return created(asMoiraid.Projects().Create(ctx, project("lab", ""), metav1.CreateOptions{DryRun: dry}))
	})
	for _, p := range []*moiraiv1alpha1.Person{person("u-alice", "alice", 1), person("u-bob", "bob", 2)} {
		ok(created(asMoiraid.Persons().Create(ctx, p, metav1.CreateOptions{})))
		ok(created(asMoiraid.Teams().Create(ctx, &moiraiv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: p.Name}, Spec: moiraiv1alpha1.TeamSpec{DisplayName: p.Spec.Login, Person: p.Name}}, metav1.CreateOptions{})))
		expect(t, "", func(dry []string) error {
			return created(asMoiraid.Projects().Create(ctx, project(p.Spec.Home, "lab"), metav1.CreateOptions{DryRun: dry}))
		})
		ok(created(admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Spec.Home}}, metav1.CreateOptions{})))
	}
	ok(created(asMoiraid.Teams().Create(ctx, &moiraiv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "vision"},
		Spec: moiraiv1alpha1.TeamSpec{DisplayName: "Vision", GitHub: &moiraiv1alpha1.GitHubTeam{ID: 7, Slug: "vision"},
			Members: []moiraiv1alpha1.TeamMember{{Person: "u-bob", Role: moiraiv1alpha1.TeamRoleMember}}},
	}, metav1.CreateOptions{})))
	root, err := asMoiraid.Projects().Get(ctx, "lab", metav1.GetOptions{})
	ok(err)
	root.Spec.Members = []moiraiv1alpha1.ProjectMember{{Team: "u-alice", Role: moiraiv1alpha1.ProjectRoleAdmin}, {Team: "u-bob", Role: moiraiv1alpha1.ProjectRoleViewer}}
	ok(created(asMoiraid.Projects().Update(ctx, root, metav1.UpdateOptions{})))
	expect(t, "", func(dry []string) error {
		home, err := asAlice.Projects().Get(ctx, "project-bob", metav1.GetOptions{})
		if err != nil {
			return err
		}
		home.Spec.Members = []moiraiv1alpha1.ProjectMember{{Team: "u-bob", Role: moiraiv1alpha1.ProjectRoleAdmin}}
		return created(asAlice.Projects().Update(ctx, home, metav1.UpdateOptions{DryRun: dry}))
	})
	expect(t, "", func(dry []string) error {
		return created(asAlice.Projects().Create(ctx, project("cv", "lab", moiraiv1alpha1.ProjectMember{Team: "vision", Role: moiraiv1alpha1.ProjectRoleEditor}), metav1.CreateOptions{DryRun: dry}))
	})
	ok(created(asMoiraid.CreditPolicies().Create(ctx, &moiraiv1alpha1.CreditPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: moiraiv1alpha1.CreditPolicyName},
		Spec: moiraiv1alpha1.CreditPolicySpec{Reason: "test", Enforcement: moiraiv1alpha1.EnforcementEnforce,
			Models:  []moiraiv1alpha1.ResourceModel{{Name: "cpu"}, {Name: "memory"}, {Name: "h20z"}},
			Classes: []moiraiv1alpha1.ServiceClass{{Name: "standard", Guarantee: moiraiv1alpha1.GuaranteeExclusive, Default: true}}},
	}, metav1.CreateOptions{})))
	ok(created(admin.SchedulingV1().PriorityClasses().Create(ctx, &schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: "moirai-standard"}, Value: 1_000_000}, metav1.CreateOptions{})))

	createPod := func(c clientset.Interface, ns string, p *corev1.Pod) func([]string) error {
		return func(dry []string) error {
			return created(c.CoreV1().Pods(ns).Create(ctx, p, metav1.CreateOptions{DryRun: dry}))
		}
	}

	// What admission fills in: bob's own project, the finalizer, the GPU toleration, the
	// default class and the only GPU model.
	gpu := func(p *corev1.Pod) {
		for _, r := range []corev1.ResourceList{p.Spec.Containers[0].Resources.Requests, p.Spec.Containers[0].Resources.Limits} {
			r[k8smeta.ResourceGPU] = resource.MustParse("1")
		}
	}
	expect(t, "", createPod(bob, "project-bob", pod("filled", gpu)))
	filled, err := admin.CoreV1().Pods("project-bob").Get(ctx, "filled", metav1.GetOptions{})
	ok(err)
	if filled.Labels[k8smeta.LabelProject] != "project-bob" || filled.Finalizers[0] != k8smeta.FinalizerMetered ||
		filled.Spec.PriorityClassName != "moirai-standard" || filled.Spec.NodeSelector[k8smeta.LabelGPU] != "h20z" ||
		!slices.ContainsFunc(filled.Spec.Tolerations, func(t corev1.Toleration) bool { return t.Key == k8smeta.ResourceGPU }) {
		t.Fatalf("filled in %+v %+v", filled.ObjectMeta, filled.Spec)
	}

	// The rules on pods.
	label := func(project string) func(*corev1.Pod) {
		return func(p *corev1.Pod) { p.Labels = map[string]string{k8smeta.LabelProject: project} }
	}
	expect(t, "", createPod(bob, "project-bob", pod("on-cv", label("cv"))))
	expect(t, `not an editor of project "lab"`, createPod(bob, "project-bob", pod("on-lab", label("lab"))))
	expect(t, "requests must equal limits", createPod(bob, "project-bob", pod("burst", func(p *corev1.Pod) {
		p.Spec.Containers[0].Resources.Limits[corev1.ResourceCPU] = resource.MustParse("2")
	})))
	expect(t, "spec.nodeName cannot be set", createPod(bob, "project-bob", pod("placed", func(p *corev1.Pod) { p.Spec.NodeName = "n1" })))
	expect(t, "terminationGracePeriodSeconds is at most 300", createPod(bob, "project-bob", pod("slow", func(p *corev1.Pod) {
		p.Spec.TerminationGracePeriodSeconds = ptr.To[int64](600)
	})))
	expect(t, "mount storage through PersistentVolumeClaims", createPod(bob, "project-bob", pod("host", func(p *corev1.Pod) {
		p.Spec.Volumes = []corev1.Volume{{Name: "h", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}}}
	})))
	expect(t, "scheduled by default-scheduler", createPod(bob, "project-bob", pod("own-scheduler", func(p *corev1.Pod) { p.Spec.SchedulerName = "mine" })))
	expect(t, "can only be requested in people's own namespaces", createPod(admin, "default", pod("gpu-elsewhere", gpu)))
	expect(t, "label "+k8smeta.LabelProject+" is fixed", func(dry []string) error {
		p, err := bob.CoreV1().Pods("project-bob").Get(ctx, "on-cv", metav1.GetOptions{})
		if err != nil {
			return err
		}
		p.Labels[k8smeta.LabelProject] = "project-bob"
		return created(bob.CoreV1().Pods("project-bob").Update(ctx, p, metav1.UpdateOptions{DryRun: dry}))
	})
	unmeter := func(c clientset.Interface) func([]string) error {
		return func(dry []string) error {
			patch := []byte(`[{"op":"remove","path":"/metadata/finalizers/0"}]`)
			return created(c.CoreV1().Pods("project-bob").Patch(ctx, "on-cv", types.JSONPatchType, patch, metav1.PatchOptions{DryRun: dry}))
		}
	}
	expect(t, "removed by moirai-history", unmeter(bob))
	expect(t, "", unmeter(clientAs(t, base, identity.History)))

	// Shadow enforcement lets the pod rules through with a warning, never the identity rules.
	expect(t, "", func(dry []string) error {
		c, err := asAlice.CreditPolicies().Get(ctx, moiraiv1alpha1.CreditPolicyName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		c.Spec.Enforcement, c.Spec.Reason = moiraiv1alpha1.EnforcementShadow, "trying a change"
		return created(asAlice.CreditPolicies().Update(ctx, c, metav1.UpdateOptions{DryRun: dry}))
	})
	warned := &warnings{}
	shadowed := rest.CopyConfig(base)
	shadowed.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:project-bob:default", Groups: []string{"system:masters", "system:authenticated"}}
	shadowed.WarningHandler = warned
	bobWarned, err := clientset.NewForConfig(shadowed)
	ok(err)
	expect(t, "", createPod(bobWarned, "project-bob", pod("on-lab-shadowed", label("lab"))))
	if !warned.has("Moirai would refuse this") {
		t.Fatalf("no shadow warning among %q", warned.all)
	}
	expect(t, "pods use the namespace's default service account", createPod(bob, "project-bob", pod("other-sa", func(p *corev1.Pod) { p.Spec.ServiceAccountName = "robot" })))

	// Secrets and tokens of people's namespaces.
	secret := func(name string, typ corev1.SecretType, data map[string][]byte) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{corev1.ServiceAccountNameKey: "default"}}, Type: typ, Data: data}
	}
	createSecret := func(c clientset.Interface, s *corev1.Secret) func([]string) error {
		return func(dry []string) error {
			return created(c.CoreV1().Secrets("project-bob").Create(ctx, s, metav1.CreateOptions{DryRun: dry}))
		}
	}
	moiraidClient := clientAs(t, base, moiraid)
	expect(t, "a token stored in a Secret never expires", createSecret(bob, secret("token", corev1.SecretTypeServiceAccountToken, nil)))
	expect(t, "moiraid writes only Secrets of type", createSecret(moiraidClient, secret("opaque", corev1.SecretTypeOpaque, nil)))
	expect(t, "moiraid writes only Secrets of type", createSecret(moiraidClient, secret("full", k8smeta.SessionType, map[string][]byte{"k": []byte("v")})))
	expect(t, "", createSecret(moiraidClient, secret("session", k8smeta.SessionType, nil)))
	token := func(c clientset.Interface, kind, name string) func([]string) error {
		return func(dry []string) error {
			r := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{BoundObjectRef: &authenticationv1.BoundObjectReference{Kind: kind, APIVersion: "v1", Name: name}}}
			return created(c.CoreV1().ServiceAccounts("project-bob").CreateToken(ctx, "default", r, metav1.CreateOptions{DryRun: dry}))
		}
	}
	ok(created(admin.CoreV1().ServiceAccounts("project-bob").Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, metav1.CreateOptions{})))
	expect(t, "bound to a pod or, issued by moiraid, to a session", token(bob, "Secret", "session"))
	expect(t, "", token(moiraidClient, "Secret", "session"))
	// The test server runs without the ServiceAccount plugin, which names the default account.
	expect(t, "", createPod(bob, "project-bob", pod("with-account", func(p *corev1.Pod) { p.Spec.ServiceAccountName = "default" })))
	expect(t, "", token(bob, "Pod", "with-account"))

	// A PodGroup of a person's namespace gets the default class.
	ok(created(bob.SchedulingV1beta1().PodGroups("project-bob").Create(ctx, &schedulingv1beta1.PodGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "gang"},
		Spec:       schedulingv1beta1.PodGroupSpec{SchedulingPolicy: schedulingv1beta1.PodGroupSchedulingPolicy{Basic: &schedulingv1beta1.BasicSchedulingPolicy{}}},
	}, metav1.CreateOptions{})))
	g, err := bob.SchedulingV1beta1().PodGroups("project-bob").Get(ctx, "gang", metav1.GetOptions{})
	ok(err)
	if g.Spec.PriorityClassName != "moirai-standard" {
		t.Fatalf("PodGroup class %q, want moirai-standard", g.Spec.PriorityClassName)
	}
}

type warnings struct{ all []string }

func (w *warnings) HandleWarningHeader(_ int, _ string, text string) { w.all = append(w.all, text) }

func (w *warnings) has(s string) bool {
	for _, t := range w.all {
		if strings.Contains(t, s) {
			return true
		}
	}
	return false
}
