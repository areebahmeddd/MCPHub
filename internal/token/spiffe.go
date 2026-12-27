package token

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/jwtsvid"
	"github.com/spiffe/go-spiffe/v2/workloadapi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type SPIFFE struct {
	Socket      string
	Audience    string
	TrustDomain spiffeid.TrustDomain
	PathPrefix  string
	PodLabel    string

	bundles atomic.Pointer[jwtbundle.Set]
}

// Start does without the library's own bundle source, because creating one waits for the Workload
// API. An outage there must not hold up everyone who does not use SPIFFE.
func (s *SPIFFE) Start(ctx context.Context) error {
	for {
		err := workloadapi.WatchJWTBundles(ctx, bundleWatcher{ctx, s}, workloadapi.WithAddr(s.Socket))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(10 * time.Second):
			slog.WarnContext(ctx, "watching the SPIFFE trust bundles again", "error", err)
		}
	}
}

func (s *SPIFFE) NeedLeaderElection() bool { return false }

type bundleWatcher struct {
	ctx context.Context // the library passes none to the callbacks
	s   *SPIFFE
}

func (w bundleWatcher) OnJWTBundlesUpdate(bundles *jwtbundle.Set) { w.s.bundles.Store(bundles) }

func (w bundleWatcher) OnJWTBundlesWatchError(err error) {
	if w.ctx.Err() == nil {
		slog.WarnContext(w.ctx, "no trust bundle from the SPIFFE Workload API", "socket", w.s.Socket, "error", err)
	}
}

func (s *SPIFFE) authenticate(ctx context.Context, c client.Reader, raw string) (caller, error) {
	bundles := s.bundles.Load()
	if bundles == nil {
		return caller{}, errors.New("no trust bundle from the SPIFFE Workload API yet")
	}
	svid, err := jwtsvid.ParseAndValidate(raw, bundles, []string{s.Audience})
	if err != nil {
		return caller{}, fmt.Errorf("%w: %w", errCaller, err)
	}
	// The bundles include those of federated domains, whose sandboxes are not in this cluster.
	if !svid.ID.MemberOf(s.TrustDomain) {
		return caller{}, fmt.Errorf("%w: %s is from another trust domain", errCaller, svid.ID)
	}
	id, ok := strings.CutPrefix(svid.ID.Path(), s.PathPrefix)
	if !ok || id == "" || len(validation.IsValidLabelValue(id)) > 0 {
		return caller{}, fmt.Errorf("%w: %s does not name a sandbox", errCaller, svid.ID)
	}
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.MatchingLabels{s.PodLabel: id}); err != nil {
		return caller{}, err
	}
	return caller{id: svid.ID.String(), pods: pods.Items}, nil
}
