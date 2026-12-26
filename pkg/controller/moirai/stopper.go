package moirai

import (
	"context"
	"fmt"
	"slices"
	"time"

	v1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1apply "k8s.io/client-go/applyconfigurations/core/v1"
	coreinformers "k8s.io/client-go/informers/core/v1"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"
	"k8s.io/klog/v2"
	"k8s.io/kubernetes/pkg/moirai/directory"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
	"k8s.io/kubernetes/pkg/moirai/tenancy"
)

// StopperControllerName is the stopper's name and field manager.
const StopperControllerName = "moirai-stopper-controller"

const byProject = "moirai-project"

// everyProject is the key that queues every project.
const everyProject = "*"

// StopperController stops the running pods of a project that has nothing left to spend, that is
// retired, or that their person is no longer an editor of. It is the only one that stops pods.
type StopperController struct {
	client   clientset.Interface
	dir      *directory.Directory
	policies moirailisters.CreditPolicyLister
	pods     cache.Indexer
	recorder events.EventRecorder
	loop     *loop
	now      func() time.Time
}

// NewStopperController returns a StopperController; the caller starts the informers.
func NewStopperController(client clientset.Interface, informers moiraiinformers.Interface, pods coreinformers.PodInformer) *StopperController {
	c := &StopperController{
		client:   client,
		dir:      directory.New(informers.Projects(), informers.Persons(), informers.Teams()),
		policies: informers.CreditPolicies().Lister(),
		now:      time.Now,
	}
	// AddIndexers fails only on a started informer, and this one starts later.
	_ = pods.Informer().AddIndexers(cache.Indexers{byProject: func(obj any) ([]string, error) {
		if p, ok := obj.(*v1.Pod); ok && p.Labels[k8smeta.LabelProject] != "" {
			return []string{p.Labels[k8smeta.LabelProject]}, nil
		}
		return nil, nil
	}})
	c.pods = pods.Informer().GetIndexer()
	c.loop = newLoop(StopperControllerName, c.sync)
	c.loop.watch(informers.Projects().Informer(), c.dir.Invalidating(func(obj any) string {
		if p, ok := obj.(*moiraiv1alpha1.Project); ok {
			return p.Name
		}
		return ""
	}))
	c.loop.watch(pods.Informer(), func(obj any) string {
		if p, ok := obj.(*v1.Pod); ok && p.Spec.NodeName != "" {
			return p.Labels[k8smeta.LabelProject]
		}
		return ""
	})
	// Who holds which role changes with people and teams, and enforcement with the credit
	// policy; any project may then stop pods.
	all := func(any) string { return everyProject }
	c.loop.watch(informers.Persons().Informer(), c.dir.Invalidating(all))
	c.loop.watch(informers.Teams().Informer(), c.dir.Invalidating(all))
	c.loop.watch(informers.CreditPolicies().Informer(), all)
	return c
}

func (c *StopperController) projectNames() []string {
	s, err := c.dir.Snapshot()
	if err != nil {
		return nil
	}
	var names []string
	for name := range s.Projects {
		names = append(names, name)
	}
	return names
}

// Run runs the controller until ctx ends.
func (c *StopperController) Run(ctx context.Context) {
	broadcaster := events.NewBroadcaster(&events.EventSinkImpl{Interface: c.client.EventsV1()})
	broadcaster.StartRecordingToSink(ctx.Done())
	defer broadcaster.Shutdown()
	c.recorder = broadcaster.NewRecorder(scheme.Scheme, k8smeta.ReportingController)
	c.loop.run(ctx, c.projectNames)
}

func (c *StopperController) sync(ctx context.Context, project string) error {
	s, err := c.dir.Snapshot()
	if err != nil {
		return err
	}
	if project == everyProject {
		for name := range s.Projects {
			c.loop.queue.Add(name)
		}
		return nil
	}
	shadow := false
	if policy, err := c.policies.Get(moiraiv1alpha1.CreditPolicyName); err == nil {
		shadow = policy.Spec.Enforcement == moiraiv1alpha1.EnforcementShadow
	}
	p := s.Projects[project]
	// A project's own limit, used up, stops the pods of the projects below it too.
	if p != nil && p.Status.RunsOut != nil {
		if wait := p.Status.RunsOut.Sub(c.now()); wait > 0 {
			c.loop.queue.AddAfter(project, wait)
		} else {
			for name := range s.Projects {
				if s.Tree.Below(name, project) {
					c.loop.queue.Add(name)
				}
			}
		}
	}
	spent := usedUp(s, project, c.now())
	pods, err := c.pods.ByIndex(byProject, project)
	if err != nil {
		return err
	}
	for _, obj := range pods {
		pod := obj.(*v1.Pod)
		if !slices.Contains(pod.Finalizers, k8smeta.FinalizerMetered) || pod.Spec.NodeName == "" || pod.DeletionTimestamp != nil ||
			pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed {
			continue
		}
		// Membership comes first: a retired project's pods stop because it is gone, not for its
		// credit.
		var reason, message string
		switch who := s.Owner(pod.Namespace); {
		case who != "" && !s.Roles.Covers(who, project, tenancy.Editor):
			reason, message = k8smeta.ReasonNotAMember, fmt.Sprintf("%s is no longer an editor of project %s", who, project)
		case p == nil || p.Spec.Retired:
			reason, message = k8smeta.ReasonOutOfCredit, fmt.Sprintf("project %s is retired", project)
		case spent:
			reason, message = k8smeta.ReasonOutOfCredit, "a limit this pod's project counts toward is used up"
		default:
			continue
		}
		if shadow {
			klog.FromContext(ctx).Info("Shadow: the stopper would stop the pod", "pod", klog.KObj(pod), "reason", reason)
			continue
		}
		if err := c.stop(ctx, pod, reason, message); err != nil {
			return err
		}
	}
	return nil
}

// stop marks pod as disrupted for reason, deletes it, and reports it on the pod's workload.
func (c *StopperController) stop(ctx context.Context, pod *v1.Pod, reason, message string) error {
	condition := corev1apply.PodCondition().WithType(v1.DisruptionTarget).WithStatus(v1.ConditionTrue).
		WithReason(reason).WithMessage(message).WithLastTransitionTime(metav1.Now())
	status := corev1apply.Pod(pod.Name, pod.Namespace).WithStatus(corev1apply.PodStatus().WithConditions(condition))
	if _, err := c.client.CoreV1().Pods(pod.Namespace).ApplyStatus(ctx, status, metav1.ApplyOptions{FieldManager: StopperControllerName, Force: true}); err != nil {
		return ignoreGone(err)
	}
	if err := c.client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
		return ignoreGone(err)
	}
	regarding := &v1.ObjectReference{Kind: "Pod", APIVersion: "v1", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}
	if owner := metav1.GetControllerOf(pod); owner != nil {
		regarding = &v1.ObjectReference{Kind: owner.Kind, APIVersion: owner.APIVersion, Namespace: pod.Namespace, Name: owner.Name, UID: owner.UID}
	}
	c.recorder.Eventf(regarding, nil, v1.EventTypeWarning, reason, "Stop", "Stopped pod %s: %s", pod.Name, message)
	return nil
}

func ignoreGone(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// usedUp reports whether a limit from project up to the root has nothing left at now.
func usedUp(s *directory.Snapshot, project string, now time.Time) bool {
	path, _ := s.Tree.Path(project)
	for _, at := range path {
		if p := s.Projects[at.ID]; p != nil && p.Status.RunsOut != nil && !now.Before(p.Status.RunsOut.Time) {
			return true
		}
	}
	return false
}
