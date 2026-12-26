// Package identity names the users Moirai's components act as. Moirai's services run in the
// namespace Namespace, the way the cluster's own run in kube-system.
package identity

import "k8s.io/apiserver/pkg/authentication/serviceaccount"

// Namespace is where moiraid and moirai-history run.
const Namespace = "moirai-system"

var (
	// Moiraid is moiraid's service account.
	Moiraid = serviceaccount.MakeUsername(Namespace, "moiraid")
	// History is moirai-history's service account.
	History = serviceaccount.MakeUsername(Namespace, "moirai-history")
)

// The service accounts of kube-controller-manager's Moirai controllers, which run with
// --use-service-account-credentials.
const (
	ProjectController = "system:serviceaccount:kube-system:moirai-project-controller"
	PersonController  = "system:serviceaccount:kube-system:moirai-person-controller"
	ClassController   = "system:serviceaccount:kube-system:moirai-class-controller"
	StopperController = "system:serviceaccount:kube-system:moirai-stopper-controller"
	SessionController = "system:serviceaccount:kube-system:moirai-session-controller"
	// GarbageCollector deletes what a deleted Person owns.
	GarbageCollector = "system:serviceaccount:kube-system:generic-garbage-collector"
)

// Scheduler is kube-scheduler's user, which reads projects and the credit policy at the gate.
const Scheduler = "system:kube-scheduler"

// Component reports whether user is one of Moirai's components, which read every Moirai object.
func Component(user string) bool {
	switch user {
	case Moiraid, History, ProjectController, PersonController, ClassController, StopperController, SessionController, Scheduler:
		return true
	}
	return false
}
