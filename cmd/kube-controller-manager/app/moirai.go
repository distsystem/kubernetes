package app

import (
	"context"

	moiraiv1alpha1 "k8s.io/api/moirai/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/kubernetes/cmd/kube-controller-manager/names"
	"k8s.io/kubernetes/pkg/controller/moirai"
)

func newMoiraiProjectControllerDescriptor() *ControllerDescriptor {
	return &ControllerDescriptor{name: names.MoiraiProjectController, constructor: newMoiraiProjectController}
}

func newMoiraiPersonControllerDescriptor() *ControllerDescriptor {
	return &ControllerDescriptor{name: names.MoiraiPersonController, constructor: newMoiraiPersonController}
}

func newMoiraiClassControllerDescriptor() *ControllerDescriptor {
	return &ControllerDescriptor{name: names.MoiraiClassController, constructor: newMoiraiClassController}
}

// moiraiClient returns the controller's client, or nil when the cluster does not serve Moirai's
// API, where the Moirai controllers do not run.
func moiraiClient(controllerContext ControllerContext, name string) (clientset.Interface, error) {
	client, err := controllerContext.NewClient(name)
	if err != nil {
		return nil, err
	}
	if _, err := client.Discovery().ServerResourcesForGroupVersion(moiraiv1alpha1.SchemeGroupVersion.String()); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return client, nil
}

func newMoiraiStopperControllerDescriptor() *ControllerDescriptor {
	return &ControllerDescriptor{name: names.MoiraiStopperController, constructor: newMoiraiStopperController}
}

func newMoiraiSessionControllerDescriptor() *ControllerDescriptor {
	return &ControllerDescriptor{name: names.MoiraiSessionController, constructor: newMoiraiSessionController}
}

func newMoiraiStopperController(ctx context.Context, controllerContext ControllerContext, controllerName string) (Controller, error) {
	client, err := moiraiClient(controllerContext, names.MoiraiStopperController)
	if client == nil {
		return nil, err
	}
	c := moirai.NewStopperController(client, controllerContext.InformerFactory.Moirai().V1alpha1(), controllerContext.InformerFactory.Core().V1().Pods())
	return newControllerLoop(c.Run, controllerName), nil
}

func newMoiraiSessionController(ctx context.Context, controllerContext ControllerContext, controllerName string) (Controller, error) {
	client, err := moiraiClient(controllerContext, names.MoiraiSessionController)
	if client == nil {
		return nil, err
	}
	c := moirai.NewSessionController(client, controllerContext.InformerFactory.Moirai().V1alpha1())
	return newControllerLoop(c.Run, controllerName), nil
}

func newMoiraiProjectController(ctx context.Context, controllerContext ControllerContext, controllerName string) (Controller, error) {
	client, err := moiraiClient(controllerContext, names.MoiraiProjectController)
	if client == nil {
		return nil, err
	}
	c := moirai.NewProjectController(client, controllerContext.InformerFactory.Moirai().V1alpha1())
	return newControllerLoop(c.Run, controllerName), nil
}

func newMoiraiPersonController(ctx context.Context, controllerContext ControllerContext, controllerName string) (Controller, error) {
	client, err := moiraiClient(controllerContext, names.MoiraiPersonController)
	if client == nil {
		return nil, err
	}
	c := moirai.NewPersonController(client, controllerContext.InformerFactory.Moirai().V1alpha1())
	return newControllerLoop(c.Run, controllerName), nil
}

func newMoiraiClassController(ctx context.Context, controllerContext ControllerContext, controllerName string) (Controller, error) {
	client, err := moiraiClient(controllerContext, names.MoiraiClassController)
	if client == nil {
		return nil, err
	}
	c := moirai.NewClassController(client, controllerContext.InformerFactory.Moirai().V1alpha1(), controllerContext.InformerFactory.Scheduling().V1().PriorityClasses())
	return newControllerLoop(c.Run, controllerName), nil
}
