// Package k8smeta names Moirai's labels, annotations, finalizer, conditions and reasons on
// Kubernetes objects. Moirai's Rust services hold the same names in crates/k8smeta; just e2e
// fails when the two differ.
package k8smeta

const (
	// LabelProject names the project a pod bills.
	LabelProject = "moirai.dist.systems/project"
	// FinalizerMetered keeps a pod until moirai-history has recorded its bill.
	FinalizerMetered = "moirai.dist.systems/metered"
	// LabelGPU on a node, and in a pod's nodeSelector, names the GPU model.
	LabelGPU = "moirai.dist.systems/gpu"
	// ResourceGPU is the resource pods request GPUs by.
	ResourceGPU = "nvidia.com/gpu"
	// ConditionAdmitted on a pod says why the gate holds it back.
	ConditionAdmitted = "moirai.dist.systems/Admitted"
	// ClassPrefix starts the PriorityClass of each service class.
	ClassPrefix = "moirai-"
	// SessionType is the type of a session's Secret.
	SessionType = "moirai.dist.systems/session"
	// AnnotationExpires on a session's Secret is when the session ends.
	AnnotationExpires = "moirai.dist.systems/expires"
	// The reasons the gate holds a pod back, on ConditionAdmitted.
	ReasonNoProject          = "NoProject"
	ReasonNotCounted         = "NotCounted"
	ReasonInsufficientCredit = "InsufficientCredit"
	ReasonNoRate             = "NoRate"
	// ReasonAdmitted is the reason of ConditionAdmitted once the gate lets a held pod through.
	ReasonAdmitted = "Admitted"
	// ReasonOutOfCredit stops a pod whose project has nothing left to spend.
	ReasonOutOfCredit = "MoiraiOutOfCredit"
	// ReasonNotAMember stops a pod whose person is no longer an editor of its project.
	ReasonNotAMember = "MoiraiNotAMember"
	// ReportingController reports the stopper's Events.
	ReportingController = "moirai.dist.systems/controller"
)
