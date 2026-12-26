// Package validation checks each Moirai object on its own; the rules across objects are the
// Moirai admission plugin's.
package validation

import (
	"strings"

	apimachineryvalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/kubernetes/pkg/apis/moirai"
)

// PersonalTeamPrefix starts the names of people, and so of their personal teams.
const PersonalTeamPrefix = "u-"

var (
	projectRoles = sets.New(moirai.ProjectRoleViewer, moirai.ProjectRoleEditor, moirai.ProjectRoleAdmin)
	teamRoles    = sets.New(moirai.TeamRoleMaintainer, moirai.TeamRoleMember)
	guarantees   = sets.New(moirai.GuaranteeExclusive, moirai.GuaranteePreemptible)
	enforcements = sets.New(moirai.EnforcementEnforce, moirai.EnforcementShadow)
	// builtInModels are the resources priced besides GPU models.
	builtInModels = sets.New("cpu", "memory")
)

func dnsLabel(path *field.Path, value string) field.ErrorList {
	var all field.ErrorList
	for _, msg := range apimachineryvalidation.NameIsDNSLabel(value, false) {
		all = append(all, field.Invalid(path, value, msg))
	}
	return all
}

func optionalDNSLabel(path *field.Path, value string) field.ErrorList {
	if value == "" {
		return nil
	}
	return dnsLabel(path, value)
}

func nonNegative(path *field.Path, value *int64) field.ErrorList {
	if value != nil && *value < 0 {
		return field.ErrorList{field.Invalid(path, *value, "must not be negative")}
	}
	return nil
}

func required(path *field.Path, value string) field.ErrorList {
	if value == "" {
		return field.ErrorList{field.Required(path, "")}
	}
	return nil
}

func oneOf[T ~string](path *field.Path, value T, allowed sets.Set[T]) field.ErrorList {
	if !allowed.Has(value) {
		return field.ErrorList{field.NotSupported(path, value, sets.List(allowed))}
	}
	return nil
}

func unique(path *field.Path, key string, seen sets.Set[string]) field.ErrorList {
	if seen.Has(key) {
		return field.ErrorList{field.Duplicate(path, key)}
	}
	seen.Insert(key)
	return nil
}

func objectMeta(m *metav1.ObjectMeta) field.ErrorList {
	return apimachineryvalidation.ValidateObjectMeta(m, false, apimachineryvalidation.NameIsDNSLabel, field.NewPath("metadata"))
}

func objectMetaUpdate(m, old *metav1.ObjectMeta) field.ErrorList {
	return apimachineryvalidation.ValidateObjectMetaUpdate(m, old, field.NewPath("metadata"))
}

// ValidateProject checks a project's spec.
func ValidateProject(p *moirai.Project) field.ErrorList {
	all := objectMeta(&p.ObjectMeta)
	spec := field.NewPath("spec")
	all = append(all, required(spec.Child("displayName"), p.Spec.DisplayName)...)
	all = append(all, optionalDNSLabel(spec.Child("parent"), p.Spec.Parent)...)
	if p.Spec.Parent == p.Name {
		all = append(all, field.Invalid(spec.Child("parent"), p.Spec.Parent, "a project cannot be its own parent"))
	}
	teams := sets.New[string]()
	for i, m := range p.Spec.Members {
		at := spec.Child("members").Index(i)
		all = append(all, dnsLabel(at.Child("team"), m.Team)...)
		all = append(all, unique(at.Child("team"), m.Team, teams)...)
		all = append(all, oneOf(at.Child("role"), m.Role, projectRoles)...)
	}
	if l := p.Spec.Limit; l != nil {
		at := spec.Child("limit")
		all = append(all, nonNegative(at.Child("micros"), l.Micros)...)
		all = append(all, required(at.Child("reason"), l.Reason)...)
	}
	return all
}

// ValidateProjectUpdate checks a change to a project's spec.
func ValidateProjectUpdate(p, old *moirai.Project) field.ErrorList {
	return append(objectMetaUpdate(&p.ObjectMeta, &old.ObjectMeta), ValidateProject(p)...)
}

// ValidateProjectStatusUpdate checks a change to a project's status.
func ValidateProjectStatusUpdate(p, old *moirai.Project) field.ErrorList {
	all := objectMetaUpdate(&p.ObjectMeta, &old.ObjectMeta)
	status := field.NewPath("status")
	all = append(all, nonNegative(status.Child("rate"), p.Status.Rate)...)
	people := sets.New[string]()
	for i, r := range p.Status.Roles {
		at := status.Child("roles").Index(i)
		all = append(all, dnsLabel(at.Child("person"), r.Person)...)
		all = append(all, unique(at.Child("person"), r.Person, people)...)
		all = append(all, oneOf(at.Child("role"), r.Role, projectRoles)...)
		if r.Direct != "" {
			all = append(all, oneOf(at.Child("direct"), r.Direct, projectRoles)...)
		}
		all = append(all, optionalDNSLabel(at.Child("inheritedFrom"), r.InheritedFrom)...)
	}
	return append(all, metav1validation.ValidateConditions(p.Status.Conditions, status.Child("conditions"))...)
}

// ValidatePerson checks a person.
func ValidatePerson(p *moirai.Person) field.ErrorList {
	all := objectMeta(&p.ObjectMeta)
	spec := field.NewPath("spec")
	if p.Spec.GitHubID <= 0 {
		all = append(all, field.Invalid(spec.Child("githubID"), p.Spec.GitHubID, "must be a GitHub user ID"))
	}
	all = append(all, required(spec.Child("email"), p.Spec.Email)...)
	all = append(all, optionalDNSLabel(spec.Child("home"), p.Spec.Home)...)
	return append(all, optionalDNSLabel(spec.Child("defaultProject"), p.Spec.DefaultProject)...)
}

// ValidatePersonUpdate checks a change to a person; their GitHub user ID and home never change
// once set.
func ValidatePersonUpdate(p, old *moirai.Person) field.ErrorList {
	all := append(objectMetaUpdate(&p.ObjectMeta, &old.ObjectMeta), ValidatePerson(p)...)
	spec := field.NewPath("spec")
	all = append(all, apimachineryvalidation.ValidateImmutableField(p.Spec.GitHubID, old.Spec.GitHubID, spec.Child("githubID"))...)
	if old.Spec.Home != "" {
		all = append(all, apimachineryvalidation.ValidateImmutableField(p.Spec.Home, old.Spec.Home, spec.Child("home"))...)
	}
	return all
}

// ValidateTeam checks a team: a personal one is named after its person and has no other
// members; any other mirrors a GitHub team.
func ValidateTeam(t *moirai.Team) field.ErrorList {
	all := objectMeta(&t.ObjectMeta)
	spec := field.NewPath("spec")
	switch {
	case t.Spec.Person != "":
		if t.Name != t.Spec.Person {
			all = append(all, field.Invalid(spec.Child("person"), t.Spec.Person, "a personal team is named after its person"))
		}
		if t.Spec.GitHub != nil {
			all = append(all, field.Forbidden(spec.Child("github"), "a personal team mirrors no GitHub team"))
		}
		if len(t.Spec.Members) > 0 {
			all = append(all, field.Forbidden(spec.Child("members"), "a personal team's only member is its person"))
		}
	case strings.HasPrefix(t.Name, PersonalTeamPrefix):
		all = append(all, field.Invalid(field.NewPath("metadata", "name"), t.Name, "the "+PersonalTeamPrefix+" prefix names people's own teams"))
	case t.Spec.GitHub == nil:
		all = append(all, field.Required(spec.Child("github"), "a team other than a personal one mirrors a GitHub team"))
	default:
		all = append(all, required(spec.Child("github", "slug"), t.Spec.GitHub.Slug)...)
	}
	people := sets.New[string]()
	for i, m := range t.Spec.Members {
		at := spec.Child("members").Index(i)
		all = append(all, dnsLabel(at.Child("person"), m.Person)...)
		all = append(all, unique(at.Child("person"), m.Person, people)...)
		all = append(all, oneOf(at.Child("role"), m.Role, teamRoles)...)
	}
	return all
}

// ValidateTeamUpdate checks a change to a team; a personal team's person never changes.
func ValidateTeamUpdate(t, old *moirai.Team) field.ErrorList {
	all := append(objectMetaUpdate(&t.ObjectMeta, &old.ObjectMeta), ValidateTeam(t)...)
	return append(all, apimachineryvalidation.ValidateImmutableField(t.Spec.Person, old.Spec.Person, field.NewPath("spec", "person"))...)
}

// ValidateCreditPolicy checks the credit policy.
func ValidateCreditPolicy(c *moirai.CreditPolicy) field.ErrorList {
	all := objectMeta(&c.ObjectMeta)
	if c.Name != moirai.CreditPolicyName {
		all = append(all, field.Invalid(field.NewPath("metadata", "name"), c.Name, "the credit policy is named "+moirai.CreditPolicyName))
	}
	spec := field.NewPath("spec")
	models := sets.New[string]()
	for i, m := range c.Spec.Models {
		at := spec.Child("models").Index(i)
		if !builtInModels.Has(m.Name) {
			all = append(all, dnsLabel(at.Child("name"), m.Name)...)
		}
		all = append(all, unique(at.Child("name"), m.Name, models)...)
		all = append(all, nonNegative(at.Child("microsPerUnitHour"), m.MicrosPerUnitHour)...)
	}
	classes := sets.New[string]()
	defaults := 0
	for i, k := range c.Spec.Classes {
		at := spec.Child("classes").Index(i)
		all = append(all, dnsLabel(at.Child("name"), k.Name)...)
		all = append(all, unique(at.Child("name"), k.Name, classes)...)
		all = append(all, oneOf(at.Child("guarantee"), k.Guarantee, guarantees)...)
		all = append(all, nonNegative(at.Child("multiplierPPM"), k.MultiplierPPM)...)
		if k.Default {
			defaults++
			if defaults > 1 {
				all = append(all, field.Invalid(at.Child("default"), true, "at most one class is the default"))
			}
		}
	}
	all = append(all, nonNegative(spec.Child("signupCredit"), &c.Spec.SignupCredit)...)
	all = append(all, oneOf(spec.Child("enforcement"), c.Spec.Enforcement, enforcements)...)
	return append(all, required(spec.Child("reason"), c.Spec.Reason)...)
}

// ValidateCreditPolicyUpdate checks a change to the credit policy.
func ValidateCreditPolicyUpdate(c, old *moirai.CreditPolicy) field.ErrorList {
	return append(objectMetaUpdate(&c.ObjectMeta, &old.ObjectMeta), ValidateCreditPolicy(c)...)
}
