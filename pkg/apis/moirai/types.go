package moirai

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Project is a node of Moirai's project tree.
type Project struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec   ProjectSpec
	Status ProjectStatus
}

// ProjectSpec is what people declare about a project.
type ProjectSpec struct {
	DisplayName string
	Parent      string
	Members     []ProjectMember
	Limit       *ProjectLimit
	Retired     bool
}

// ProjectRole is a team's role on a project.
type ProjectRole string

const (
	ProjectRoleViewer ProjectRole = "viewer"
	ProjectRoleEditor ProjectRole = "editor"
	ProjectRoleAdmin  ProjectRole = "admin"
)

// ProjectMember is a team's role on a project.
type ProjectMember struct {
	Team string
	Role ProjectRole
}

// ProjectLimit caps a project's spending.
type ProjectLimit struct {
	Micros *int64
	Reason string
	SetBy  string
	SetAt  *metav1.Time
}

// ProjectStatus is what Moirai's components record about a project.
type ProjectStatus struct {
	Spent      *int64
	Rate       *int64
	At         *metav1.MicroTime
	RunsOut    *metav1.MicroTime
	Roles      []EffectiveRole
	Conditions []metav1.Condition
}

// EffectiveRole is a person's roles on a project.
type EffectiveRole struct {
	Person        string
	Role          ProjectRole
	Direct        ProjectRole
	InheritedFrom string
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// ProjectList is a list of projects.
type ProjectList struct {
	metav1.TypeMeta
	metav1.ListMeta
	Items []Project
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Person is a member of the lab.
type Person struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec PersonSpec
}

// PersonSpec is what is known about a person.
type PersonSpec struct {
	GitHubID       int64
	Login          string
	Email          string
	DisplayName    string
	Home           string
	DefaultProject string
	InboxReadAt    *metav1.Time
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// PersonList is a list of people.
type PersonList struct {
	metav1.TypeMeta
	metav1.ListMeta
	Items []Person
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Team is a group of people receiving project roles.
type Team struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec TeamSpec
}

// TeamSpec is a team and its members.
type TeamSpec struct {
	DisplayName string
	Person      string
	GitHub      *GitHubTeam
	Members     []TeamMember
}

// GitHubTeam names a team of the GitHub organization.
type GitHubTeam struct {
	ID   int64
	Slug string
}

// TeamRole is a person's role within a team.
type TeamRole string

const (
	TeamRoleMaintainer TeamRole = "maintainer"
	TeamRoleMember     TeamRole = "member"
)

// TeamMember is a person's role within a team.
type TeamMember struct {
	Person string
	Role   TeamRole
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// TeamList is a list of teams.
type TeamList struct {
	metav1.TypeMeta
	metav1.ListMeta
	Items []Team
}

// CreditPolicyName is the name of the one CreditPolicy.
const CreditPolicyName = "cluster"

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CreditPolicy is what things cost.
type CreditPolicy struct {
	metav1.TypeMeta
	metav1.ObjectMeta
	Spec CreditPolicySpec
}

// CreditPolicySpec is the price list.
type CreditPolicySpec struct {
	Models       []ResourceModel
	Classes      []ServiceClass
	SignupCredit int64
	Enforcement  Enforcement
	Reason       string
	SetBy        string
	SetAt        *metav1.Time
}

// Enforcement is whether Moirai holds back and stops pods, or only reports.
type Enforcement string

const (
	EnforcementEnforce Enforcement = "Enforce"
	EnforcementShadow  Enforcement = "Shadow"
)

// ResourceModel is the base rate of a resource.
type ResourceModel struct {
	Name              string
	MicrosPerUnitHour *int64
}

// Guarantee is whether a service class may be preempted.
type Guarantee string

const (
	GuaranteeExclusive   Guarantee = "exclusive"
	GuaranteePreemptible Guarantee = "preemptible"
)

// ServiceClass is a class pods run in.
type ServiceClass struct {
	Name          string
	Guarantee     Guarantee
	Default       bool
	MultiplierPPM *int64
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CreditPolicyList is a list of credit policies.
type CreditPolicyList struct {
	metav1.TypeMeta
	metav1.ListMeta
	Items []CreditPolicy
}
