package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"dumpstore/internal/ansible"
	"dumpstore/internal/api"
	"dumpstore/internal/auth"
	"dumpstore/internal/autosnap"
	"dumpstore/internal/broker"
	"dumpstore/internal/jobs"
	"dumpstore/internal/logging"
	otelx "dumpstore/internal/otel"
	"dumpstore/internal/platform"
	"dumpstore/internal/replication"
	"dumpstore/internal/scheduler"
	"dumpstore/internal/schema"
	"dumpstore/internal/scrub"
)

// version is overridden at build time via:
//
//	go build -ldflags "-X main.version=v1.2.3"
var version = "dev"

func main() {
	var (
		addr        = flag.String("addr", ":8080", "Listen address (used when --tls is not set; forced to 127.0.0.1:8080 until a password is set)")
		baseDir     = flag.String("dir", "", "Base directory (contains playbooks/ and static/); defaults to executable location")
		debug       = flag.Bool("debug", false, "Enable debug log level")
		showVersion = flag.Bool("version", false, "Print version and exit")
		configPath  = flag.String("config", platform.ConfigDir(runtime.GOOS)+"/dumpstore.conf", "Config file path")
		stateDir    = flag.String("state-dir", platform.StateDir(runtime.GOOS), "State directory (job records, replication tasks); `make dev` points it into the repo")
		setPassword = flag.Bool("set-password", false, "Set admin password and exit")
		logStdout   = flag.Bool("log-stdout", true, "Write logs to stdout (journald/logfile); disable when shipping logs via OTLP only")
		tlsFlag     = flag.Bool("tls", false, "Enable HTTPS (requires tls_cert_path and tls_key_path in config)")
		tlsPort     = flag.String("tls-port", "443", "HTTPS listen port")
		httpPort    = flag.String("http-port", "80", "HTTP listen port for redirect to HTTPS (used when --tls is set)")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		os.Exit(0)
	}

	if *setPassword {
		if err := auth.SetPassword(*configPath); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	// Single-producer logging: slog feeds the OTEL log pipeline, whose journald
	// exporter reproduces the classic format (syslog <N> priority prefixes under
	// systemd, see internal/logging). When OTEL_EXPORTER_OTLP_* is set, the same
	// records are additionally exported over OTLP and the trace provider is
	// installed (no-op otherwise). The meter provider always runs: it serves
	// /metrics and, with OTLP configured, pushes the same instruments. -log-stdout=false drops the local branch
	// for OTLP-only setups.
	var logOut io.Writer = os.Stdout
	if !*logStdout {
		if !otelx.Enabled() {
			// Explicit choice is respected, but a server with no log sink at
			// all is almost certainly a misconfiguration — say so while we
			// still can.
			fmt.Fprintln(os.Stderr, "warning: -log-stdout=false with no OTLP endpoint configured — all logs will be discarded")
		}
		logOut = nil
	}
	otelProviders, err := otelx.Init(context.Background(), version, logOut)
	if err != nil {
		slog.SetDefault(slog.New(logging.NewJournalHandler(os.Stdout, &slog.HandlerOptions{Level: level})))
		slog.Error("otel init failed — continuing with journald-only logging", "err", err)
	} else {
		slog.SetDefault(slog.New(logging.NewAppHandler(otelProviders.Logs, level)))
		defer otelProviders.Shutdown(context.Background()) //nolint:errcheck
	}

	if *baseDir == "" {
		exe, err := os.Executable()
		if err != nil {
			slog.Error("cannot resolve executable path", "err", err)
			os.Exit(1)
		}
		*baseDir = filepath.Dir(exe)
	}

	if err := checkDeps(*baseDir); err != nil {
		slog.Error("dependency check failed", "err", err)
		os.Exit(1)
	}

	if err := schema.WriteVarsFile(filepath.Join(*baseDir, "playbooks")); err != nil {
		slog.Error("failed to write Ansible vars file", "err", err)
		os.Exit(1)
	}

	cfg, err := auth.LoadConfig(*configPath)
	if err != nil {
		slog.Error("failed to load config", "err", err)
		os.Exit(1)
	}
	if cfg.ACMEEnabled {
		if _, err := exec.LookPath("lego"); err != nil {
			slog.Warn("lego not found in PATH — ACME cert issuance/renewal will fail")
		}
	}
	if cfg.PasswordHash == "" {
		slog.Warn("no password configured — binding to loopback only; run with --set-password to configure authentication")
		*addr = "127.0.0.1:8080"
	}
	store := auth.NewSessionStore(cfg.SessionTTL.Duration)
	rl := auth.NewRateLimiter(cfg.TrustedProxies)

	runner := ansible.NewRunner(*baseDir)

	b := broker.New()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	broker.StartPoller(ctx, b)

	jobMgr, err := jobs.NewManager(*stateDir, func(j jobs.Job) {
		b.PublishNoCache("jobs.update", j)
	})
	if err != nil {
		slog.Error("failed to initialise job manager", "err", err)
		os.Exit(1)
	}

	sched := scheduler.New()
	replStore, err := replication.NewStore(*stateDir)
	if err != nil {
		slog.Error("failed to initialise replication store", "err", err)
		os.Exit(1)
	}
	replRunner := replication.NewRunner(replStore, sched, jobMgr, b)
	if err := replRunner.LoadAndRegisterAll(); err != nil {
		slog.Error("failed to register replication tasks", "err", err)
		os.Exit(1)
	}
	autosnapRunner := autosnap.New(sched, b)
	// Pool scrubs run on dumpstore's scheduler (#223), not the OS's job.
	scrubStore, err := scrub.NewStore(*stateDir)
	if err != nil {
		slog.Error("failed to initialise scrub schedule store", "err", err)
		os.Exit(1)
	}
	scrubRunner := scrub.NewRunner(scrubStore, sched)
	scrubRunner.LoadAndRegisterAll()
	// Only register tasks if the OS daemon isn't already managing snapshots.
	// Takeover (POST /api/v1/auto-snapshot/takeover) disables the daemon and
	// calls Register at runtime; release reverses that.
	if status := autosnap.DetectStatus(); !status.OSDaemonActive {
		if err := autosnapRunner.Register(); err != nil {
			slog.Error("failed to register autosnap tasks", "err", err)
		} else {
			slog.Info("autosnap: scheduler registered — dumpstore is managing com.sun:auto-snapshot:* execution",
				"buckets", "frequent,hourly,daily,weekly,monthly")
		}
	} else {
		slog.Warn("autosnap: OS daemon active — dumpstore scheduler not registered until takeover",
			"daemon", status.OSDaemon)
	}

	sched.Start(ctx)
	defer sched.Stop()

	apiHandler := api.NewHandler(runner, version, b, jobMgr, replRunner, autosnapRunner, scrubRunner, cfg, store, *configPath)
	apiHandler.SetOtelInfo(otelx.Status())
	if otelProviders != nil {
		apiHandler.SetMetricsHandler(otelProviders.MetricsHandler)
	}

	mux := http.NewServeMux()
	reg := api.NewRegistry(mux)
	auth.RegisterRoutes(reg, cfg, store, rl)
	apiHandler.RegisterRoutes(reg)

	staticDir := filepath.Join(*baseDir, "static")
	mux.Handle("/", revalidate(http.FileServer(http.Dir(staticDir))))

	authMW := auth.NewMiddleware(cfg, store)
	// CrossOriginGuard runs before auth: a cross-site write is refused whatever
	// credentials the browser attached (#219).
	handler := logging.RequestLogger(auth.CrossOriginGuard(authMW.Wrap(apiHandler.Operations(mux))))
	if otelx.Enabled() {
		// Outermost so RequestLogger's context carries the span. Static assets
		// and the hours-long SSE stream are not worth a span each.
		handler = otelhttp.NewHandler(handler, "dumpstore", otelhttp.WithFilter(traceRequest))
	}

	if *tlsFlag && cfg.TLSCertPath != "" && cfg.TLSKeyPath != "" {
		// Without a password the TLS listeners stay on loopback too (#192).
		httpsAddr, redirectAddr := tlsAddrs(cfg.PasswordHash == "", *tlsPort, *httpPort)
		srv := newServer(httpsAddr, handler)

		// HTTP redirect server: plain HTTP → HTTPS, only ever to a host the
		// certificate covers or the address the request arrived on (#280).
		certHosts := loadCertHosts(cfg.TLSCertPath)
		redirectSrv := newServer(redirectAddr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
			localAddr := ""
			if local != nil {
				localAddr = local.String()
			}
			host := redirectHost(r.Host, localAddr, certHosts)
			target := redirectTarget(host, *tlsPort, r.URL.RequestURI())
			http.Redirect(w, r, target, http.StatusMovedPermanently)
		}))

		go func() {
			<-ctx.Done()
			slog.Info("dumpstore shutting down")
			srv.Shutdown(context.Background())         //nolint:errcheck
			redirectSrv.Shutdown(context.Background()) //nolint:errcheck
		}()

		go func() {
			if err := redirectSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("redirect server stopped", "err", err)
			}
		}()

		slog.Info("dumpstore starting (TLS)", "https_addr", httpsAddr, "redirect_addr", redirectAddr, "base", *baseDir)
		if err := srv.ListenAndServeTLS(cfg.TLSCertPath, cfg.TLSKeyPath); err != nil && err != http.ErrServerClosed {
			slog.Error("server stopped", "err", err)
			os.Exit(1)
		}
	} else {
		srv := newServer(*addr, handler)

		go func() {
			<-ctx.Done()
			slog.Info("dumpstore shutting down")
			if err := srv.Shutdown(context.Background()); err != nil {
				slog.Error("server shutdown error", "err", err)
			}
		}()

		slog.Info("dumpstore starting", "addr", *addr, "base", *baseDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server stopped", "err", err)
			os.Exit(1)
		}
	}

	// The HTTP listeners are down: terminate background work so no child
	// process outlives us (#226). The scheduler stops first so no new job
	// can be dispatched behind the sweep's back. Linux's systemd unit gets
	// this for free via KillMode=control-group; FreeBSD's rc.d does not, so
	// this is the portable guarantee.
	sched.Stop()
	jobMgr.Shutdown(jobs.ShutdownGracePeriod)
	// Replication records the runs the shutdown interrupted (#281).
	if !replRunner.Wait(5 * time.Second) {
		slog.Warn("replication: not every run recorded its outcome before exit")
	}
}

// newServer returns an http.Server with connection timeouts (#280). Without
// them a client can hold connections open by sending headers byte by byte
// (slowloris) against a listener that runs as root and needs no login to
// reach. ReadHeaderTimeout bounds the request headers, IdleTimeout a
// keep-alive connection between requests. No ReadTimeout or WriteTimeout:
// the SSE stream (/api/v1/events) stays open for as long as the tab does.
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func checkDeps(baseDir string) error {
	for _, bin := range []string{"zfs", "zpool"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("%s not found in PATH (is ZFS installed?): %w", bin, err)
		}
	}
	if _, err := exec.LookPath("ansible-playbook"); err != nil {
		return fmt.Errorf("ansible-playbook not found in PATH: %w", err)
	}
	pbDir := filepath.Join(baseDir, "playbooks")
	if _, err := os.Stat(pbDir); err != nil {
		return fmt.Errorf("playbooks directory not found at %s: %w", pbDir, err)
	}
	staticDir := filepath.Join(baseDir, "static")
	if _, err := os.Stat(staticDir); err != nil {
		return fmt.Errorf("static directory not found at %s: %w", staticDir, err)
	}
	return nil
}

// traceRequest selects the requests that get a server span: API and auth
// endpoints. Static assets are not worth a span each, and the SSE stream
// would produce one span per open browser tab lasting hours.
func traceRequest(r *http.Request) bool {
	if r.URL.Path == "/api/v1/events" {
		return false
	}
	return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/")
}

// tlsAddrs returns the HTTPS and HTTP-redirect listen addresses. With no
// password configured both bind to loopback only, like the plain listener:
// an unconfigured instance must not be reachable from the network (#192).
func tlsAddrs(loopbackOnly bool, tlsPort, httpPort string) (https, redirect string) {
	host := ""
	if loopbackOnly {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, tlsPort), net.JoinHostPort(host, httpPort)
}

// redirectTarget is the HTTPS URL the plain-HTTP listener redirects to: the
// request's host without its HTTP port, plus the TLS port unless it is the
// HTTPS default (a non-default --tls-port used to be dropped, sending
// browsers to :443 where nothing listens).
func redirectTarget(requestHost, tlsPort, requestURI string) string {
	host := requestHost
	if h, _, err := net.SplitHostPort(requestHost); err == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if tlsPort == "443" {
		if strings.Contains(host, ":") { // IPv6 literal
			host = "[" + host + "]"
		}
		return "https://" + host + requestURI
	}
	return "https://" + net.JoinHostPort(host, tlsPort) + requestURI
}

// revalidate makes browsers check static files with the server on every
// load (a cheap 304 when unchanged). Without Cache-Control they may reuse
// cached JS heuristically after an upgrade, so an old pools.js met an API
// that had changed under it: it showed passed:null as FAILED (#236).
func revalidate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
