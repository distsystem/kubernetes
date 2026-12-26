// Package moirai holds kube-controller-manager's Moirai controllers: the project controller
// records who holds which role on each project and where the tree is broken; the person
// controller makes each person's own namespace; the class controller makes a PriorityClass per
// service class. Each writes with server-side apply under its own field manager.
package moirai

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/klog/v2"
)

// resync re-applies everything this often, repairing what someone else changed.
const resync = 10 * time.Minute

// loop runs sync for each queued key; informer events queue keys through key.
type loop struct {
	name   string
	queue  workqueue.TypedRateLimitingInterface[string]
	synced []cache.InformerSynced
	sync   func(ctx context.Context, key string) error
}

func newLoop(name string, sync func(context.Context, string) error) *loop {
	return &loop{
		name:  name,
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(workqueue.DefaultTypedControllerRateLimiter[string](), workqueue.TypedRateLimitingQueueConfig[string]{Name: name}),
		sync:  sync,
	}
}

// watch queues key(obj) on each change of informer's objects.
func (l *loop) watch(informer cache.SharedIndexInformer, key func(obj any) string) {
	enqueue := func(obj any) {
		if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
			obj = tombstone.Obj
		}
		if k := key(obj); k != "" {
			l.queue.Add(k)
		}
	}
	// AddEventHandler fails only on a stopped informer, and these start later.
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    enqueue,
		UpdateFunc: func(_, obj any) { enqueue(obj) },
		DeleteFunc: enqueue,
	})
	l.synced = append(l.synced, informer.HasSynced)
}

// run works the queue until ctx ends; all, when set, queues every key every resync period.
func (l *loop) run(ctx context.Context, all func() []string) {
	defer l.queue.ShutDown()
	logger := klog.FromContext(ctx).WithName(l.name)
	if !cache.WaitForNamedCacheSyncWithContext(ctx, l.synced...) {
		return
	}
	go wait.UntilWithContext(ctx, func(context.Context) {
		for _, k := range all() {
			l.queue.Add(k)
		}
	}, resync)
	go wait.UntilWithContext(ctx, func(ctx context.Context) {
		for {
			key, quit := l.queue.Get()
			if quit {
				return
			}
			if err := l.sync(ctx, key); err != nil {
				logger.Error(err, "Sync failed", "key", key)
				l.queue.AddRateLimited(key)
			} else {
				l.queue.Forget(key)
			}
			l.queue.Done(key)
		}
	}, time.Second)
	<-ctx.Done()
}
