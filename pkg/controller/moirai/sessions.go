package moirai

import (
	"context"
	"time"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/util/wait"
	moiraiinformers "k8s.io/client-go/informers/moirai/v1alpha1"
	clientset "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
	"k8s.io/kubernetes/pkg/moirai/directory"
	"k8s.io/kubernetes/pkg/moirai/k8smeta"
)

// SessionControllerName is the session controller's name.
const SessionControllerName = "moirai-session-controller"

// sweepEvery is how often the session controller sweeps.
const sweepEvery = time.Hour

// SessionController deletes the Secrets of the sessions that have ended, which moiraid no longer
// renews, and of people who hold no role on any project; deleting a session's Secret revokes the
// tokens bound to it.
type SessionController struct {
	client clientset.Interface
	dir    *directory.Directory
	now    func() time.Time
}

// NewSessionController returns a SessionController; the caller starts the informers.
func NewSessionController(client clientset.Interface, informers moiraiinformers.Interface) *SessionController {
	return &SessionController{client: client, dir: directory.New(informers.Projects(), informers.Persons(), informers.Teams()), now: time.Now}
}

// Run sweeps until ctx ends.
func (c *SessionController) Run(ctx context.Context) {
	if !cache.WaitForNamedCacheSyncWithContext(ctx, c.dir.HasSynced) {
		return
	}
	logger := klog.FromContext(ctx).WithName(SessionControllerName)
	wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := c.sweep(ctx); err != nil {
			logger.Error(err, "Sweeping sessions")
		}
	}, sweepEvery)
}

func (c *SessionController) sweep(ctx context.Context) error {
	s, err := c.dir.Snapshot()
	if err != nil {
		return err
	}
	sessions, err := c.client.CoreV1().Secrets(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("type", k8smeta.SessionType).String(),
	})
	if err != nil {
		return err
	}
	for _, secret := range sessions.Items {
		if live(&secret, c.now()) && len(s.Roles.Held(s.Owner(secret.Namespace))) > 0 {
			continue
		}
		if err := c.client.CoreV1().Secrets(secret.Namespace).Delete(ctx, secret.Name, metav1.DeleteOptions{}); ignoreGone(err) != nil {
			return err
		}
	}
	return nil
}

// live reports whether the session of secret has not yet ended at now.
func live(secret *v1.Secret, now time.Time) bool {
	ends, err := time.Parse(time.RFC3339, secret.Annotations[k8smeta.AnnotationExpires])
	return err == nil && ends.After(now)
}
