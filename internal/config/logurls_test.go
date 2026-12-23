package config

import "testing"

func TestLogFullURLs(t *testing.T) {
	for _, tc := range []struct {
		env  string
		args []string
		want bool
	}{
		{"", nil, false},
		{"true", nil, true},
		{"", []string{"--log-full-urls"}, true},
		{"true", []string{"--log-full-urls=false"}, false},
	} {
		env := map[string]string{
			"ARTIFACTSD_BASE_URL": "https://x.example.com", "ARTIFACTSD_DATA_DIR": t.TempDir(),
			"ARTIFACTSD_LOG_FULL_URLS": tc.env,
		}
		c, err := LoadAndValidate(tc.args, func(k string) string { return env[k] }, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.Server.LogFullURLs != tc.want {
			t.Errorf("env %q args %v: LogFullURLs = %v, want %v", tc.env, tc.args, c.Server.LogFullURLs, tc.want)
		}
	}
}
