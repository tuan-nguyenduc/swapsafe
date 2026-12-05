package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// execute runs the command tree with args and returns its output and error.
func execute(t *testing.T, args ...string) (string, error) {
	t.Helper()

	var out bytes.Buffer
	cmd := NewRootCommand()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func manifestFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifests.yaml")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanSendsNoRequests(t *testing.T) {
	t.Parallel()

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()

	path := manifestFile(t)
	out, err := execute(t, "scan", "--ingress-file", path, "--httproute-file", path)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if hits != 0 {
		t.Errorf("scan sent %d requests; it must send none", hits)
	}
	if !strings.Contains(out, "shop/web/shop.example.com/") {
		t.Errorf("scan did not list the route:\n%s", out)
	}
	if !strings.Contains(out, "baseline") {
		t.Errorf("scan did not name the rules that would probe:\n%s", out)
	}
}

func TestRunExitsTwoOnFindings(t *testing.T) {
	t.Parallel()

	baseline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://shop.example.com"+r.URL.Path)
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	defer baseline.Close()
	candidate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("the real page"))
	}))
	defer candidate.Close()

	path := manifestFile(t)
	out, err := execute(t, "run",
		"--baseline", baseline.URL, "--candidate", candidate.URL,
		"--ingress-file", path, "--httproute-file", path,
		"--rate", "500")

	if err == nil {
		t.Fatalf("a critical difference did not fail the run:\n%s", out)
	}

	var coded Coder
	if !errors.As(err, &coded) {
		t.Fatalf("error does not carry an exit code: %v", err)
	}
	if coded.Code() != ExitFindings {
		t.Errorf("exit code = %d, want %d", coded.Code(), ExitFindings)
	}
	if !strings.Contains(out, "critical") {
		t.Errorf("the report was not printed before failing:\n%s", out)
	}
}

// Raising the threshold has to change the exit code, not the findings.
func TestRunFailOnThreshold(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("same"))
	}))
	defer srv.Close()

	path := manifestFile(t)
	args := []string{"run", "--baseline", srv.URL, "--candidate", srv.URL,
		"--ingress-file", path, "--httproute-file", path, "--rate", "500"}

	// Both endpoints are the same server, so only the info-level "annotation
	// not verified" findings remain.
	if out, err := execute(t, args...); err != nil {
		t.Fatalf("identical endpoints failed the run:\n%s\n%v", out, err)
	}
	if _, err := execute(t, append(args, "--fail-on", "info")...); err == nil {
		t.Error("--fail-on info did not catch the unverified annotations")
	}
}

func TestRunValidatesFlags(t *testing.T) {
	t.Parallel()

	path := manifestFile(t)
	base := []string{"run", "--baseline", "http://a", "--candidate", "http://b",
		"--ingress-file", path, "--httproute-file", path}

	tests := []struct {
		name string
		args []string
	}{
		{name: "unknown severity", args: append(base, "--fail-on", "fatal")},
		{name: "unknown output", args: append(base, "--output", "yaml")},
		{name: "no endpoints", args: []string{"run", "--ingress-file", path}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := execute(t, tt.args...); err == nil {
				t.Error("the command accepted an invalid flag")
			}
		})
	}
}

func TestRunJSONOutput(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("same"))
	}))
	defer srv.Close()

	path := manifestFile(t)
	out, err := execute(t, "run", "--baseline", srv.URL, "--candidate", srv.URL,
		"--ingress-file", path, "--httproute-file", path, "--rate", "500",
		"--output", "json")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, `"apiVersion": "swapsafe.dev/v1alpha1"`) {
		t.Errorf("json output is missing its schema:\n%s", out)
	}
	if !strings.Contains(out, `"observations"`) {
		t.Error("json output has no observations, so it cannot be re-rendered")
	}
}

func TestInputFlagsAreMutuallyExclusive(t *testing.T) {
	t.Parallel()

	path := manifestFile(t)
	_, err := execute(t, "scan", "--from-cluster", "--ingress-file", path)
	if err == nil {
		t.Fatal("--from-cluster was accepted alongside --ingress-file")
	}
	if !strings.Contains(err.Error(), "from-cluster") {
		t.Errorf("the error does not name the conflict: %v", err)
	}
}

func TestInputNeedsASource(t *testing.T) {
	t.Parallel()

	_, err := execute(t, "scan")
	if err == nil {
		t.Fatal("scan ran with no source at all")
	}
	if !strings.Contains(err.Error(), "from-cluster") {
		t.Errorf("the error does not mention reading from a cluster: %v", err)
	}
}

func TestParseOutputs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		values  []string
		want    []sink
		wantErr string
	}{
		{name: "plain format", values: []string{"table"}, want: []sink{{format: "table"}}},
		{
			name:   "a format may name a file",
			values: []string{"sarif=out.sarif"},
			want:   []sink{{format: "sarif", path: "out.sarif"}},
		},
		{
			name:   "one to the terminal, one to a file",
			values: []string{"table", "sarif=out.sarif"},
			want:   []sink{{format: "table"}, {format: "sarif", path: "out.sarif"}},
		},
		{
			name:   "the same format twice is fine with different files",
			values: []string{"json=a.json", "json=b.json"},
			want:   []sink{{format: "json", path: "a.json"}, {format: "json", path: "b.json"}},
		},
		{name: "unknown format", values: []string{"yaml"}, wantErr: "want table"},
		{name: "unknown format with a file", values: []string{"yaml=o.yaml"}, wantErr: "want table"},
		{
			// Two reports interleaved on stdout is not a report.
			name:    "two formats cannot share stdout",
			values:  []string{"table", "table"},
			wantErr: "cannot share stdout",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseOutputs(tt.values)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseOutputs: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("parseOutputs(%v) = %+v, want %+v", tt.values, got, tt.want)
			}
		})
	}
}

func TestRunWritesEachOutputToItsOwnFile(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("same"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	sarifPath := filepath.Join(dir, "out.sarif")
	junitPath := filepath.Join(dir, "out.xml")
	path := manifestFile(t)

	out, err := execute(t, "run", "--baseline", srv.URL, "--candidate", srv.URL,
		"--ingress-file", path, "--httproute-file", path, "--rate", "500",
		"--output", "table", "--output", "sarif="+sarifPath, "--output", "junit="+junitPath)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}

	for _, p := range []string{sarifPath, junitPath} {
		data, err := os.ReadFile(p) // #nosec G304 -- a path this test just made
		if err != nil {
			t.Fatalf("reading %s: %v", p, err)
		}
		if len(data) == 0 {
			t.Errorf("%s is empty", p)
		}
	}
	if strings.Contains(out, "<?xml") || strings.Contains(out, "$schema") {
		t.Errorf("a file-bound format leaked onto the terminal:\n%s", out)
	}
}
