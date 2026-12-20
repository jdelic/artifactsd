package config

import (
	"strings"
	"testing"
)

func TestSMTP(t *testing.T) {
	load := func(extra map[string]string) (*Config, error) {
		env := map[string]string{"ARTIFACTSD_BASE_URL": "https://x.example.com", "ARTIFACTSD_DATA_DIR": t.TempDir()}
		for k, v := range extra {
			env[k] = v
		}
		return LoadAndValidate(nil, envMap(env), nil)
	}

	c, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.SMTP.Enabled() {
		t.Error("SMTP enabled without a host")
	}

	c, err = load(map[string]string{
		"ARTIFACTSD_SMTP_HOST":     "mail.example.com",
		"ARTIFACTSD_SMTP_FROM":     "artifacts@example.com",
		"ARTIFACTSD_SMTP_USERNAME": "u",
		"ARTIFACTSD_SMTP_PASSWORD": "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !c.SMTP.Enabled() || c.SMTP.Port != 587 || c.SMTP.TLS != SMTPStartTLS {
		t.Errorf("defaults: %+v", c.SMTP)
	}

	c, err = load(map[string]string{
		"ARTIFACTSD_SMTP_HOST": "127.0.0.1", "ARTIFACTSD_SMTP_PORT": "2525",
		"ARTIFACTSD_SMTP_FROM": "a@example.com", "ARTIFACTSD_SMTP_TLS": "none",
		"ARTIFACTSD_SMTP_USERNAME": "u", "ARTIFACTSD_SMTP_PASSWORD": "p",
	})
	if err != nil {
		t.Fatalf("cleartext credentials to a loopback relay: %v", err)
	}
	if c.SMTP.Port != 2525 || c.SMTP.TLS != SMTPNoTLS {
		t.Errorf("overrides: %+v", c.SMTP)
	}

	// Without an explicit port, each transport gets its conventional one.
	for mode, want := range map[string]int{"starttls": 587, "STARTTLS": 587, "tls": 465, "none": 25} {
		c, err = load(map[string]string{
			"ARTIFACTSD_SMTP_HOST": "127.0.0.1", "ARTIFACTSD_SMTP_FROM": "a@example.com",
			"ARTIFACTSD_SMTP_TLS": mode,
		})
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if c.SMTP.Port != want {
			t.Errorf("mode %s: default port %d, want %d", mode, c.SMTP.Port, want)
		}
	}

	bad := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"settings without host", map[string]string{"ARTIFACTSD_SMTP_FROM": "a@example.com"}, "ARTIFACTSD_SMTP_HOST is not"},
		{"missing from", map[string]string{"ARTIFACTSD_SMTP_HOST": "mail.example.com"}, "ARTIFACTSD_SMTP_FROM is required"},
		{"from with name", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "Art <a@example.com>",
		}, "bare email address"},
		{"host with port", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com:25", "ARTIFACTSD_SMTP_FROM": "a@example.com",
		}, "bare host"},
		{"port out of range", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "a@example.com", "ARTIFACTSD_SMTP_PORT": "70000",
		}, "between 1 and 65535"},
		{"username without password", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "a@example.com", "ARTIFACTSD_SMTP_USERNAME": "u",
		}, "must be set together"},
		{"unknown tls mode", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "a@example.com", "ARTIFACTSD_SMTP_TLS": "ssl",
		}, "starttls, tls, none"},
		{"cleartext credentials to a remote host", map[string]string{
			"ARTIFACTSD_SMTP_HOST": "mail.example.com", "ARTIFACTSD_SMTP_FROM": "a@example.com", "ARTIFACTSD_SMTP_TLS": "none",
			"ARTIFACTSD_SMTP_USERNAME": "u", "ARTIFACTSD_SMTP_PASSWORD": "p",
		}, "cleartext"},
	}
	for _, tc := range bad {
		if _, err := load(tc.env); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}

	if _, err := load(map[string]string{"ARTIFACTSD_SMTP_PORT": "x"}); err == nil {
		t.Error("non-numeric port accepted")
	}
}
