// Package storage stores Moirai's objects in etcd. A Project has a status subresource, which
// Moirai's components write; people write its spec. The other kinds have only a spec.
package storage

import (
	"context"

	"sigs.k8s.io/structured-merge-diff/v7/fieldpath"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apiserver/pkg/registry/generic"
	genericregistry "k8s.io/apiserver/pkg/registry/generic/registry"
	"k8s.io/apiserver/pkg/registry/rest"
	"k8s.io/apiserver/pkg/storage/names"
	"k8s.io/kubernetes/pkg/api/legacyscheme"
	"k8s.io/kubernetes/pkg/apis/moirai"
	"k8s.io/kubernetes/pkg/apis/moirai/validation"
)

const version = "moirai.dist.systems/v1alpha1"

// strategy applies to the writes of one part of an object: its spec, or its status.
type strategy struct {
	rest.DeclarativeValidation
	runtime.ObjectTyper
	names.NameGenerator
	validate       func(obj runtime.Object) field.ErrorList
	validateUpdate func(obj, old runtime.Object) field.ErrorList
	// clear empties, on create, the part people do not write.
	clear func(obj runtime.Object)
	// keep copies, from the stored object, the part this strategy does not write.
	keep  func(obj, old runtime.Object)
	reset string
}

func (strategy) NamespaceScoped() bool { return false }

func (s strategy) GetResetFields() map[fieldpath.APIVersion]*fieldpath.Set {
	if s.reset == "" {
		return nil
	}
	return map[fieldpath.APIVersion]*fieldpath.Set{version: fieldpath.NewSet(fieldpath.MakePathOrDie(s.reset))}
}

func (s strategy) PrepareForCreate(ctx context.Context, obj runtime.Object) {
	if s.clear != nil {
		s.clear(obj)
	}
}

func (s strategy) PrepareForUpdate(ctx context.Context, obj, old runtime.Object) {
	if s.keep != nil {
		s.keep(obj, old)
	}
}

func (s strategy) Validate(ctx context.Context, obj runtime.Object) field.ErrorList {
	return s.validate(obj)
}

func (strategy) WarningsOnCreate(ctx context.Context, obj runtime.Object) []string { return nil }

func (strategy) Canonicalize(obj runtime.Object) {}

func (strategy) AllowCreateOnUpdate(ctx context.Context) bool { return false }

func (s strategy) ValidateUpdate(ctx context.Context, obj, old runtime.Object) field.ErrorList {
	return s.validateUpdate(obj, old)
}

func (strategy) WarningsOnUpdate(ctx context.Context, obj, old runtime.Object) []string { return nil }

func (strategy) AllowUnconditionalUpdate(ctx context.Context) bool { return true }

func spec(validate func(obj runtime.Object) field.ErrorList, validateUpdate func(obj, old runtime.Object) field.ErrorList) strategy {
	return strategy{
		DeclarativeValidation: rest.DeclarativeValidation{Scheme: legacyscheme.Scheme},
		ObjectTyper:           legacyscheme.Scheme,
		NameGenerator:         names.SimpleNameGenerator,
		validate:              validate,
		validateUpdate:        validateUpdate,
	}
}

var (
	projectSpec = func() strategy {
		s := spec(
			func(obj runtime.Object) field.ErrorList { return validation.ValidateProject(obj.(*moirai.Project)) },
			func(obj, old runtime.Object) field.ErrorList {
				return validation.ValidateProjectUpdate(obj.(*moirai.Project), old.(*moirai.Project))
			})
		s.clear = func(obj runtime.Object) { obj.(*moirai.Project).Status = moirai.ProjectStatus{} }
		s.keep = func(obj, old runtime.Object) { obj.(*moirai.Project).Status = old.(*moirai.Project).Status }
		s.reset = "status"
		return s
	}()
	projectStatus = func() strategy {
		s := spec(
			func(obj runtime.Object) field.ErrorList { return validation.ValidateProject(obj.(*moirai.Project)) },
			func(obj, old runtime.Object) field.ErrorList {
				return validation.ValidateProjectStatusUpdate(obj.(*moirai.Project), old.(*moirai.Project))
			})
		s.keep = func(obj, old runtime.Object) { obj.(*moirai.Project).Spec = old.(*moirai.Project).Spec }
		s.reset = "spec"
		return s
	}()
	person = spec(
		func(obj runtime.Object) field.ErrorList { return validation.ValidatePerson(obj.(*moirai.Person)) },
		func(obj, old runtime.Object) field.ErrorList {
			return validation.ValidatePersonUpdate(obj.(*moirai.Person), old.(*moirai.Person))
		})
	team = spec(
		func(obj runtime.Object) field.ErrorList { return validation.ValidateTeam(obj.(*moirai.Team)) },
		func(obj, old runtime.Object) field.ErrorList {
			return validation.ValidateTeamUpdate(obj.(*moirai.Team), old.(*moirai.Team))
		})
	creditPolicy = spec(
		func(obj runtime.Object) field.ErrorList {
			return validation.ValidateCreditPolicy(obj.(*moirai.CreditPolicy))
		},
		func(obj, old runtime.Object) field.ErrorList {
			return validation.ValidateCreditPolicyUpdate(obj.(*moirai.CreditPolicy), old.(*moirai.CreditPolicy))
		})
)

func newStore(optsGetter generic.RESTOptionsGetter, resource, singular string, s strategy, newFunc, newListFunc func() runtime.Object) (*genericregistry.Store, error) {
	store := &genericregistry.Store{
		NewFunc:                   newFunc,
		NewListFunc:               newListFunc,
		DefaultQualifiedResource:  moirai.Resource(resource),
		SingularQualifiedResource: moirai.Resource(singular),
		CreateStrategy:            s,
		UpdateStrategy:            s,
		DeleteStrategy:            s,
		ResetFieldsStrategy:       s,
		TableConvertor:            rest.NewDefaultTableConvertor(moirai.Resource(resource)),
	}
	return store, store.CompleteWithOptions(&generic.StoreOptions{RESTOptions: optsGetter})
}

// NewStorage returns the storage of the Moirai resources enabled says are served, by resource
// path. A store starts its watch cache when it is made, so only served resources get one.
func NewStorage(optsGetter generic.RESTOptionsGetter, enabled func(resource string) bool) (map[string]rest.Storage, error) {
	out := map[string]rest.Storage{}
	if enabled("projects") {
		projects, err := newStore(optsGetter, "projects", "project", projectSpec,
			func() runtime.Object { return &moirai.Project{} }, func() runtime.Object { return &moirai.ProjectList{} })
		if err != nil {
			return nil, err
		}
		status := *projects
		status.UpdateStrategy = projectStatus
		status.ResetFieldsStrategy = projectStatus
		out["projects"] = &REST{projects}
		out["projects/status"] = &StatusREST{store: &status}
	}
	for _, k := range []struct {
		resource, singular string
		s                  strategy
		newFunc, newList   func() runtime.Object
	}{
		{"people", "person", person, func() runtime.Object { return &moirai.Person{} }, func() runtime.Object { return &moirai.PersonList{} }},
		{"teams", "team", team, func() runtime.Object { return &moirai.Team{} }, func() runtime.Object { return &moirai.TeamList{} }},
		{"creditpolicies", "creditpolicy", creditPolicy, func() runtime.Object { return &moirai.CreditPolicy{} }, func() runtime.Object { return &moirai.CreditPolicyList{} }},
	} {
		if !enabled(k.resource) {
			continue
		}
		store, err := newStore(optsGetter, k.resource, k.singular, k.s, k.newFunc, k.newList)
		if err != nil {
			return nil, err
		}
		out[k.resource] = &REST{store}
	}
	return out, nil
}

// REST stores one Moirai resource.
type REST struct {
	*genericregistry.Store
}

// StatusREST stores the status of projects.
type StatusREST struct {
	store *genericregistry.Store
}

func (r *StatusREST) New() runtime.Object { return &moirai.Project{} }

func (r *StatusREST) Destroy() {}

func (r *StatusREST) Get(ctx context.Context, name string, options *metav1.GetOptions) (runtime.Object, error) {
	return r.store.Get(ctx, name, options)
}

func (r *StatusREST) Update(ctx context.Context, name string, objInfo rest.UpdatedObjectInfo, createValidation rest.ValidateObjectFunc, updateValidation rest.ValidateObjectUpdateFunc, forceAllowCreate bool, options *metav1.UpdateOptions) (runtime.Object, bool, error) {
	return r.store.Update(ctx, name, objInfo, createValidation, updateValidation, false, options)
}

func (r *StatusREST) GetResetFields() map[fieldpath.APIVersion]*fieldpath.Set {
	return r.store.GetResetFields()
}

func (r *StatusREST) ConvertToTable(ctx context.Context, object runtime.Object, tableOptions runtime.Object) (*metav1.Table, error) {
	return r.store.ConvertToTable(ctx, object, tableOptions)
}
