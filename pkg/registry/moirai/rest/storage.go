// Package rest serves Moirai's API group.
package rest

import (
	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	"k8s.io/apiserver/pkg/registry/generic"
	genericapiserver "k8s.io/apiserver/pkg/server"
	serverstorage "k8s.io/apiserver/pkg/server/storage"
	"k8s.io/kubernetes/pkg/api/legacyscheme"
	"k8s.io/kubernetes/pkg/apis/moirai"
	moiraistorage "k8s.io/kubernetes/pkg/registry/moirai/storage"
)

// StorageProvider serves moirai.dist.systems.
type StorageProvider struct{}

// NewRESTStorage returns the group's storage, with the resources apiResourceConfigSource enables.
func (p StorageProvider) NewRESTStorage(apiResourceConfigSource serverstorage.APIResourceConfigSource, restOptionsGetter generic.RESTOptionsGetter) (genericapiserver.APIGroupInfo, error) {
	apiGroupInfo := genericapiserver.NewDefaultAPIGroupInfo(moirai.GroupName, legacyscheme.Scheme, legacyscheme.ParameterCodec, legacyscheme.Codecs)
	enabled, err := moiraistorage.NewStorage(restOptionsGetter, func(resource string) bool {
		return apiResourceConfigSource.ResourceEnabled(moiraiv1alpha1.SchemeGroupVersion.WithResource(resource))
	})
	if err != nil {
		return genericapiserver.APIGroupInfo{}, err
	}
	if len(enabled) > 0 {
		apiGroupInfo.VersionedResourcesStorageMap[moiraiv1alpha1.SchemeGroupVersion.Version] = enabled
	}
	return apiGroupInfo, nil
}

// GroupName returns the group served.
func (p StorageProvider) GroupName() string {
	return moirai.GroupName
}
