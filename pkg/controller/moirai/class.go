package moirai

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/sets"
	metav1apply "k8s.io/client-go/applyconfigurations/meta/v1"
	schedulingv1apply "k8s.io/client-go/applyconfigurations/scheduling/v1"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	schedulinginformers "k8s.io/client-go/informers/scheduling/v1"
	clientset "k8s.io/client-go/kubernetes"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
	schedulinglisters "k8s.io/client-go/listers/scheduling/v1"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
)

// ClassControllerName is the class controller's name and field manager.
const ClassControllerName = "moirai-class-controller"

// ClassController makes a PriorityClass moirai-<class> for each service class of the credit policy
// and deletes the PriorityClasses of classes the credit policy no longer has.
type ClassController struct {
	client   clientset.Interface
	policies moirailisters.CreditPolicyLister
	classes  schedulinglisters.PriorityClassLister
	loop     *loop
}

// NewClassController returns a ClassController; the caller starts the informers.
func NewClassController(client clientset.Interface, informers moiraiinformers.Interface, priorityClasses schedulinginformers.PriorityClassInformer) *ClassController {
	c := &ClassController{client: client, policies: informers.CreditPolicies().Lister(), classes: priorityClasses.Lister()}
	c.loop = newLoop(ClassControllerName, c.sync)
	one := func(any) string { return moiraiv1alpha1.CreditPolicyName }
	c.loop.watch(informers.CreditPolicies().Informer(), one)
	c.loop.watch(priorityClasses.Informer(), one)
	return c
}

// Run runs the controller until ctx ends.
func (c *ClassController) Run(ctx context.Context) {
	c.loop.run(ctx, func() []string { return []string{moiraiv1alpha1.CreditPolicyName} })
}

// priority is a service class's PriorityClass value and preemption policy by its guarantee.
func priority(g moiraiv1alpha1.Guarantee) (int32, corev1.PreemptionPolicy) {
	if g == moiraiv1alpha1.GuaranteeExclusive {
		return 1_000_000, corev1.PreemptLowerPriority
	}
	return 100, corev1.PreemptNever
}

func (c *ClassController) sync(ctx context.Context, _ string) error {
	policy, err := c.policies.Get(moiraiv1alpha1.CreditPolicyName)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	want := sets.New[string]()
	if policy != nil {
		owner := metav1apply.OwnerReference().WithAPIVersion(moiraiv1alpha1.SchemeGroupVersion.String()).WithKind("CreditPolicy").
			WithName(policy.Name).WithUID(policy.UID).WithController(true)
		for _, k := range policy.Spec.Classes {
			name := k8smeta.ClassPrefix + k.Name
			want.Insert(name)
			value, policy := priority(k.Guarantee)
			pc := schedulingv1apply.PriorityClass(name).WithLabels(managedBy).WithOwnerReferences(owner).
				WithValue(value).WithPreemptionPolicy(policy).WithDescription(fmt.Sprintf("Moirai class %s (%s)", k.Name, k.Guarantee))
			if _, err := c.client.SchedulingV1().PriorityClasses().Apply(ctx, pc, metav1.ApplyOptions{FieldManager: ClassControllerName, Force: true}); err != nil {
				return err
			}
		}
	}
	existing, err := c.classes.List(labels.SelectorFromSet(managedBy))
	if err != nil {
		return err
	}
	for _, pc := range existing {
		if !want.Has(pc.Name) {
			if err := c.client.SchedulingV1().PriorityClasses().Delete(ctx, pc.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
	}
	return nil
}
