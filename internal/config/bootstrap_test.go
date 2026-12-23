package config

import (
	"os"
	"strings"
	"testing"
)

func TestBootstrapToken_PlaceholderRefused(t *testing.T) {
	load := func(token string) error {
		env := map[string]string{
			"ARTIFACTSD_BASE_URL": "https://x.example.com", "ARTIFACTSD_DATA_DIR": t.TempDir(),
			"ARTIFACTSD_BOOTSTRAP_TOKEN": token,
		}
		_, err := LoadAndValidate(nil, func(k string) string { return env[k] }, nil)
		return err
	}
	for _, tok := range []string{"change-me", "tok_change-me", "CHANGE-ME", " change-me\n"} {
		if err := load(tok); err == nil || !strings.Contains(err.Error(), "ARTIFACTSD_BOOTSTRAP_TOKEN") {
			t.Errorf("token %q: err = %v, want it refused", tok, err)
		}
	}
	for _, tok := range []string{"", "a-real-secret", "please-change-me-not"} {
		if err := load(tok); err != nil {
			t.Errorf("token %q: %v", tok, err)
		}
	}
}

// The shipped examples must not set a bootstrap token, and the k8s manifest
// must not declare the Secret: applying it would overwrite the operator's.
func TestExamples_ShipNoBootstrapSecret(t *testing.T) {
	for _, f := range []string{
		"../../examples/k8s/artifactsd.yaml",
		"../../examples/nomad/artifactsd.nomad",
		"../../packaging/systemd/artifactsd.env.example",
	} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") {
				continue
			}
			if strings.Contains(line, "change-me") || line == "kind: Secret" {
				t.Errorf("%s:%d ships a bootstrap secret: %s", f, i+1, line)
			}
		}
	}
}
