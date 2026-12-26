package v1alpha1

import (
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupName is the group name use in this package
const GroupName = "moirai.dist.systems"

// SchemeGroupVersion is group version used to register these objects
var SchemeGroupVersion = schema.GroupVersion{Group: GroupName, Version: "v1alpha1"}

// Resource takes an unqualified resource and returns a Group qualified GroupResource
func Resource(resource string) schema.GroupResource {
	return SchemeGroupVersion.WithResource(resource).GroupResource()
}

var (
	localSchemeBuilder = &moiraiv1alpha1.SchemeBuilder
	// AddToScheme adds api to a scheme
	AddToScheme = localSchemeBuilder.AddToScheme
)

func init() {
	// The generated functions register themselves in the generated files, so this package
	// compiles before they exist.
	localSchemeBuilder.Register(RegisterDefaults)
}
