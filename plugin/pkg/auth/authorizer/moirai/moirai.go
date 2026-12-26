// Package moirai authorizes what Moirai decides: who charges pods to a project, who reads and
// writes Moirai's objects, who sends Inbox messages, and moiraid's sessions in people's
// namespaces. It has no opinion on anything else, which RBAC decides. The Moirai admission plugin
// decides which fields of an allowed write each writer may change.
package moirai

import (
	"context"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	"k8s.io/kubernetes/pkg/moirai/directory"
	"k8s.io/kubernetes/pkg/moirai/identity"
	"k8s.io/kubernetes/pkg/moirai/tenancy"
)

// Authorizer is the Moirai authorizer.
type Authorizer struct {
	dir *directory.Directory
}

// New returns an Authorizer reading dir.
func New(dir *directory.Directory) *Authorizer {
	return &Authorizer{dir: dir}
}

// Authorize allows what Moirai's rules allow and has no opinion on the rest.
func (a *Authorizer) Authorize(ctx context.Context, attrs authorizer.Attributes) (authorizer.Decision, string, error) {
	if !attrs.IsResourceRequest() {
		return authorizer.DecisionNoOpinion, "", nil
	}
	s, err := a.dir.Snapshot()
	if err != nil {
		return authorizer.DecisionNoOpinion, "", err
	}
	user, verb := attrs.GetUser().GetName(), attrs.GetVerb()
	var why string
	switch attrs.GetAPIGroup() {
	case moiraiv1alpha1.GroupName:
		why = moirai(s, user, attrs)
	case "events.k8s.io":
		if attrs.GetResource() == "events" && (verb == "create" || verb == "get" || verb == "patch") && s.Root != "" && s.Covers(user, s.Root, tenancy.Admin) {
			why = "admins of the root project send Inbox messages"
		}
	case "":
		if user == identity.Moiraid && s.Owner(attrs.GetNamespace()) != "" && sessions(attrs) {
			why = "moiraid opens and closes sessions in people's own namespaces"
		}
	}
	if why == "" {
		return authorizer.DecisionNoOpinion, "", nil
	}
	return authorizer.DecisionAllow, why, nil
}

func sessions(attrs authorizer.Attributes) bool {
	switch attrs.GetResource() + "/" + attrs.GetSubresource() {
	case "secrets/":
		return attrs.GetVerb() == "create" || attrs.GetVerb() == "delete"
	case "serviceaccounts/token":
		return attrs.GetVerb() == "create"
	}
	return false
}

func moirai(s *directory.Snapshot, user string, attrs authorizer.Attributes) string {
	verb, name := attrs.GetVerb(), attrs.GetName()
	read := verb == "get" || verb == "list" || verb == "watch"
	write := verb == "create" || verb == "update" || verb == "patch"
	if read && identity.Component(user) {
		return "Moirai's components read the directory"
	}
	switch attrs.GetResource() + "/" + attrs.GetSubresource() {
	case "projects/":
		switch {
		case verb == "use":
			if p, ok := s.Projects[name]; ok && !p.Spec.Retired && s.Covers(user, name, tenancy.Editor) {
				return "editors of a live project charge pods to it"
			}
		case verb == "get":
			if s.Covers(user, name, tenancy.Viewer) {
				return "viewers of a project see it"
			}
		case write:
			if user == identity.Moiraid || s.AdminAnywhere(user) {
				return "admins and moiraid write projects"
			}
		}
	case "projects/status":
		switch {
		case verb == "get":
			if s.Covers(user, name, tenancy.Viewer) {
				return "viewers of a project see it"
			}
		case verb == "update" || verb == "patch":
			if user == identity.History || user == identity.ProjectController {
				return "moirai-history and kube-controller-manager write the status of projects"
			}
		}
	case "people/":
		who := s.Person(user)
		switch {
		case verb == "get" || verb == "update" || verb == "patch":
			if who != "" && who == name {
				return "people see and write their own Person"
			}
			if user == identity.Moiraid && verb != "get" {
				return "moiraid mirrors people from GitHub"
			}
		case verb == "create":
			if user == identity.Moiraid {
				return "moiraid mirrors people from GitHub"
			}
		case verb == "delete":
			if s.Root != "" && s.Covers(user, s.Root, tenancy.Admin) {
				return "admins of the root project delete people"
			}
			if p := s.People[name]; user == identity.Moiraid && p != nil && p.Spec.Home == "" {
				return "moiraid deletes people who leave GitHub before signing in"
			}
		}
	case "teams/":
		if (write || verb == "delete") && user == identity.Moiraid {
			return "moiraid mirrors teams from GitHub"
		}
	case "creditpolicies/":
		switch {
		case verb == "get":
			if s.Person(user) != "" {
				return "everyone sees the credit policy"
			}
		case verb == "create":
			if user == identity.Moiraid {
				return "moiraid makes the credit policy"
			}
		case verb == "update" || verb == "patch":
			if s.Root != "" && s.Covers(user, s.Root, tenancy.Admin) {
				return "admins of the root project change the credit policy"
			}
		}
	}
	return ""
}

// ConditionsAwareAuthorize is not conditions-aware, converts the Authorize decision.
func (a *Authorizer) ConditionsAwareAuthorize(ctx context.Context, attrs authorizer.Attributes) authorizer.ConditionsAwareDecision {
	return authorizer.ConditionsAwareDecisionFromParts(a.Authorize(ctx, attrs))
}

// EvaluateConditions is not supported by this authorizer.
func (*Authorizer) EvaluateConditions(_ context.Context, _ authorizer.ConditionsAwareDecision, _ authorizer.ConditionsData) (authorizer.Decision, string, error) {
	return authorizer.DecisionDeny, "", authorizer.ErrorConditionEvaluationNotSupported
}
