// Package server wires the artifactsd HTTP server: the http.Server, the route
// mux, the middleware stack, TLS, and graceful shutdown (design/01 §2-3).
package server

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jdelic/artifactsd/internal/clientip"
	"github.com/jdelic/artifactsd/internal/policy"

	"github.com/jdelic/artifactsd/internal/admin"
	"github.com/jdelic/artifactsd/internal/api"
	"github.com/jdelic/artifactsd/internal/audit"
	"github.com/jdelic/artifactsd/internal/auth"
	"github.com/jdelic/artifactsd/internal/blob"
	"github.com/jdelic/artifactsd/internal/config"
	"github.com/jdelic/artifactsd/internal/janitor"
	"github.com/jdelic/artifactsd/internal/notify"
	"github.com/jdelic/artifactsd/internal/ratelimit"
	"github.com/jdelic/artifactsd/internal/serve"
	"github.com/jdelic/artifactsd/internal/session"
	"github.com/jdelic/artifactsd/internal/store"
	"github.com/jdelic/artifactsd/internal/uploadrequest"
)

// shutdownGrace is how long in-flight requests get to drain on shutdown.
const shutdownGrace = 25 * time.Second

// Options configures a Server.
type Options struct {
	Config *config.Config
	Logger *slog.Logger
	Access *audit.AccessLogger
	DB     *store.DB
	// Store and Blob enable the management API. When Store is nil the API route
	// group remains a stub (used by lightweight server tests).
	Store *store.Store
	Blob  blob.Store
	// Handler overrides the default route mux (mainly for tests). When nil, the
	// default handler (health endpoints + route-group stubs) wrapped in the
	// middleware stack is used.
	Handler http.Handler
	// OIDCCache overrides the OIDC provider cache (tests inject one with a mock
	// issuer's HTTP client). When nil a default cache is created.
	OIDCCache *auth.OIDCProviderCache
}

// Server is the artifactsd HTTP server.
type Server struct {
	cfg       *config.Config
	log       *slog.Logger
	access    *audit.AccessLogger
	db        *store.DB
	store     *store.Store
	audit     *audit.Recorder
	limiter   *ratelimit.Limiter
	proxies   *clientip.Resolver
	http      *http.Server
	api       *api.Handler
	serve     *serve.Handler
	adminUI   *admin.Handler
	uploadReq *uploadrequest.Handler
	janitor   *janitor.Janitor

	oidcCache *auth.OIDCProviderCache
	session   *session.Manager
	viewer    *session.Manager // viewer sessions for OIDC-protected objects
	// adminBasicHash is the argon2id hash for the basic admin fallback (hashed
	// from a cleartext password at startup if only the cleartext was provided).
	adminBasicHash string

	oidcLoginOnce sync.Once
	oidcLogin     *auth.OIDCLogin
	oidcLoginErr  error
}

// New builds a Server. The HTTP handler is the provided Handler, or the default
// mux wrapped in the middleware stack.
func New(opts Options) *Server { //nolint:gocritic // Options is built once at construction
	s := &Server{
		cfg:       opts.Config,
		log:       opts.Logger,
		access:    opts.Access,
		db:        opts.DB,
		limiter:   ratelimit.New(opts.Config.Limits.AuthFailMax, opts.Config.Limits.AuthFailWindow),
		oidcCache: opts.OIDCCache,
	}
	// Entries were validated at startup (config.Validate); a parse error here
	// can only come from a hand-built Config and fails closed (trust nothing).
	if r, err := clientip.New(opts.Config.Server.EffectiveTrustedProxies()); err == nil {
		s.proxies = r
	} else if opts.Logger != nil {
		opts.Logger.Error("invalid trusted proxies; forwarded headers ignored", "error", err)
	}
	if s.oidcCache == nil {
		s.oidcCache = auth.NewOIDCProviderCache(nil).
			WithAllowedIssuers(opts.Config.EffectiveOIDCIssuers()).
			WithLogger(opts.Logger)
	}
	s.initAdminAuth()
	if opts.Store != nil {
		s.store = opts.Store
		s.audit = audit.NewRecorder(opts.Store.AuditSink(), opts.Logger)
		s.janitor = janitor.New(janitor.Deps{
			Store: opts.Store, Blob: opts.Blob, Logger: opts.Logger,
			Audit:     audit.NewRecorder(opts.Store.AuditSink(), opts.Logger),
			BatchSize: opts.Config.Limits.JanitorBatchSize,
			UploadTTL: opts.Config.Limits.UploadTTL,
		})
		s.api = api.New(api.Deps{
			Store:   opts.Store,
			Blob:    opts.Blob,
			Config:  opts.Config,
			Audit:   audit.NewRecorder(opts.Store.AuditSink(), opts.Logger),
			Authn:   auth.NewAuthenticator(opts.Store.AuthTokenSource()).WithBootstrapToken(opts.Config.Bootstrap.Token),
			Cleaner: s.janitor,
			Logger:  opts.Logger,
			BaseURL: opts.Config.Server.BaseURL,
		})
		s.serve = serve.New(serve.Deps{
			Store:       opts.Store,
			Blob:        opts.Blob,
			Config:      opts.Config,
			Audit:       audit.NewRecorder(opts.Store.AuditSink(), opts.Logger),
			OIDC:        s.oidcCache,
			Logger:      opts.Logger,
			Viewer:      s.viewer,
			ViewerLogin: viewerLogin(opts.Config),
		})
		s.adminUI = admin.New(admin.Deps{
			Store:   opts.Store,
			Blob:    opts.Blob,
			Config:  opts.Config,
			Audit:   audit.NewRecorder(opts.Store.AuditSink(), opts.Logger),
			Cleaner: s.janitor,
			Session: s.session,
			Logger:  opts.Logger,
		})
		s.uploadReq = uploadrequest.New(uploadrequest.Deps{
			Store:    opts.Store,
			Blob:     opts.Blob,
			Config:   opts.Config,
			Audit:    audit.NewRecorder(opts.Store.AuditSink(), opts.Logger),
			Logger:   opts.Logger,
			BaseURL:  opts.Config.Server.BaseURL,
			Proxies:  s.proxies,
			Notifier: newNotifier(opts.Config, opts.Logger),
		})
	}
	handler := opts.Handler
	if handler == nil {
		handler = s.Middleware(s.routes())
	}
	s.http = &http.Server{
		Addr:              opts.Config.Server.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return s
}

// Run starts the listener and blocks until ctx is canceled (e.g. SIGINT/
// SIGTERM), then gracefully drains in-flight requests. The TLS configuration is
// applied per config (design/06 §6).
func (s *Server) Run(ctx context.Context) error {
	if s.janitor != nil {
		go func() {
			// Startup reconcile (design/08 §5) runs once, in the background, before
			// the regular ticker loop — it must not delay /healthz becoming ready.
			if _, err := s.janitor.Reconcile(ctx); err != nil {
				s.log.Error("janitor: startup reconcile failed", "error", err)
			}
			s.janitor.Loop(ctx, s.cfg.Limits.JanitorInterval)
		}()
	}

	s.logAdminMode()
	s.logProxyMode()

	errCh := make(chan error, 1)
	go func() {
		s.log.Info("http server listening",
			"addr", s.http.Addr, "tls", string(s.cfg.TLS.Mode), "base_url", s.cfg.Server.BaseURL)
		errCh <- s.listenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		return s.shutdown()
	}
}

// shutdown drains in-flight requests within the grace period, then closes the DB.
func (s *Server) shutdown() error {
	s.log.Info("shutting down", "grace", shutdownGrace.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()

	err := s.http.Shutdown(shutdownCtx)
	if err != nil {
		s.log.Error("graceful shutdown timed out; forcing close", "error", err)
		_ = s.http.Close()
	}
	if s.db != nil {
		if cerr := s.db.Close(); cerr != nil {
			s.log.Error("closing database", "error", cerr)
		}
	}
	s.log.Info("shutdown complete")
	return err
}

// Addr returns the configured listen address.
func (s *Server) Addr() string { return s.http.Addr }

// Handler returns the server's composed HTTP handler (middleware stack wrapping
// the route mux). Exposed for in-process integration tests (httptest) so they
// exercise the full wiring without binding the configured listener.
func (s *Server) Handler() http.Handler { return s.http.Handler }

// viewerLogin describes the server's OIDC client for object access, or nil
// when OIDC login is not configured (then objects never redirect to it).
func viewerLogin(cfg *config.Config) *policy.ViewerLogin {
	if cfg.OIDC.Issuer == "" || cfg.OIDC.ClientID == "" {
		return nil
	}
	return &policy.ViewerLogin{Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, GroupClaim: cfg.Admin.GroupClaim}
}

// newNotifier returns the background email dispatcher for upload-request
// notifications, or nil when no SMTP server is configured (design/15 §12).
// A nil *notify.Dispatcher must not reach the interface, so it is typed here.
func newNotifier(cfg *config.Config, logger *slog.Logger) uploadrequest.Notifier {
	if !cfg.SMTP.Enabled() {
		return nil
	}
	helo := "localhost"
	if u, err := url.Parse(cfg.Server.BaseURL); err == nil && u.Hostname() != "" {
		helo = u.Hostname()
	}
	return notify.NewDispatcher(notify.NewMailer(cfg.SMTP, helo), logger)
}
