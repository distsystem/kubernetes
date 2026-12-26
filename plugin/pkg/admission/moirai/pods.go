package moirai

import (
	"context"
	"fmt"
	"slices"
	"strings"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apiserver/pkg/admission"
	"k8s.io/apiserver/pkg/authentication/serviceaccount"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	"k8s.io/apiserver/pkg/warning"
	"k8s.io/kubernetes/pkg/apis/authentication"
	api "k8s.io/kubernetes/pkg/apis/core"
	"k8s.io/kubernetes/pkg/apis/scheduling"
	"k8s.io/kubernetes/pkg/moirai/directory"
	"k8s.io/kubernetes/pkg/moirai/identity"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
)

const (
	// defaultScheduler schedules the pods of people's namespaces, with Moirai's gate.
	defaultScheduler = "default-scheduler"
	// maxGracePeriod caps how long, in seconds, a stopped pod may keep its resources.
	maxGracePeriod = 300
	// cpu and memory are the resources the credit policy prices besides GPU models.
	cpu, memory = "cpu", "memory"
)

// shadowAnnotation records, in the audit log, what Shadow enforcement let through.
const shadowAnnotation = "moirai.dist.systems/shadow"

// policy returns the credit policy, or nil before moiraid makes it.
func (p *Plugin) policy() (*moiraiv1alpha1.CreditPolicy, error) {
	c, err := p.policies.Get(moiraiv1alpha1.CreditPolicyName)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return c, err
}

func gpuModels(c *moiraiv1alpha1.CreditPolicy) []string {
	var out []string
	if c == nil {
		return nil
	}
	for _, m := range c.Spec.Models {
		if m.Name != cpu && m.Name != memory {
			out = append(out, m.Name)
		}
	}
	return out
}

func containers(spec *api.PodSpec) []api.Container {
	return append(slices.Clone(spec.InitContainers), spec.Containers...)
}

func requestsGPU(spec *api.PodSpec) bool {
	for _, c := range containers(spec) {
		if _, ok := c.Resources.Requests[k8smeta.ResourceGPU]; ok {
			return true
		}
		if _, ok := c.Resources.Limits[k8smeta.ResourceGPU]; ok {
			return true
		}
	}
	return false
}

// admitPod fills in a new pod of a person's namespace: the project it bills, the metering
// finalizer, the toleration of GPU nodes, the default class and, with one GPU model, its
// nodeSelector.
func (p *Plugin) admitPod(a admission.Attributes, d *directory.Snapshot) error {
	pod, ok := a.GetObject().(*api.Pod)
	owner := d.Owner(a.GetNamespace())
	if !ok || owner == "" || a.GetOperation() != admission.Create || a.GetSubresource() != "" {
		return nil
	}
	policy, err := p.policy()
	if err != nil {
		return apierrors.NewInternalError(err)
	}
	if pod.Labels[k8smeta.LabelProject] == "" {
		if pod.Labels == nil {
			pod.Labels = map[string]string{}
		}
		pod.Labels[k8smeta.LabelProject] = defaultProject(d, owner)
	}
	if !slices.Contains(pod.Finalizers, k8smeta.FinalizerMetered) {
		pod.Finalizers = append(pod.Finalizers, k8smeta.FinalizerMetered)
	}
	toleration := api.Toleration{Key: k8smeta.ResourceGPU, Operator: api.TolerationOpExists, Effect: api.TaintEffectNoSchedule}
	if !slices.Contains(pod.Spec.Tolerations, toleration) {
		pod.Spec.Tolerations = append(pod.Spec.Tolerations, toleration)
	}
	if pod.Spec.PriorityClassName == "" {
		pod.Spec.PriorityClassName = defaultClass(policy)
	}
	if models := gpuModels(policy); len(models) == 1 && requestsGPU(&pod.Spec) && pod.Spec.NodeSelector[k8smeta.LabelGPU] == "" {
		if pod.Spec.NodeSelector == nil {
			pod.Spec.NodeSelector = map[string]string{}
		}
		pod.Spec.NodeSelector[k8smeta.LabelGPU] = models[0]
	}
	return nil
}

// admitGroup gives a new PodGroup of a person's namespace the default class.
func (p *Plugin) admitGroup(a admission.Attributes, d *directory.Snapshot) error {
	g, ok := a.GetObject().(*scheduling.PodGroup)
	if !ok || d.Owner(a.GetNamespace()) == "" || a.GetOperation() != admission.Create || g.Spec.PriorityClassName != "" {
		return nil
	}
	policy, err := p.policy()
	if err != nil {
		return apierrors.NewInternalError(err)
	}
	g.Spec.PriorityClassName = defaultClass(policy)
	return nil
}

func defaultClass(c *moiraiv1alpha1.CreditPolicy) string {
	if c == nil {
		return ""
	}
	for _, k := range c.Spec.Classes {
		if k.Default {
			return k8smeta.ClassPrefix + k.Name
		}
	}
	return ""
}

// defaultProject is the project a person's pods bill when they name none: their default
// project while it is live, else their own.
func defaultProject(d *directory.Snapshot, owner string) string {
	who := d.People[owner]
	if p, ok := d.Projects[who.Spec.DefaultProject]; ok && !p.Spec.Retired {
		return p.Name
	}
	return who.Spec.Home
}

// verdict is what a rule says of a request: refuse it always, or refuse it when the credit
// policy enforces and report it otherwise.
type verdict struct {
	always, enforced []string
}

func (v *verdict) refuse(msg string)  { v.always = append(v.always, msg) }
func (v *verdict) enforce(msg string) { v.enforced = append(v.enforced, msg) }

// settle turns v into the request's outcome under the credit policy's enforcement.
func (p *Plugin) settle(ctx context.Context, a admission.Attributes, v *verdict) error {
	if len(v.always) == 0 && len(v.enforced) == 0 {
		return nil
	}
	policy, err := p.policy()
	if err != nil {
		return apierrors.NewInternalError(err)
	}
	refusals := v.always
	if policy == nil || policy.Spec.Enforcement != moiraiv1alpha1.EnforcementShadow {
		refusals = append(refusals, v.enforced...)
	} else if len(v.enforced) > 0 {
		for _, msg := range v.enforced {
			warning.AddWarning(ctx, "", "Moirai would refuse this: "+msg)
		}
		// AddAnnotation fails only on a key already set, and this one is set once.
		_ = a.AddAnnotation(shadowAnnotation, strings.Join(v.enforced, "; "))
	}
	if len(refusals) == 0 {
		return nil
	}
	return admission.NewForbidden(a, fmt.Errorf("%s", strings.Join(refusals, "; ")))
}

func (p *Plugin) validatePod(ctx context.Context, a admission.Attributes, d *directory.Snapshot) error {
	pod, ok := a.GetObject().(*api.Pod)
	if !ok || a.GetSubresource() != "" {
		return nil
	}
	var v verdict
	ns := a.GetNamespace()
	if d.Owner(ns) == "" {
		if a.GetOperation() == admission.Create && requestsGPU(&pod.Spec) {
			v.enforce(k8smeta.ResourceGPU + " can only be requested in people's own namespaces")
		}
		return p.settle(ctx, a, &v)
	}
	if old, ok := a.GetOldObject().(*api.Pod); ok {
		if slices.Contains(old.Finalizers, k8smeta.FinalizerMetered) && !slices.Contains(pod.Finalizers, k8smeta.FinalizerMetered) &&
			a.GetUserInfo().GetName() != identity.History {
			v.refuse("finalizer " + k8smeta.FinalizerMetered + " is removed by moirai-history once the pod is billed")
		}
		if old.Labels[k8smeta.LabelProject] != pod.Labels[k8smeta.LabelProject] {
			v.enforce("label " + k8smeta.LabelProject + " is fixed when the pod is created")
		}
		return p.settle(ctx, a, &v)
	}
	if sa := pod.Spec.ServiceAccountName; sa != "" && sa != "default" {
		v.refuse("pods use the namespace's default service account")
	}
	project := pod.Labels[k8smeta.LabelProject]
	if allowed, err := p.mayUse(ctx, ns, project); err != nil {
		return apierrors.NewInternalError(err)
	} else if !allowed {
		v.enforce(fmt.Sprintf("the person of this namespace is not an editor of project %q, which label %s names", project, k8smeta.LabelProject))
	}
	if pod.Spec.SchedulerName != defaultScheduler {
		v.enforce("pods in people's own namespaces are scheduled by " + defaultScheduler)
	}
	if !strings.HasPrefix(pod.Spec.PriorityClassName, k8smeta.ClassPrefix) {
		v.enforce("priorityClassName must be one of Moirai's classes (" + k8smeta.ClassPrefix + "<class>)")
	}
	if requestsGPU(&pod.Spec) && pod.Spec.NodeSelector[k8smeta.LabelGPU] == "" {
		v.enforce("a pod requesting GPUs selects a GPU model with nodeSelector " + k8smeta.LabelGPU)
	}
	// A resize cannot break this: these pods are Guaranteed, and Kubernetes refuses a resize that
	// changes a pod's QoS class.
	if !guaranteed(&pod.Spec) {
		v.enforce("container CPU and memory requests must equal limits")
	}
	if pod.Spec.NodeName != "" {
		v.enforce("pods in people's own namespaces are placed by the scheduler: spec.nodeName cannot be set")
	}
	if g := pod.Spec.TerminationGracePeriodSeconds; g != nil && *g > maxGracePeriod {
		v.enforce(fmt.Sprintf("terminationGracePeriodSeconds is at most %d", maxGracePeriod))
	}
	for _, vol := range pod.Spec.Volumes {
		s := vol.VolumeSource
		if s.ConfigMap == nil && s.Secret == nil && s.DownwardAPI == nil && s.EmptyDir == nil && s.Projected == nil &&
			s.PersistentVolumeClaim == nil && s.Ephemeral == nil && s.Image == nil {
			v.enforce("pods in people's own namespaces mount storage through PersistentVolumeClaims; other volumes are configMap, secret, downwardAPI, emptyDir, projected, ephemeral, or image")
			break
		}
	}
	return p.settle(ctx, a, &v)
}

func guaranteed(spec *api.PodSpec) bool {
	for _, c := range containers(spec) {
		for _, r := range []api.ResourceName{api.ResourceCPU, api.ResourceMemory} {
			req, hasReq := c.Resources.Requests[r]
			limit, hasLimit := c.Resources.Limits[r]
			if !hasReq || !hasLimit || req.Cmp(limit) != 0 {
				return false
			}
		}
	}
	return true
}

// mayUse asks the authorizer whether the default service account of namespace, which every pod
// there runs as, may charge pods to project. Pods that Jobs and other controllers create are
// judged by the namespace, not by their creator.
func (p *Plugin) mayUse(ctx context.Context, namespace, project string) (bool, error) {
	sa := &user.DefaultInfo{
		Name:   serviceaccount.MakeUsername(namespace, "default"),
		Groups: serviceaccount.MakeGroupNames(namespace),
	}
	decision, _, err := p.authz.Authorize(ctx, authorizer.AttributesRecord{
		User: sa, Verb: "use", APIGroup: moiraiv1alpha1.GroupName, APIVersion: "*", Resource: "projects", Name: project, ResourceRequest: true,
	})
	return decision == authorizer.DecisionAllow, err
}

func (p *Plugin) validateGroup(ctx context.Context, a admission.Attributes, d *directory.Snapshot) error {
	g, ok := a.GetObject().(*scheduling.PodGroup)
	if !ok || d.Owner(a.GetNamespace()) == "" || a.GetOperation() != admission.Create {
		return nil
	}
	var v verdict
	if !strings.HasPrefix(g.Spec.PriorityClassName, k8smeta.ClassPrefix) {
		v.enforce("priorityClassName must be one of Moirai's classes (" + k8smeta.ClassPrefix + "<class>)")
	}
	return p.settle(ctx, a, &v)
}

// validateSecret keeps service account tokens out of Secrets, and moiraid to sessions.
func (p *Plugin) validateSecret(ctx context.Context, a admission.Attributes, d *directory.Snapshot) error {
	if d.Owner(a.GetNamespace()) == "" {
		return nil
	}
	var v verdict
	moiraid := a.GetUserInfo().GetName() == identity.Moiraid
	switch a.GetOperation() {
	case admission.Create:
		s := a.GetObject().(*api.Secret)
		if s.Type == api.SecretTypeServiceAccountToken {
			v.refuse("kubelet requests the service account tokens pods mount; a token stored in a Secret never expires")
		}
		if moiraid && (s.Type != k8smeta.SessionType || len(s.Data) > 0) {
			v.refuse("moiraid writes only Secrets of type " + k8smeta.SessionType + ", which hold no data")
		}
	case admission.Delete:
		if s, ok := a.GetOldObject().(*api.Secret); moiraid && (!ok || s.Type != k8smeta.SessionType) {
			v.refuse("moiraid deletes only Secrets of type " + k8smeta.SessionType)
		}
	}
	return p.settle(ctx, a, &v)
}

// validateToken binds the tokens of people's namespaces to pods, or by moiraid to sessions.
func (p *Plugin) validateToken(ctx context.Context, a admission.Attributes, d *directory.Snapshot) error {
	r, ok := a.GetObject().(*authentication.TokenRequest)
	if !ok || d.Owner(a.GetNamespace()) == "" {
		return nil
	}
	var v verdict
	ref := r.Spec.BoundObjectRef
	switch {
	case ref != nil && ref.Kind == "Pod":
	case ref != nil && ref.Kind == "Secret" && a.GetUserInfo().GetName() == identity.Moiraid:
	default:
		v.refuse("a token in a person's namespace is bound to a pod or, issued by moiraid, to a session")
	}
	return p.settle(ctx, a, &v)
}
