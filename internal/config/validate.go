package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jdelic/artifactsd/internal/auth"
	"github.com/jdelic/artifactsd/internal/clientip"
	"github.com/jdelic/artifactsd/internal/meta"
)

// Validate performs startup validation and fails fast, returning an error that
// lists every problem found (design/12 §7).
func (c *Config) Validate() error {
	var probs []string
	add := func(format string, args ...any) {
		probs = append(probs, fmt.Sprintf(format, args...))
	}

	// base_url must be an absolute http(s) URL.
	if c.Server.BaseURL == "" {
		add("base-url is required (ARTIFACTSD_BASE_URL / --base-url)")
	} else if u, err := url.Parse(c.Server.BaseURL); err != nil {
		add("base-url %q is not a valid URL: %v", c.Server.BaseURL, err)
	} else if !u.IsAbs() || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		add("base-url %q must be an absolute http(s) URL", c.Server.BaseURL)
	}

	if c.Server.Listen == "" {
		add("listen address must not be empty")
	}

	// admin-host isolation (design/14 §10): when set it must be a bare host[:port]
	// (not a URL), and must differ from the public base-url host — sharing the
	// host would provide no isolation, so it is almost certainly a misconfiguration.
	if c.Server.AdminHost != "" {
		if strings.ContainsAny(c.Server.AdminHost, "/ ") {
			add("admin-host %q must be a bare host[:port], not a URL (e.g. admin.example.com)", c.Server.AdminHost)
		} else if base, err := url.Parse(c.Server.BaseURL); err == nil && base.Host != "" &&
			strings.EqualFold(HostOnly(c.Server.AdminHost), HostOnly(base.Host)) {
			add("admin-host %q must differ from the base-url host to isolate the admin origin", c.Server.AdminHost)
		}
	}

	for _, e := range c.Server.TrustedProxies {
		if _, err := clientip.ParsePrefix(e); err != nil {
			add("trusted-proxies: %v", err)
		}
	}

	if !validLogLevel(c.Server.LogLevel) {
		add("log-level %q must be one of debug, info, warn, error", c.Server.LogLevel)
	}

	// Data dir must be creatable and writable.
	if c.Server.DataDir == "" {
		add("data dir must not be empty")
	} else if err := checkWritableDir(c.Server.DataDir); err != nil {
		add("data dir %q is not usable: %v", c.Server.DataDir, err)
	}

	c.validateTLS(add)
	c.validateAdmin(add)
	c.validatePolicy(add)
	c.validateLimits(add)
	c.validateSMTP(add)
	if auth.IsPlaceholderBootstrapToken(c.Bootstrap.Token) {
		add("ARTIFACTSD_BOOTSTRAP_TOKEN is the placeholder from the examples; set a random value (openssl rand -hex 32) or unset it")
	}

	if len(probs) == 0 {
		return nil
	}
	return fmt.Errorf("invalid configuration:\n  - %s", strings.Join(probs, "\n  - "))
}

func (c *Config) validateTLS(add func(string, ...any)) {
	switch c.TLS.Mode {
	case TLSOff:
		// nothing required
	case TLSFiles:
		if c.TLS.CertFile == "" || c.TLS.KeyFile == "" {
			add("tls=files requires both --tls-cert and --tls-key")
		}
	case TLSACME:
		if len(c.TLS.ACMEDomains) == 0 {
			add("tls=acme requires --acme-domains")
		}
	default:
		add("tls mode %q must be one of off, files, acme", c.TLS.Mode)
	}
}

func (c *Config) validateAdmin(add func(string, ...any)) {
	if c.Admin.Path == "" || !strings.HasPrefix(c.Admin.Path, "/") {
		add("admin path %q must start with '/'", c.Admin.Path)
	}

	oidcAny := c.OIDC.Enabled()
	if oidcAny {
		var missing []string
		if c.OIDC.Issuer == "" {
			missing = append(missing, "ARTIFACTSD_OIDC_ISSUER")
		}
		if c.OIDC.ClientID == "" {
			missing = append(missing, "ARTIFACTSD_OIDC_CLIENT_ID")
		}
		if len(missing) > 0 {
			// The redirect URL is not listed: it defaults to <admin_base> +
			// OIDCCallbackPath (see Load; admin_base is the admin host when host
			// isolation is on, else base_url), so it is only ever empty here when
			// base_url itself is missing — which is reported separately.
			add("OIDC is partially configured; missing: %s", strings.Join(missing, ", "))
		}
		// When set (explicitly or via the default), the redirect URL must be an
		// absolute http(s) URL — it is sent verbatim to the provider as
		// redirect_uri and must be whitelisted there.
		if u, err := url.Parse(c.OIDC.RedirectURL); c.OIDC.RedirectURL != "" &&
			(err != nil || !u.IsAbs() || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https")) {
			add("OIDC redirect URL %q must be an absolute http(s) URL (e.g. %s%s)",
				c.OIDC.RedirectURL, "https://your-artifactsd-domain", OIDCCallbackPath)
		}
	}

	basicAny := c.Admin.BasicUser != "" || c.Admin.BasicPassword != "" || c.Admin.BasicPasswordHash != ""
	if basicAny {
		if c.Admin.BasicUser == "" {
			add("admin basic fallback requires ARTIFACTSD_ADMIN_BASIC_USER")
		}
		if c.Admin.BasicPassword == "" && c.Admin.BasicPasswordHash == "" {
			add("admin basic fallback requires ARTIFACTSD_ADMIN_BASIC_PASSWORD or ..._HASH")
		}
		if c.Admin.BasicPasswordHash != "" {
			if err := auth.ValidateHash(c.Admin.BasicPasswordHash); err != nil {
				add("ARTIFACTSD_ADMIN_BASIC_PASSWORD_HASH: %v (generate one with `artifactsd hash-password`)", err)
			}
		}
	}
}

func (c *Config) validatePolicy(add func(string, ...any)) {
	if err := meta.ValidateExtraHeaders(c.Policy.ExtraAllowedHeaders); err != nil {
		add("%v", err)
	}
	for _, iss := range c.OIDC.AllowedIssuers {
		if err := validIssuerURL(iss); err != nil {
			add("oidc-allowed-issuers: %v", err)
		}
	}
	switch c.Policy.Visibility {
	case VisibilityPublic, VisibilityPrivate:
	default:
		add("default visibility %q must be one of public, private", c.Policy.Visibility)
	}
	if c.Policy.DeleteAfterCreation < 0 {
		add("default delete-after-creation must not be negative")
	}
}

func (c *Config) validateLimits(add func(string, ...any)) {
	l := c.Limits
	if l.MaxUploadSize <= 0 {
		add("max upload size must be positive")
	}
	if l.MaxFilesPerCollection <= 0 {
		add("max files per collection must be positive")
	}
	if l.AuthFailMax <= 0 {
		add("auth-fail-max must be positive")
	}
	if l.AuthFailWindow <= 0 {
		add("auth-fail-window must be positive")
	}
	if l.JanitorInterval <= 0 {
		add("janitor interval must be positive")
	}
	if l.JanitorBatchSize <= 0 {
		add("janitor batch size must be positive")
	}
	if l.AccessUpdateThrottle < 0 {
		add("access-update-throttle must not be negative")
	}
	if l.UploadTTL <= 0 {
		add("upload TTL must be positive")
	}
}

func (c *Config) validateSMTP(add func(string, ...any)) {
	s := c.SMTP
	if !s.Enabled() {
		if s.Username != "" || s.Password != "" || s.From != "" {
			add("SMTP settings are set but ARTIFACTSD_SMTP_HOST is not")
		}
		return
	}
	if strings.ContainsAny(s.Host, "/: ") {
		add("ARTIFACTSD_SMTP_HOST %q must be a bare host name or IP (set the port with ARTIFACTSD_SMTP_PORT)", s.Host)
	}
	if s.Port < 1 || s.Port > 65535 {
		add("ARTIFACTSD_SMTP_PORT %d must be between 1 and 65535", s.Port)
	}
	if s.From == "" {
		add("ARTIFACTSD_SMTP_FROM is required when ARTIFACTSD_SMTP_HOST is set")
	} else if a, err := mail.ParseAddress(s.From); err != nil || a.Name != "" || a.Address != s.From {
		add("ARTIFACTSD_SMTP_FROM %q must be a bare email address (e.g. artifacts@example.com)", s.From)
	}
	if (s.Username == "") != (s.Password == "") {
		add("ARTIFACTSD_SMTP_USERNAME and ARTIFACTSD_SMTP_PASSWORD must be set together")
	}
	switch s.TLS {
	case SMTPStartTLS, SMTPImplicitTLS, SMTPNoTLS:
	default:
		add("ARTIFACTSD_SMTP_TLS %q must be one of starttls, tls, none", s.TLS)
	}
}

// isLoopbackHost reports whether host is localhost or a loopback IP.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validLogLevel(level string) bool {
	switch strings.ToLower(level) {
	case "debug", "info", "warn", "error":
		return true
	default:
		return false
	}
}

// checkWritableDir ensures dir exists (creating it if needed) and is writable,
// by creating and removing a probe file.
func checkWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("not a directory")
	}
	probe := filepath.Join(dir, ".artifactsd-write-probe")
	// G304: path is our own data dir plus a fixed probe filename, not user input.
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec
	if err != nil {
		return fmt.Errorf("not writable: %w", err)
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return nil
}

// validIssuerURL accepts an absolute https URL, or http only for a loopback
// host (tests and local development).
func validIssuerURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || !u.IsAbs() {
		return fmt.Errorf("issuer %q must be an absolute URL", s)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("issuer %q must use https (http is allowed only for loopback hosts)", s)
	default:
		return fmt.Errorf("issuer %q must be an https URL", s)
	}
}
