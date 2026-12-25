// Package config loads and validates server configuration from command-line
// flags and ARTIFACTSD_* environment variables.
//
// Per operator decision F4/G (design/12), artifactsd has no config file:
// configuration is flags + environment only, following the 12factor
// methodology. Precedence is flags > env > built-in defaults.
package config

import (
	"net"
	"strings"
	"time"

	"github.com/jdelic/artifactsd/internal/clientip"
	"github.com/jdelic/artifactsd/internal/meta"
)

// HostOnly strips an optional :port from a host[:port] string, returning the
// bare host. It is host-comparison's normalizer for admin-origin isolation
// (design/14 §10): a request's Host header and the configured admin host may or
// may not carry a port, and they must compare equal regardless.
func HostOnly(host string) string {
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

// TLSMode selects how the server terminates TLS.
type TLSMode string

const (
	// TLSOff serves plain HTTP (e.g. behind a reverse proxy).
	TLSOff TLSMode = "off"
	// TLSFiles serves HTTPS from a static cert/key pair.
	TLSFiles TLSMode = "files"
	// TLSACME serves HTTPS with automatic Let's Encrypt certificates.
	TLSACME TLSMode = "acme"
)

// Visibility is the default object visibility (the base layer of metadata
// resolution; design/03 §2).
type Visibility string

const (
	// VisibilityPublic serves objects to anyone.
	VisibilityPublic Visibility = "public"
	// VisibilityPrivate requires authentication/authorization to serve.
	VisibilityPrivate Visibility = "private"
)

// Config is the fully-resolved server configuration. It is immutable after
// Load+Validate succeed.
type Config struct {
	Server    Server
	TLS       TLS
	Admin     Admin
	OIDC      OIDC
	Policy    DefaultPolicy
	Limits    Limits
	Bootstrap Bootstrap
	SMTP      SMTP
}

// Server holds core HTTP/server settings.
type Server struct {
	Listen  string
	BaseURL string
	// AdminHost optionally isolates the admin control plane on its own host
	// (design/14 §10, artifactsd-1it). When set to a bare host[:port] (e.g.
	// "admin.example.com"), the admin UI and OIDC login/callback are served ONLY
	// on that host, while public artifacts (/c, /s, robots, sitemap) are served
	// ONLY on the BaseURL host. The admin session cookie is then scoped to a host
	// that artifact JS on the public origin cannot reach, preventing
	// artifact→admin credential theft structurally. Empty (default) keeps the
	// single-domain topology where admin and artifacts share one origin.
	AdminHost   string
	DataDir     string
	AutoMigrate bool
	// TrustedProxies lists the proxy addresses (CIDRs or bare IPs) whose
	// X-Forwarded-For/-Host/-Proto headers are honored (design/06 §6). Requests
	// from any other peer have those headers ignored.
	TrustedProxies []string
	// TrustProxy is the deprecated boolean form: true without TrustedProxies
	// trusts loopback and the private ranges (clientip.DeprecatedTrustProxyDefaults).
	TrustProxy bool
	LogLevel   string
	// LogFullURLs logs request URLs verbatim: capability ids unredacted and
	// query strings included (design/12 §5).
	LogFullURLs bool
}

// EffectiveTrustedProxies returns the trusted proxy list in effect: the
// explicit TrustedProxies when set, else the deprecated --trust-proxy defaults
// when that is true, else none.
func (s *Server) EffectiveTrustedProxies() []string {
	if len(s.TrustedProxies) > 0 {
		return s.TrustedProxies
	}
	if s.TrustProxy {
		return clientip.DeprecatedTrustProxyDefaults
	}
	return nil
}

// AdminBaseURL returns the external base URL of the admin control plane: the
// BaseURL with its host replaced by AdminHost when host isolation is enabled,
// or BaseURL itself in the single-domain topology. It is used to default the
// OIDC redirect URL onto the admin host (design/14 §10).
func (s *Server) AdminBaseURL() string {
	if s.AdminHost == "" {
		return s.BaseURL
	}
	scheme := "https"
	if strings.HasPrefix(s.BaseURL, "http://") {
		scheme = "http"
	}
	return scheme + "://" + s.AdminHost
}

// TLS holds TLS termination settings (decision D4).
type TLS struct {
	Mode         TLSMode
	CertFile     string
	KeyFile      string
	ACMEDomains  []string
	ACMEEmail    string
	ACMECacheDir string
}

// Admin holds admin-UI gating settings. OIDC is the primary mechanism; the
// basic credentials are a fallback (design/14).
type Admin struct {
	Path       string
	GroupClaim string
	Group      string
	// Subjects is the portable subject/email allowlist (ARTIFACTSD_ADMIN_SUBJECTS):
	// an authenticated OIDC identity is an admin if its sub OR email matches any
	// entry. sub is always present and email is a standard claim, so this works
	// on every IdP — the universal fallback when group claims are unavailable
	// (e.g. Google Workspace). It is an any-of predicate alongside Group.
	Subjects          []string
	BasicUser         string
	BasicPassword     string // cleartext; hashed at startup, never persisted
	BasicPasswordHash string // argon2id hash (preferred over cleartext)
}

// OIDCCallbackPath is the route the OIDC provider redirects back to after admin
// login (Authorization Code + PKCE). The redirect URL defaults to the public
// base URL joined with this path, and this exact URL is what must be registered
// as an allowed redirect URI at the OIDC provider.
const OIDCCallbackPath = "/auth/oidc/callback"

// OIDC holds OpenID Connect settings for admin login.
type OIDC struct {
	Issuer string
	// AllowedIssuers are additional issuers object metadata may name in oidc
	// auth entries (ARTIFACTSD_OIDC_ALLOWED_ISSUERS); see EffectiveOIDCIssuers.
	AllowedIssuers []string
	ClientID       string
	ClientSecret   string
	// RedirectURL is the full absolute URL the provider redirects back to after
	// login. It is sent verbatim as the OAuth2 redirect_uri in both the
	// authorization request and the token exchange, so it must (a) resolve to
	// artifactsd's OIDCCallbackPath route and (b) be whitelisted at the provider.
	// When left unset it defaults to <base_url>+OIDCCallbackPath (see Load);
	// override it only when artifactsd's callback is reached at a different
	// external URL than base_url (e.g. behind a proxy or a separate admin origin).
	RedirectURL string
	// Scopes are the OAuth2 scopes requested at login. It defaults to the
	// standard "openid email profile" (ARTIFACTSD_OIDC_SCOPES overrides). "groups"
	// is deliberately NOT requested by default: it is not a standard OIDC scope,
	// many IdPs reject it (invalid_scope), and dropping it does not remove groups
	// when the IdP emits them via its own mapper. Operators whose IdP needs a
	// provider-specific scope to emit the group claim can add it back here. The
	// openid scope is always included regardless of this setting.
	Scopes []string
}

// Enabled reports whether enough OIDC configuration is present to attempt
// admin login via OIDC.
func (o *OIDC) Enabled() bool {
	return o.Issuer != "" || o.ClientID != "" || o.ClientSecret != "" || o.RedirectURL != ""
}

// Bootstrap holds the one-time admin token seeded at startup so a fresh
// deployment has a way into the management API without direct DB access
// (design/12 §2; there is otherwise no path to mint the first API token).
type Bootstrap struct {
	// Token is a cleartext secret chosen by the operator. If set, runServe
	// seeds it as an admin-scoped API token on every boot, but only inserts a
	// row the first time (idempotent on its hash) — restarting with the same
	// value is a no-op, not a duplicate token.
	Token string
}

// DefaultPolicy is the server-defaults layer of metadata resolution
// (design/03 §2, design/12 §3).
type DefaultPolicy struct {
	Visibility          Visibility
	DirectoryListing    bool
	Crawlable           bool
	Indexable           bool
	DeleteAfterCreation time.Duration // zero = unset
	// Sandbox is the default for whether active artifact responses are served
	// with a CSP sandbox (an opaque origin) so artifact JavaScript cannot drive
	// or read the same-origin admin UI (design/14 §7, artifactsd-c63). Default
	// true; a per-object content.sandbox overrides it.
	Sandbox bool
	// ExtraAllowedHeaders extends the content.headers allowlist
	// (ARTIFACTSD_EXTRA_ALLOWED_HEADERS, artifactsd-m9e.5). Entries apply to
	// every writer.
	ExtraAllowedHeaders []string
}

// MetaPolicy builds the metadata policy handed to validation and serving:
// header allowlist extensions and the allowed OIDC issuers. It is never nil.
// The configuration is validated at startup; should a hand-built Config carry
// invalid extra headers, they are dropped (the stricter outcome).
func (c *Config) MetaPolicy() *meta.Policy {
	issuers := c.EffectiveOIDCIssuers()
	p, err := meta.NewPolicy(meta.PolicyOptions{
		ExtraAllowedHeaders: c.Policy.ExtraAllowedHeaders,
		AllowedOIDCIssuers:  issuers,
	})
	if err != nil {
		p, _ = meta.NewPolicy(meta.PolicyOptions{AllowedOIDCIssuers: issuers})
	}
	return p
}

// EffectiveOIDCIssuers is the object-OIDC issuer allowlist: the explicit
// ARTIFACTSD_OIDC_ALLOWED_ISSUERS plus the server's own ARTIFACTSD_OIDC_ISSUER
// when set (artifactsd-m9e.21). Empty disables object OIDC.
func (c *Config) EffectiveOIDCIssuers() []string {
	out := append([]string(nil), c.OIDC.AllowedIssuers...)
	if c.OIDC.Issuer != "" {
		out = append(out, c.OIDC.Issuer)
	}
	return out
}

// Limits holds size/rate/janitor/upload knobs (design/12 §4).
type Limits struct {
	MaxUploadSize         int64
	MaxFilesPerCollection int
	AuthFailMax           int
	AuthFailWindow        time.Duration
	JanitorInterval       time.Duration
	JanitorBatchSize      int
	AccessUpdateThrottle  time.Duration
	UploadTTL             time.Duration
}

// AdminEnabled reports whether any admin access mechanism is configured.
func (c *Config) AdminEnabled() bool {
	return c.OIDC.Enabled() || c.Admin.BasicUser != ""
}

// SMTPTLSMode selects how the SMTP connection is secured.
type SMTPTLSMode string

const (
	// SMTPStartTLS connects in plaintext and requires the server to upgrade
	// with STARTTLS before anything else is sent (usually port 587).
	SMTPStartTLS SMTPTLSMode = "starttls"
	// SMTPImplicitTLS connects over TLS from the first byte (usually port 465).
	SMTPImplicitTLS SMTPTLSMode = "tls"
	// SMTPNoTLS sends in plaintext, credentials included.
	SMTPNoTLS SMTPTLSMode = "none"
)

// SMTP holds the outgoing mail server used for upload-request notifications
// (design/15 §12). Env-only, like every other credential (design/12 §2).
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	// From is the envelope sender and From: header address.
	From string
	TLS  SMTPTLSMode
}

// Enabled reports whether an SMTP server is configured, i.e. whether email
// notifications can be sent at all.
func (s *SMTP) Enabled() bool {
	return s.Host != ""
}
