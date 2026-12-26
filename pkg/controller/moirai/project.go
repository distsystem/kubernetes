package moirai

import (
	"context"
	"sort"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1apply "k8s.io/client-go/applyconfigurations/meta/v1"
	moiraiapply "k8s.io/client-go/applyconfigurations/moirai/v1alpha1"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/kubernetes/pkg/moirai/directory"
)

// ProjectControllerName is the project controller's name and field manager.
const ProjectControllerName = "moirai-project-controller"

// ConditionAttached is True while a project's parents reach the root through live projects.
const ConditionAttached = "Attached"

// ProjectController writes status.roles and the Attached condition of every project.
type ProjectController struct {
	client clientset.Interface
	dir    *directory.Directory
	loop   *loop
}

// NewProjectController returns a ProjectController; the caller starts the informers.
func NewProjectController(client clientset.Interface, informers moiraiinformers.Interface) *ProjectController {
	c := &ProjectController{client: client, dir: directory.New(informers.Projects(), informers.Persons(), informers.Teams())}
	c.loop = newLoop(ProjectControllerName, c.sync)
	// Any change can move roles on every project, and the directory is small: one key for all.
	all := c.dir.Invalidating(func(any) string { return "all" })
	c.loop.watch(informers.Projects().Informer(), all)
	c.loop.watch(informers.Persons().Informer(), all)
	c.loop.watch(informers.Teams().Informer(), all)
	return c
}

// Run runs the controller until ctx ends.
func (c *ProjectController) Run(ctx context.Context) {
	c.loop.run(ctx, func() []string { return []string{"all"} })
}

func (c *ProjectController) sync(ctx context.Context, _ string) error {
	s, err := c.dir.Snapshot()
	if err != nil {
		return err
	}
	for name, p := range s.Projects {
		roles := wantRoles(s, name)
		attached := wantAttached(s, p)
		current := apimeta.FindStatusCondition(p.Status.Conditions, ConditionAttached)
		if apiequality.Semantic.DeepEqual(roles, p.Status.Roles) && current != nil &&
			current.Status == attached.Status && current.Reason == attached.Reason && current.Message == attached.Message {
			continue
		}
		at := metav1.Now()
		if current != nil && current.Status == attached.Status {
			at = current.LastTransitionTime
		}
		status := moiraiapply.ProjectStatus().WithConditions(metav1apply.Condition().
			WithType(ConditionAttached).WithStatus(attached.Status).WithReason(attached.Reason).
			WithMessage(attached.Message).WithLastTransitionTime(at))
		for _, r := range roles {
			status.WithRoles(moiraiapply.EffectiveRole().WithPerson(r.Person).WithRole(r.Role).WithDirect(r.Direct).WithInheritedFrom(r.InheritedFrom))
		}
		apply := moiraiapply.Project(name).WithStatus(status)
		if _, err := c.client.MoiraiV1alpha1().Projects().ApplyStatus(ctx, apply, metav1.ApplyOptions{FieldManager: ProjectControllerName, Force: true}); err != nil {
			return err
		}
	}
	return nil
}

func wantRoles(s *directory.Snapshot, project string) []moiraiv1alpha1.EffectiveRole {
	var out []moiraiv1alpha1.EffectiveRole
	for who, r := range s.Roles[project] {
		e := moiraiv1alpha1.EffectiveRole{Person: who, Role: moiraiv1alpha1.ProjectRole(r.Role.String()), InheritedFrom: r.InheritedFrom}
		if r.Direct != 0 {
			e.Direct = moiraiv1alpha1.ProjectRole(r.Direct.String())
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Person < out[j].Person })
	return out
}

func wantAttached(s *directory.Snapshot, p *moiraiv1alpha1.Project) metav1.Condition {
	if _, ok := s.Tree.Path(p.Name); !ok {
		return metav1.Condition{Status: metav1.ConditionFalse, Reason: "Detached", Message: "its parents do not reach the root: a parent is missing, or the parents form a cycle"}
	}
	if parent, ok := s.Projects[p.Spec.Parent]; ok && parent.Spec.Retired && !p.Spec.Retired {
		return metav1.Condition{Status: metav1.ConditionFalse, Reason: "ParentRetired", Message: "it is live under the retired project " + parent.Name}
	}
	return metav1.Condition{Status: metav1.ConditionTrue, Reason: "Attached", Message: "its parents reach the root"}
}
