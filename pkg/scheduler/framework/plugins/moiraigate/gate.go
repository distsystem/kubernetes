// Package moiraigate is Moirai's gate: kube-scheduler holds back a metered pod until its project
// has something left to spend and the credit policy prices what it runs. It judges each pod
// when it enters the scheduling queue, from what moirai-history wrote in the status of the pod's
// project and of the projects above it.
package moiraigate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	v1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	schedulinglisters "k8s.io/client-go/listers/scheduling/v1beta1"
	"k8s.io/klog/v2"
	fwk "k8s.io/kube-scheduler/framework"
	podutil "k8s.io/kubernetes/pkg/api/v1/pod"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/feature"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/names"
	schedutil "k8s.io/kubernetes/pkg/scheduler/util"
)

// Name is the plugin's name in the scheduler configuration.
const Name = names.MoiraiGate

// Gate is the MoiraiGate plugin.
type Gate struct {
	handle   fwk.Handle
	projects moirailisters.ProjectLister
	policies moirailisters.CreditPolicyLister
	groups   schedulinglisters.PodGroupLister
	now      func() time.Time
}

var (
	_ fwk.PreEnqueuePlugin  = &Gate{}
	_ fwk.EnqueueExtensions = &Gate{}
)

// New returns the gate.
func New(_ context.Context, _ runtime.Object, h fwk.Handle, _ feature.Features) (fwk.Plugin, error) {
	m := h.SharedInformerFactory().Moirai().V1alpha1()
	return &Gate{
		handle:   h,
		projects: m.Projects().Lister(),
		policies: m.CreditPolicies().Lister(),
		groups:   h.SharedInformerFactory().Scheduling().V1beta1().PodGroups().Lister(),
		now:      time.Now,
	}, nil
}

func (g *Gate) Name() string { return Name }

// PreEnqueue lets a metered pod into the queue when the gate admits it.
func (g *Gate) PreEnqueue(ctx context.Context, pod *v1.Pod) *fwk.Status {
	if !slices.Contains(pod.Finalizers, k8smeta.FinalizerMetered) {
		return nil
	}
	policy, err := g.policies.Get(moiraiv1alpha1.CreditPolicyName)
	if err != nil && !apierrors.IsNotFound(err) {
		return fwk.AsStatus(err)
	}
	reason, message := g.judge(pod, policy)
	if reason == "" {
		if held := current(pod); held != nil && held.Status == v1.ConditionFalse {
			g.record(ctx, pod, v1.ConditionTrue, k8smeta.ReasonAdmitted, "let through by Moirai's gate")
		}
		return nil
	}
	if policy != nil && policy.Spec.Enforcement == moiraiv1alpha1.EnforcementShadow {
		klog.FromContext(ctx).Info("Shadow: the gate would hold back the pod", "pod", klog.KObj(pod), "reason", reason, "message", message)
		return nil
	}
	if held := current(pod); held == nil || held.Status != v1.ConditionFalse || held.Reason != reason || held.Message != message {
		g.record(ctx, pod, v1.ConditionFalse, reason, message)
	}
	return fwk.NewStatus(fwk.UnschedulableAndUnresolvable, message)
}

// judge returns why the gate holds pod back, or an empty reason when it admits it.
func (g *Gate) judge(pod *v1.Pod, policy *moiraiv1alpha1.CreditPolicy) (reason, message string) {
	name := pod.Labels[k8smeta.LabelProject]
	project, err := g.projects.Get(name)
	switch {
	case err != nil:
		return k8smeta.ReasonNoProject, fmt.Sprintf("the pod bills project %q, which does not exist", name)
	case project.Spec.Retired:
		return k8smeta.ReasonNoProject, fmt.Sprintf("the pod bills project %q, which is retired", name)
	}
	// Each limit from the pod's project up to the root caps what it may spend.
	seen := map[string]bool{}
	for p := project; ; {
		if p.Status.At == nil {
			return k8smeta.ReasonNotCounted, fmt.Sprintf("moirai-history has not yet counted what project %q spent", p.Name)
		}
		if p.Status.RunsOut != nil && !g.now().Before(p.Status.RunsOut.Time) {
			return k8smeta.ReasonInsufficientCredit, fmt.Sprintf("project %q has nothing left to spend", p.Name)
		}
		if p.Spec.Parent == "" {
			break
		}
		seen[p.Name] = true
		if p, err = g.projects.Get(p.Spec.Parent); err != nil || seen[p.Name] {
			return k8smeta.ReasonNoProject, fmt.Sprintf("project %q is not under the root project", name)
		}
	}
	if policy == nil {
		return k8smeta.ReasonNoRate, "there is no credit policy yet"
	}
	class := strings.TrimPrefix(g.class(pod), k8smeta.ClassPrefix)
	if !slices.ContainsFunc(policy.Spec.Classes, func(k moiraiv1alpha1.ServiceClass) bool { return k.Name == class && k.MultiplierPPM != nil }) {
		return k8smeta.ReasonNoRate, fmt.Sprintf("the credit policy has no rate for class %q", class)
	}
	for _, model := range models(pod) {
		if !slices.ContainsFunc(policy.Spec.Models, func(m moiraiv1alpha1.ResourceModel) bool { return m.Name == model && m.MicrosPerUnitHour != nil }) {
			return k8smeta.ReasonNoRate, fmt.Sprintf("the credit policy has no rate for %q", model)
		}
	}
	return "", ""
}

// class is the pod's service class: its PodGroup's, else its own.
func (g *Gate) class(pod *v1.Pod) string {
	if sg := pod.Spec.SchedulingGroup; sg != nil && sg.PodGroupName != nil {
		if group, err := g.groups.PodGroups(pod.Namespace).Get(*sg.PodGroupName); err == nil && group.Spec.PriorityClassName != "" {
			return group.Spec.PriorityClassName
		}
	}
	return pod.Spec.PriorityClassName
}

// models are the priced resources pod requests: cpu, memory, and its GPU model.
func models(pod *v1.Pod) []string {
	out := []string{"cpu", "memory"}
	for _, c := range append(slices.Clone(pod.Spec.InitContainers), pod.Spec.Containers...) {
		if _, ok := c.Resources.Requests[k8smeta.ResourceGPU]; ok {
			return append(out, pod.Spec.NodeSelector[k8smeta.LabelGPU])
		}
	}
	return out
}

func current(pod *v1.Pod) *v1.PodCondition {
	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == k8smeta.ConditionAdmitted {
			return &pod.Status.Conditions[i]
		}
	}
	return nil
}

// record writes the gate's verdict on the pod, without waiting for the write.
func (g *Gate) record(ctx context.Context, pod *v1.Pod, status v1.ConditionStatus, reason, message string) {
	condition := &v1.PodCondition{Type: k8smeta.ConditionAdmitted, Status: status, Reason: reason, Message: message}
	logger := klog.FromContext(ctx)
	if g.handle.APICacher() != nil {
		if _, err := g.handle.APICacher().PatchPodStatus(pod, []*v1.PodCondition{condition}, nil); err != nil {
			logger.Error(err, "Recording the gate's verdict", "pod", klog.KObj(pod))
		}
		return
	}
	updated := pod.Status.DeepCopy()
	if !podutil.UpdatePodCondition(updated, condition) {
		return
	}
	go func() {
		if err := schedutil.PatchPodStatus(context.WithoutCancel(ctx), g.handle.ClientSet(), pod.Name, pod.Namespace, &pod.Status, updated); err != nil {
			logger.Error(err, "Recording the gate's verdict", "pod", klog.KObj(pod))
		}
	}()
}

// Moirai's resources as the scheduler names them in events: <plural>.<version>.<group>.
const (
	projectsResource fwk.EventResource = "projects.v1alpha1.moirai.dist.systems"
	policiesResource fwk.EventResource = "creditpolicies.v1alpha1.moirai.dist.systems"
)

// EventsToRegister wakes held pods when a project or the credit policy changes.
func (g *Gate) EventsToRegister(_ context.Context) ([]fwk.ClusterEventWithHint, error) {
	return []fwk.ClusterEventWithHint{
		{Event: fwk.ClusterEvent{Resource: projectsResource, ActionType: fwk.Add | fwk.Update}},
		{Event: fwk.ClusterEvent{Resource: policiesResource, ActionType: fwk.Add | fwk.Update}},
	}, nil
}
