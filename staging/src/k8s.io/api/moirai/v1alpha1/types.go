package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +genclient
// +genclient:nonNamespaced
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Project is a node of Moirai's project tree. Pods bill a project by its name in their
// moirai.dist.systems/project label.
type Project struct {
	metav1.TypeMeta `json:",inline"`
	// Standard object's metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// spec is what people declare about the project.
	Spec ProjectSpec `json:"spec" protobuf:"bytes,2,opt,name=spec"`

	// status is what Moirai's components record about the project.
	// +optional
	Status ProjectStatus `json:"status,omitempty" protobuf:"bytes,3,opt,name=status"`
}

// ProjectSpec is what people declare about a project.
type ProjectSpec struct {
	// displayName is how people see the project.
	DisplayName string `json:"displayName" protobuf:"bytes,1,opt,name=displayName"`

	// parent is the project above this one; empty only for the root.
	// +optional
	Parent string `json:"parent,omitempty" protobuf:"bytes,2,opt,name=parent"`

	// members are the roles teams hold on the project, and below it.
	// +optional
	// +listType=map
	// +listMapKey=team
	Members []ProjectMember `json:"members,omitempty" protobuf:"bytes,3,rep,name=members"`

	// limit caps what the project and every project below it spend together. A project without
	// one is capped only by the projects above; the root without one has nothing to spend.
	// +optional
	Limit *ProjectLimit `json:"limit,omitempty" protobuf:"bytes,4,opt,name=limit"`

	// retired marks a deleted project: its name is never used again, and what it spent still
	// counts toward the projects above.
	// +optional
	Retired bool `json:"retired,omitempty" protobuf:"varint,5,opt,name=retired"`
}

// ProjectRole is a team's role on a project.
type ProjectRole string

const (
	// ProjectRoleViewer sees the project and every project below it.
	ProjectRoleViewer ProjectRole = "viewer"
	// ProjectRoleEditor charges pods to the project; also a viewer.
	ProjectRoleEditor ProjectRole = "editor"
	// ProjectRoleAdmin manages the project's subtree.
	ProjectRoleAdmin ProjectRole = "admin"
)

// ProjectMember is a team's role on a project.
type ProjectMember struct {
	// team names the Team.
	Team string `json:"team" protobuf:"bytes,1,opt,name=team"`
	// role is the team's role on the project.
	Role ProjectRole `json:"role" protobuf:"bytes,2,opt,name=role,casttype=ProjectRole"`
}

// ProjectLimit caps a project's spending.
type ProjectLimit struct {
	// micros is the cap in millionths of a dollar; absent lifts it.
	// +optional
	Micros *int64 `json:"micros,omitempty" protobuf:"varint,1,opt,name=micros"`
	// reason says why the limit is what it is.
	Reason string `json:"reason" protobuf:"bytes,2,opt,name=reason"`
	// setBy is who set the limit, recorded by kube-apiserver.
	// +optional
	SetBy string `json:"setBy,omitempty" protobuf:"bytes,3,opt,name=setBy"`
	// setAt is when the limit was set, recorded by kube-apiserver.
	// +optional
	SetAt *metav1.Time `json:"setAt,omitempty" protobuf:"bytes,4,opt,name=setAt"`
}

// ProjectStatus is what Moirai's components record about a project.
type ProjectStatus struct {
	// spent is what the project and every project below it had spent at the moment at, in
	// millionths of a dollar, running pods included. Written by moirai-history.
	// +optional
	Spent *int64 `json:"spent,omitempty" protobuf:"varint,1,opt,name=spent"`
	// rate is what they spend per hour at the moment at, in millionths of a dollar. Written by
	// moirai-history.
	// +optional
	Rate *int64 `json:"rate,omitempty" protobuf:"varint,2,opt,name=rate"`
	// at is the moment spent and rate hold for. Written by moirai-history.
	// +optional
	At *metav1.MicroTime `json:"at,omitempty" protobuf:"bytes,3,opt,name=at"`
	// runsOut is when, at this rate, the project's own limit has nothing left for it and the
	// projects below it; at or before at when nothing is left already, and absent for a project
	// without a limit or one that never runs out. The gate and the stopper take the earliest
	// runsOut from a project up to the root. Written by moirai-history.
	// +optional
	RunsOut *metav1.MicroTime `json:"runsOut,omitempty" protobuf:"bytes,4,opt,name=runsOut"`
	// roles are the people holding a role on the project, and where it comes from. Written by
	// kube-controller-manager.
	// +optional
	// +listType=map
	// +listMapKey=person
	Roles []EffectiveRole `json:"roles,omitempty" protobuf:"bytes,5,rep,name=roles"`
	// conditions report problems of the project's place in the tree. Written by
	// kube-controller-manager.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty" protobuf:"bytes,6,rep,name=conditions"`
}

// EffectiveRole is a person's roles on a project.
type EffectiveRole struct {
	// person names the Person.
	Person string `json:"person" protobuf:"bytes,1,opt,name=person"`
	// role is the strongest role they hold on the project.
	Role ProjectRole `json:"role" protobuf:"bytes,2,opt,name=role,casttype=ProjectRole"`
	// direct is the strongest role their teams hold on the project itself.
	// +optional
	Direct ProjectRole `json:"direct,omitempty" protobuf:"bytes,3,opt,name=direct,casttype=ProjectRole"`
	// inheritedFrom is, when role is stronger than direct, the nearest project above whose
	// grant gives it.
	// +optional
	InheritedFrom string `json:"inheritedFrom,omitempty" protobuf:"bytes,4,opt,name=inheritedFrom"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// ProjectList is a list of projects.
type ProjectList struct {
	metav1.TypeMeta `json:",inline"`
	// Standard list metadata.
	// +optional
	metav1.ListMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// items is the list of projects.
	Items []Project `json:"items" protobuf:"bytes,2,rep,name=items"`
}

// +genclient
// +genclient:nonNamespaced
// +resourceName=people
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Person is a member of the lab. Their identity in the cluster is the default service account of
// the namespace named by spec.home.
type Person struct {
	metav1.TypeMeta `json:",inline"`
	// Standard object's metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// spec is what is known about the person.
	Spec PersonSpec `json:"spec" protobuf:"bytes,2,opt,name=spec"`
}

// PersonSpec is what is known about a person.
type PersonSpec struct {
	// githubID is the person's GitHub user ID, which GitHub never gives anyone else.
	GitHubID int64 `json:"githubID" protobuf:"varint,1,opt,name=githubID"`
	// login is the person's GitHub login; empty once GitHub gives it to someone else.
	// +optional
	Login string `json:"login,omitempty" protobuf:"bytes,2,opt,name=login"`
	// email is the person's email address on GitHub; empty until they sign in.
	Email string `json:"email" protobuf:"bytes,3,opt,name=email"`
	// displayName is the person's name on GitHub.
	DisplayName string `json:"displayName" protobuf:"bytes,4,opt,name=displayName"`
	// home is the person's own project, made at their first sign-in; it names their namespace.
	// +optional
	Home string `json:"home,omitempty" protobuf:"bytes,5,opt,name=home"`
	// defaultProject is the project pods in the person's namespace bill when they name none;
	// home when empty or retired.
	// +optional
	DefaultProject string `json:"defaultProject,omitempty" protobuf:"bytes,6,opt,name=defaultProject"`
	// inboxReadAt is the moment up to which the person has read their Inbox.
	// +optional
	InboxReadAt *metav1.Time `json:"inboxReadAt,omitempty" protobuf:"bytes,7,opt,name=inboxReadAt"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// PersonList is a list of people.
type PersonList struct {
	metav1.TypeMeta `json:",inline"`
	// Standard list metadata.
	// +optional
	metav1.ListMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// items is the list of people.
	Items []Person `json:"items" protobuf:"bytes,2,rep,name=items"`
}

// +genclient
// +genclient:nonNamespaced
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// Team is a group of people receiving project roles: a team of the GitHub organization, or a
// person's own team, named after them, whose only member they are.
type Team struct {
	metav1.TypeMeta `json:",inline"`
	// Standard object's metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// spec is the team and its members.
	Spec TeamSpec `json:"spec" protobuf:"bytes,2,opt,name=spec"`
}

// TeamSpec is a team and its members.
type TeamSpec struct {
	// displayName is how people see the team.
	DisplayName string `json:"displayName" protobuf:"bytes,1,opt,name=displayName"`
	// person names the Person of a personal team, its only member.
	// +optional
	Person string `json:"person,omitempty" protobuf:"bytes,2,opt,name=person"`
	// github is the GitHub team this one mirrors; absent for a personal team.
	// +optional
	GitHub *GitHubTeam `json:"github,omitempty" protobuf:"bytes,3,opt,name=github"`
	// members are the people of a mirrored team.
	// +optional
	// +listType=map
	// +listMapKey=person
	Members []TeamMember `json:"members,omitempty" protobuf:"bytes,4,rep,name=members"`
}

// GitHubTeam names a team of the GitHub organization.
type GitHubTeam struct {
	// id is the team's ID on GitHub.
	ID int64 `json:"id" protobuf:"varint,1,opt,name=id"`
	// slug is the team's slug on GitHub.
	Slug string `json:"slug" protobuf:"bytes,2,opt,name=slug"`
}

// TeamRole is a person's role within a team.
type TeamRole string

const (
	// TeamRoleMaintainer manages the team's membership; also a member.
	TeamRoleMaintainer TeamRole = "maintainer"
	// TeamRoleMember is a member.
	TeamRoleMember TeamRole = "member"
)

// TeamMember is a person's role within a team.
type TeamMember struct {
	// person names the Person.
	Person string `json:"person" protobuf:"bytes,1,opt,name=person"`
	// role is their role within the team.
	Role TeamRole `json:"role" protobuf:"bytes,2,opt,name=role,casttype=TeamRole"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// TeamList is a list of teams.
type TeamList struct {
	metav1.TypeMeta `json:",inline"`
	// Standard list metadata.
	// +optional
	metav1.ListMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// items is the list of teams.
	Items []Team `json:"items" protobuf:"bytes,2,rep,name=items"`
}

// CreditPolicyName is the name of the one CreditPolicy.
const CreditPolicyName = "cluster"

// +genclient
// +genclient:nonNamespaced
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CreditPolicy is what things cost: one object, named cluster.
type CreditPolicy struct {
	metav1.TypeMeta `json:",inline"`
	// Standard object's metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// spec is the price list.
	Spec CreditPolicySpec `json:"spec" protobuf:"bytes,2,opt,name=spec"`
}

// CreditPolicySpec is the price list.
type CreditPolicySpec struct {
	// models are the base rates of resources: cpu per vCPU, memory per GiB, and each GPU model
	// per GPU.
	// +optional
	// +listType=map
	// +listMapKey=name
	Models []ResourceModel `json:"models,omitempty" protobuf:"bytes,1,rep,name=models"`
	// classes are the service classes pods run in.
	// +optional
	// +listType=map
	// +listMapKey=name
	Classes []ServiceClass `json:"classes,omitempty" protobuf:"bytes,2,rep,name=classes"`
	// signupCredit is the limit a person's own project gets at their first sign-in, in
	// millionths of a dollar.
	SignupCredit int64 `json:"signupCredit" protobuf:"varint,3,opt,name=signupCredit"`
	// enforcement is whether the gate holds back pods, the stopper stops them and admission
	// refuses the pods that break Moirai's rules (Enforce), or all three only report what they
	// would do (Shadow), as a change to the policy is tried first. Rules on identities and
	// sessions always hold.
	Enforcement Enforcement `json:"enforcement" protobuf:"bytes,7,opt,name=enforcement,casttype=Enforcement"`
	// reason says why the credit policy is what it is.
	Reason string `json:"reason" protobuf:"bytes,4,opt,name=reason"`
	// setBy is who last changed the credit policy, recorded by kube-apiserver.
	// +optional
	SetBy string `json:"setBy,omitempty" protobuf:"bytes,5,opt,name=setBy"`
	// setAt is when the credit policy last changed, recorded by kube-apiserver.
	// +optional
	SetAt *metav1.Time `json:"setAt,omitempty" protobuf:"bytes,6,opt,name=setAt"`
}

// Enforcement is whether Moirai holds back and stops pods, or only reports.
type Enforcement string

const (
	// EnforcementEnforce holds back and stops pods.
	EnforcementEnforce Enforcement = "Enforce"
	// EnforcementShadow reports what holding back and stopping would do, and does neither.
	EnforcementShadow Enforcement = "Shadow"
)

// ResourceModel is the base rate of a resource.
type ResourceModel struct {
	// name is cpu, memory, or a GPU model.
	Name string `json:"name" protobuf:"bytes,1,opt,name=name"`
	// microsPerUnitHour is the rate in millionths of a dollar per unit and hour; absent holds
	// back the pods that request the model.
	// +optional
	MicrosPerUnitHour *int64 `json:"microsPerUnitHour,omitempty" protobuf:"varint,2,opt,name=microsPerUnitHour"`
}

// Guarantee is whether a service class may be preempted.
type Guarantee string

const (
	// GuaranteeExclusive is never preempted by other workloads.
	GuaranteeExclusive Guarantee = "exclusive"
	// GuaranteePreemptible uses idle capacity and yields to exclusive workloads.
	GuaranteePreemptible Guarantee = "preemptible"
)

// ServiceClass is a class pods run in.
type ServiceClass struct {
	// name names the class; pods select it as the PriorityClass moirai-<name>.
	Name string `json:"name" protobuf:"bytes,1,opt,name=name"`
	// guarantee is whether pods of the class may be preempted.
	Guarantee Guarantee `json:"guarantee" protobuf:"bytes,2,opt,name=guarantee,casttype=Guarantee"`
	// default is the class of pods that name none; at most one class is the default.
	// +optional
	Default bool `json:"default,omitempty" protobuf:"varint,3,opt,name=default"`
	// multiplierPPM multiplies the base rates, in parts per million; zero is a free class,
	// absent holds back the pods of the class.
	// +optional
	MultiplierPPM *int64 `json:"multiplierPPM,omitempty" protobuf:"varint,4,opt,name=multiplierPPM"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CreditPolicyList is a list of credit policies; there is at most one.
type CreditPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	// Standard list metadata.
	// +optional
	metav1.ListMeta `json:"metadata,omitempty" protobuf:"bytes,1,opt,name=metadata"`

	// items is the list of credit policies.
	Items []CreditPolicy `json:"items" protobuf:"bytes,2,rep,name=items"`
}
