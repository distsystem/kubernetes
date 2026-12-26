package moiraigate

import (
	"context"
	"testing"
	"time"

	v1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	schedulingv1beta1 "k8s.io/api/scheduling/v1beta1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	schedulinglisters "k8s.io/client-go/listers/scheduling/v1beta1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
	"k8s.io/utils/ptr"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func project(name string, change func(*moiraiv1alpha1.Project)) *moiraiv1alpha1.Project {
	p := &moiraiv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: name}}
	p.Status.At = &metav1.MicroTime{Time: now.Add(-time.Minute)}
	if change != nil {
		change(p)
	}
	return p
}

func gate(t *testing.T, policy *moiraiv1alpha1.CreditPolicy) *Gate {
	projects := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	for _, p := range []*moiraiv1alpha1.Project{
		project("cv", nil),
		project("old", func(p *moiraiv1alpha1.Project) { p.Spec.Retired = true }),
		project("new", func(p *moiraiv1alpha1.Project) { p.Status.At = nil }),
		project("spent", func(p *moiraiv1alpha1.Project) { p.Status.RunsOut = &metav1.MicroTime{Time: now} }),
		project("spending", func(p *moiraiv1alpha1.Project) { p.Status.RunsOut = &metav1.MicroTime{Time: now.Add(time.Second)} }),
		project("in-spent", func(p *moiraiv1alpha1.Project) { p.Spec.Parent = "spent" }),
		project("in-new", func(p *moiraiv1alpha1.Project) { p.Spec.Parent = "new" }),
		project("adrift", func(p *moiraiv1alpha1.Project) { p.Spec.Parent = "nowhere" }),
	} {
		if err := projects.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	policies := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	if policy != nil {
		if err := policies.Add(policy); err != nil {
			t.Fatal(err)
		}
	}
	groups := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	if err := groups.Add(&schedulingv1beta1.PodGroup{ObjectMeta: metav1.ObjectMeta{Namespace: "project-bob", Name: "gang"}, Spec: schedulingv1beta1.PodGroupSpec{PriorityClassName: "moirai-spot"}}); err != nil {
		t.Fatal(err)
	}
	return &Gate{
		projects: moirailisters.NewProjectLister(projects),
		policies: moirailisters.NewCreditPolicyLister(policies),
		groups:   schedulinglisters.NewPodGroupLister(groups),
		now:      func() time.Time { return now },
	}
}

func policy(enforcement moiraiv1alpha1.Enforcement) *moiraiv1alpha1.CreditPolicy {
	return &moiraiv1alpha1.CreditPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: moiraiv1alpha1.CreditPolicyName},
		Spec: moiraiv1alpha1.CreditPolicySpec{
			Enforcement: enforcement,
			Models: []moiraiv1alpha1.ResourceModel{
				{Name: "cpu", MicrosPerUnitHour: ptr.To[int64](20_000)},
				{Name: "memory", MicrosPerUnitHour: ptr.To[int64](3_000)},
				{Name: "h20z", MicrosPerUnitHour: ptr.To[int64](2_000_000)},
				{Name: "b300"},
			},
			Classes: []moiraiv1alpha1.ServiceClass{
				{Name: "standard", MultiplierPPM: ptr.To[int64](1_000_000)},
				{Name: "spot"},
			},
		},
	}
}

func pod(project string, change ...func(*v1.Pod)) *v1.Pod {
	p := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "project-bob", Name: "p", Labels: map[string]string{k8smeta.LabelProject: project}, Finalizers: []string{k8smeta.FinalizerMetered}},
		Spec:       v1.PodSpec{PriorityClassName: "moirai-standard", Containers: []v1.Container{{Name: "main"}}},
	}
	for _, c := range change {
		c(p)
	}
	return p
}

func gpus(model string) func(*v1.Pod) {
	return func(p *v1.Pod) {
		p.Spec.Containers[0].Resources.Requests = v1.ResourceList{k8smeta.ResourceGPU: resource.MustParse("8")}
		p.Spec.NodeSelector = map[string]string{k8smeta.LabelGPU: model}
	}
}

func TestJudge(t *testing.T) {
	g := gate(t, policy(moiraiv1alpha1.EnforcementEnforce))
	for _, c := range []struct {
		name, reason string
		pod          *v1.Pod
	}{
		{"a live, counted project with credit", "", pod("cv")},
		{"a project that does not exist", k8smeta.ReasonNoProject, pod("nowhere")},
		{"a retired project", k8smeta.ReasonNoProject, pod("old")},
		{"a project moirai-history has not counted", k8smeta.ReasonNotCounted, pod("new")},
		{"a project that ran out at this moment", k8smeta.ReasonInsufficientCredit, pod("spent")},
		{"a project that runs out a second from now", "", pod("spending")},
		{"a project under one that ran out", k8smeta.ReasonInsufficientCredit, pod("in-spent")},
		{"a project under one moirai-history has not counted", k8smeta.ReasonNotCounted, pod("in-new")},
		{"a project whose parent does not exist", k8smeta.ReasonNoProject, pod("adrift")},
		{"a class without a rate", k8smeta.ReasonNoRate, pod("cv", func(p *v1.Pod) { p.Spec.PriorityClassName = "moirai-spot" })},
		{"a group's class over the pod's", k8smeta.ReasonNoRate, pod("cv", func(p *v1.Pod) {
			p.Spec.SchedulingGroup = &v1.PodSchedulingGroup{PodGroupName: ptr.To("gang")}
		})},
		{"a priced GPU model", "", pod("cv", gpus("h20z"))},
		{"a GPU model without a rate", k8smeta.ReasonNoRate, pod("cv", gpus("b300"))},
	} {
		if reason, message := g.judge(c.pod, policy(moiraiv1alpha1.EnforcementEnforce)); reason != c.reason {
			t.Errorf("%s: got %q (%s), want %q", c.name, reason, message, c.reason)
		}
	}
	if reason, _ := g.judge(pod("cv"), nil); reason != k8smeta.ReasonNoRate {
		t.Errorf("without a credit policy: got %q, want %q", reason, k8smeta.ReasonNoRate)
	}
}

func TestShadowAndUnmeteredPodsPass(t *testing.T) {
	ctx := context.Background()
	if s := gate(t, policy(moiraiv1alpha1.EnforcementShadow)).PreEnqueue(ctx, pod("spent")); s != nil {
		t.Errorf("Shadow held back a pod: %v", s)
	}
	unmetered := pod("spent", func(p *v1.Pod) { p.Finalizers = nil })
	if s := gate(t, policy(moiraiv1alpha1.EnforcementEnforce)).PreEnqueue(ctx, unmetered); s != nil {
		t.Errorf("held back a pod the gate does not meter: %v", s)
	}
}
