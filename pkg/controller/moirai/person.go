package moirai

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	corev1apply "k8s.io/client-go/applyconfigurations/core/v1"
	metav1apply "k8s.io/client-go/applyconfigurations/meta/v1"
	rbacv1apply "k8s.io/client-go/applyconfigurations/rbac/v1"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	clientset "k8s.io/client-go/kubernetes"
	moirailisters "k8s.io/client-go/listers/moirai/v1alpha1"
)

// PersonControllerName is the person controller's name and field manager.
const PersonControllerName = "moirai-person-controller"

// managedBy labels what Moirai's controllers make.
var managedBy = map[string]string{"app.kubernetes.io/managed-by": "moirai"}

// PersonController makes each person's own namespace: the namespace, owned by their Person so it
// goes with them; its default ServiceAccount, which is the person in the cluster; edit on the
// namespace for that ServiceAccount; and default requests and limits, so every container
// declares what it is billed for.
type PersonController struct {
	client clientset.Interface
	people moirailisters.PersonLister
	loop   *loop
}

// NewPersonController returns a PersonController; the caller starts the informers.
func NewPersonController(client clientset.Interface, informers moiraiinformers.Interface) *PersonController {
	c := &PersonController{client: client, people: informers.Persons().Lister()}
	c.loop = newLoop(PersonControllerName, c.sync)
	c.loop.watch(informers.Persons().Informer(), func(obj any) string {
		if p, ok := obj.(*moiraiv1alpha1.Person); ok {
			return p.Name
		}
		return ""
	})
	return c
}

// Run runs the controller until ctx ends.
func (c *PersonController) Run(ctx context.Context) {
	c.loop.run(ctx, func() []string {
		people, _ := c.people.List(labels.Everything())
		var names []string
		for _, p := range people {
			names = append(names, p.Name)
		}
		return names
	})
}

func (c *PersonController) sync(ctx context.Context, name string) error {
	p, err := c.people.Get(name)
	if apierrors.IsNotFound(err) {
		// The garbage collector deletes what the Person owned.
		return nil
	}
	if err != nil {
		return err
	}
	home := p.Spec.Home
	if home == "" {
		return nil
	}
	opts := metav1.ApplyOptions{FieldManager: PersonControllerName, Force: true}
	owner := metav1apply.OwnerReference().WithAPIVersion(moiraiv1alpha1.SchemeGroupVersion.String()).WithKind("Person").
		WithName(p.Name).WithUID(p.UID).WithController(true).WithBlockOwnerDeletion(true)
	// Baseline Pod Security keeps pods off the host, where kubelet keeps the service account
	// tokens of other pods.
	ns := corev1apply.Namespace(home).WithLabels(managedBy).WithLabels(map[string]string{"pod-security.kubernetes.io/enforce": "baseline"}).WithOwnerReferences(owner)
	if _, err := c.client.CoreV1().Namespaces().Apply(ctx, ns, opts); err != nil {
		return err
	}
	sa := corev1apply.ServiceAccount("default", home).WithAutomountServiceAccountToken(false)
	if _, err := c.client.CoreV1().ServiceAccounts(home).Apply(ctx, sa, opts); err != nil {
		return err
	}
	rb := rbacv1apply.RoleBinding("edit", home).WithLabels(managedBy).
		WithRoleRef(rbacv1apply.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("ClusterRole").WithName("edit")).
		WithSubjects(rbacv1apply.Subject().WithKind(rbacv1.ServiceAccountKind).WithNamespace(home).WithName("default"))
	if _, err := c.client.RbacV1().RoleBindings(home).Apply(ctx, rb, opts); err != nil {
		return err
	}
	defaults := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")}
	lr := corev1apply.LimitRange("moirai-defaults", home).WithLabels(managedBy).WithSpec(corev1apply.LimitRangeSpec().
		WithLimits(corev1apply.LimitRangeItem().WithType(corev1.LimitTypeContainer).WithDefault(defaults).WithDefaultRequest(defaults)))
	_, err = c.client.CoreV1().LimitRanges(home).Apply(ctx, lr, opts)
	return err
}
