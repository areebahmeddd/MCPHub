package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"golang.org/x/net/netutil"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/controller"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
	"github.com/areebahmeddd/superbox/internal/probe"
	"github.com/areebahmeddd/superbox/internal/token"
	"github.com/areebahmeddd/superbox/internal/version"
)

// The chart's ports, volume and RBAC rule name the same values.
const (
	tokenAddress   = ":8443"
	metricsAddress = ":8080"
	healthAddress  = ":8081"

	certFile = "/tls/tls.crt"
	keyFile  = "/tls/tls.key"

	keySecret = "superboxd-keys"

	// Any box may connect. Together these limits keep what callers can hold in memory well below
	// the chart's limit, without which one box could stop superboxd.
	maxCallers  = 1000
	maxScrapers = 50
	maxHeader   = 16 << 10
)

type options struct {
	issuer, audience, namespace   string
	namespaces                    []string
	httpListen                    string
	keyLifetime                   time.Duration
	probeImage, beacon            string
	timeout, settle               time.Duration
	concurrency                   int
	outside                       box.Outside
	spiffeSocket                  string
	spiffeDomain                  spiffeid.TrustDomain
	spiffePathPrefix, spiffeLabel string
}

func parseFlags() (options, error) {
	o := options{outside: box.DefaultOutside, namespace: os.Getenv("POD_NAMESPACE")}
	var namespaces string
	flag.StringVar(&o.issuer, "issuer", "", "URL that resources know this service by (required, https)")
	flag.StringVar(&o.audience, "audience", "superbox", "audience of the service account tokens that boxes present")
	flag.StringVar(&namespaces, "namespaces", "", "comma-separated namespaces that hold boxes (required)")
	flag.StringVar(&o.httpListen, "http-listen", "", "address of a second token service without TLS, for callers in the cluster that cannot trust a private CA (empty turns it off)")
	flag.DurationVar(&o.keyLifetime, "key-lifetime", 30*24*time.Hour, "age at which signing keys are replaced")
	flag.StringVar(&o.probeImage, "probe-image", version.ProbeImage(), "image of the probe")
	flag.StringVar(&o.beacon, "beacon", "", "host:port of the beacon Service (required)")
	flag.DurationVar(&o.timeout, "probe-timeout", 3*time.Second, "time allowed for each connection attempt")
	flag.DurationVar(&o.settle, "settle", 10*time.Second, "time a configuration must stay unchanged before it is tested")
	flag.IntVar(&o.concurrency, "concurrency", 30, "number of boxes tested at once")
	flag.StringVar(&o.outside.IPv4, "outside-ipv4", o.outside.IPv4, "public IPv4 address serving TLS (empty skips the check)")
	flag.StringVar(&o.outside.IPv6, "outside-ipv6", o.outside.IPv6, "public IPv6 address serving TLS (empty skips the check)")
	flag.StringVar(&o.outside.Host, "outside-host", o.outside.Host, "name on the certificate of the public addresses")
	flag.StringVar(&o.outside.DNS, "outside-dns", o.outside.DNS, "public name server (empty skips the check)")
	flag.StringVar(&o.outside.Name, "outside-name", o.outside.Name, "public name to resolve")
	flag.StringVar(&o.spiffeSocket, "spiffe-socket", "", "SPIFFE Workload API address, such as unix:///spiffe/agent.sock (empty turns SPIFFE off)")
	flag.TextVar(&o.spiffeDomain, "spiffe-trust-domain", o.spiffeDomain, "SPIFFE trust domain of this cluster (required with -spiffe-socket)")
	flag.StringVar(&o.spiffePathPrefix, "spiffe-path-prefix", "/openshell/sandbox/", "SPIFFE ID path before the sandbox ID")
	flag.StringVar(&o.spiffeLabel, "spiffe-pod-label", "openshell.ai/boundary-pair", "pod label that holds the sandbox ID")
	flag.Parse()

	for ns := range strings.SplitSeq(namespaces, ",") {
		if ns = strings.TrimSpace(ns); ns != "" {
			o.namespaces = append(o.namespaces, ns)
		}
	}

	switch {
	case flag.NArg() > 0:
		return o, fmt.Errorf("unexpected argument %q", flag.Arg(0))
	case !strings.HasPrefix(o.issuer, "https://"):
		return o, errors.New("-issuer must be an https URL")
	case len(o.namespaces) == 0:
		return o, errors.New("-namespaces is required")
	case o.beacon == "":
		return o, errors.New("-beacon is required")
	case o.timeout <= 0 || o.concurrency < 1:
		return o, errors.New("-probe-timeout and -concurrency must be more than 0")
	case o.spiffeSocket != "" && o.spiffeDomain.IsZero():
		return o, errors.New("-spiffe-trust-domain is required")
	case o.namespace == "":
		return o, errors.New("POD_NAMESPACE is not set")
	}

	return o, o.outside.Validate()
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	ctrl.SetLogger(logr.FromSlogHandler(log.Handler()))
	klog.SetSlogLogger(log)

	o, err := parseFlags()
	if err != nil {
		fmt.Fprintln(os.Stderr, "superboxd:", err)
		os.Exit(2)
	}
	if err := run(ctrl.SetupSignalHandler(), o); err != nil {
		log.Error("superboxd stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	slog.InfoContext(ctx, "starting superboxd", "version", version.Version(), "namespaces", o.namespaces, "issuer", o.issuer)
	config, err := rest.InClusterConfig()
	if err != nil {
		return err
	}

	// The API server shares its capacity out fairly. The client's own limit of a few requests per
	// second would let one busy box hold up all the others.
	config.QPS = -1

	ca, err := os.ReadFile(config.CAFile)
	if err != nil {
		return err
	}

	resolver, err := probe.SystemResolver()
	if err != nil {
		return err
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}

	store, err := keys.Open(ctx, clientset.CoreV1().Secrets(o.namespace), keySecret, o.keyLifetime)
	if err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}

	mgr, err := newManager(ctx, config, o)
	if err != nil {
		return err
	}

	reconciler := &controller.Reconciler{
		Client:   mgr.GetClient(),
		Live:     mgr.GetAPIReader(),
		Prober:   &kube.Prober{Client: clientset, Config: config, Image: o.probeImage},
		Keys:     store,
		Events:   mgr.GetEventRecorder("superboxd"),
		Issuer:   o.issuer,
		Audience: o.audience,
		Cluster: kube.Cluster{
			APIServer: strings.TrimPrefix(config.Host, "https://"),
			CA:        string(ca),
			Beacon:    o.beacon,
			Resolver:  resolver,
		},
		Outside: o.outside,
		Timeout: o.timeout,
		Settle:  o.settle,
	}

	if err := reconciler.SetupWithManager(mgr, o.concurrency); err != nil {
		return err
	}

	if err := (&controller.PolicyReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return err
	}

	metrics.Registry.MustRegister(controller.WallCollector{Client: mgr.GetClient()})

	authenticator := &token.Authenticator{Client: mgr.GetClient(), Namespaces: o.namespaces, Audience: o.audience}
	if o.spiffeSocket != "" {
		authenticator.SPIFFE = &token.SPIFFE{
			Socket:      o.spiffeSocket,
			Audience:    o.issuer,
			TrustDomain: o.spiffeDomain,
			PathPrefix:  o.spiffePathPrefix,
			PodLabel:    o.spiffeLabel,
		}
		if err := mgr.Add(authenticator.SPIFFE); err != nil {
			return err
		}
	}

	issuer := &token.Issuer{URL: o.issuer, Client: mgr.GetClient(), Authenticator: authenticator, Keys: store}
	runnables, err := tokenServers(ctx, o, issuer.Handler())
	if err != nil {
		return err
	}

	scrapes := http.NewServeMux()
	scrapes.Handle("GET /metrics", promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{ErrorHandling: promhttp.HTTPErrorOnError}))
	metricsServer, err := listen(ctx, "metrics", metricsAddress, maxScrapers, scrapes)
	if err != nil {
		return err
	}
	runnables = append(runnables, metricsServer)

	for _, r := range append(runnables, store) {
		if err := mgr.Add(r); err != nil {
			return err
		}
	}

	return mgr.Start(ctx)
}

func newManager(ctx context.Context, config *rest.Config, o options) (ctrl.Manager, error) {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))

	namespaces := make(map[string]cache.Config, len(o.namespaces))
	for _, ns := range o.namespaces {
		namespaces[ns] = cache.Config{}
	}

	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:                        scheme,
		Cache:                         cache.Options{DefaultNamespaces: namespaces},
		Metrics:                       metricsserver.Options{BindAddress: "0"}, // off, because run serves them
		HealthProbeBindAddress:        healthAddress,
		LeaderElection:                true,
		LeaderElectionID:              "superboxd",
		LeaderElectionNamespace:       o.namespace,
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		return nil, err
	}

	// Replicas that are not the leader run no controller, so ask for everything the token service
	// reads. A replica is ready once all of it has arrived.
	for _, obj := range []client.Object{&corev1.Pod{}, &networkingv1.NetworkPolicy{}, &v1alpha1.BoxPolicy{}, &v1alpha1.BoxReport{}} {
		if _, err := mgr.GetCache().GetInformer(ctx, obj, cache.BlockUntilSynced(false)); err != nil {
			return nil, err
		}
	}

	ready := func(r *http.Request) error {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			return errors.New("cache is not filled yet")
		}
		return nil
	}

	return mgr, errors.Join(mgr.AddHealthzCheck("ping", healthz.Ping), mgr.AddReadyzCheck("cache", ready))
}

func tokenServers(ctx context.Context, o options, handler http.Handler) ([]manager.Runnable, error) {
	certs, err := certwatcher.New(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", tokenAddress)
	if err != nil {
		return nil, err
	}
	listener = tls.NewListener(netutil.LimitListener(listener, maxCallers), &tls.Config{
		GetCertificate: certs.GetCertificate,
		MinVersion:     tls.VersionTLS12,
		// HTTP/2 would allow hundreds of requests on each connection.
		NextProtos: []string{"http/1.1"},
	})
	runnables := []manager.Runnable{certs, server("token", listener, handler)}
	if o.httpListen != "" {
		plain, err := listen(ctx, "token-http", o.httpListen, maxCallers, handler)
		if err != nil {
			return nil, err
		}
		runnables = append(runnables, plain)
	}
	return runnables, nil
}

func listen(ctx context.Context, name, address string, connections int, handler http.Handler) (*manager.Server, error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return server(name, netutil.LimitListener(listener, connections), handler), nil
}

func server(name string, listener net.Listener, handler http.Handler) *manager.Server {
	return &manager.Server{
		Name:     name,
		Listener: listener,
		Server: &http.Server{
			Handler:           handler,
			ErrorLog:          slog.NewLogLogger(hangupFilter{slog.Default().Handler()}, slog.LevelWarn),
			MaxHeaderBytes:    maxHeader,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       90 * time.Second,
		},
	}
}
