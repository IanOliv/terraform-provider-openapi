package spec

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- ParseManifest validation --------------------------------------------------------------------

func TestParseManifest_ValidationRules(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"empty document", "", "empty"},
		{"only comments", "# nothing\n", "empty"},
		{"not a mapping", "- a\n- b\n", "decoding"},
		{"missing version", "services:\n  a:\n    spec: a.yaml\n", "`version` is required"},
		{"wrong version", "version: \"2.0\"\nservices:\n  a:\n    spec: a.yaml\n", "unsupported `version` \"2.0\""},
		{"unquoted version", "version: 1.0\nservices:\n  a:\n    spec: a.yaml\n", "must be the string \"1.0\""},
		{"version as mapping", "version: {a: b}\nservices:\n  a:\n    spec: a.yaml\n", "unsupported `version`"},
		{"missing services", "version: \"1.0\"\n", "`services` is required"},
		{"empty services", "version: \"1.0\"\nservices: {}\n", "`services` is required"},
		{"null services", "version: \"1.0\"\nservices:\n", "`services` is required"},
		{"unknown top-level key", "version: \"1.0\"\nextra: 1\nservices:\n  a:\n    spec: a.yaml\n", "extra"},
		{"unknown service key", "version: \"1.0\"\nservices:\n  a:\n    spec: a.yaml\n    url: http://x\n", "url"},
		{"uppercase service name", "version: \"1.0\"\nservices:\n  Compute:\n    spec: a.yaml\n", "invalid service name \"Compute\""},
		{"service name starting with digit", "version: \"1.0\"\nservices:\n  1a:\n    spec: a.yaml\n", "invalid service name \"1a\""},
		{"service name with dash", "version: \"1.0\"\nservices:\n  a-b:\n    spec: a.yaml\n", "invalid service name \"a-b\""},
		{"missing spec", "version: \"1.0\"\nservices:\n  a:\n    prefix: x\n", "service \"a\": `spec` is required"},
		{"blank spec", "version: \"1.0\"\nservices:\n  a:\n    spec: \"  \"\n", "service \"a\": `spec` is required"},
		{"null service entry", "version: \"1.0\"\nservices:\n  a:\n", "service \"a\": `spec` is required"},
		{"invalid prefix", "version: \"1.0\"\nservices:\n  a:\n    spec: a.yaml\n    prefix: Net\n", "invalid `prefix` \"Net\""},
		{"prefix with dash", "version: \"1.0\"\nservices:\n  a:\n    spec: a.yaml\n    prefix: n-t\n", "invalid `prefix` \"n-t\""},
		{"unsupported scheme", "version: \"1.0\"\nservices:\n  a:\n    spec: ftp://host/a.yaml\n", "must be a local path or an HTTP(S) URL"},
		{"url without host", "version: \"1.0\"\nservices:\n  a:\n    spec: http:///a.yaml\n", "must be a local path or an HTTP(S) URL"},
		{"duplicate service", "version: \"1.0\"\nservices:\n  a:\n    spec: a.yaml\n  a:\n    spec: b.yaml\n", "decoding"},
		{"two documents", "version: \"1.0\"\nservices:\n  a:\n    spec: a.yaml\n---\nversion: \"1.0\"\n", "exactly one YAML document"},
		{"invalid json", "{\"version\": \"1.0\", ", "decoding"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.body), "/etc/manifest.yaml")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestParseManifest_PrefixDefaultsToServiceNameAndMayBeEmpty(t *testing.T) {
	m, err := ParseManifest([]byte(`
version: "1.0"
services:
  network:
    spec: n.yaml
    prefix: net
  compute:
    spec: c.yaml
  legacy:
    spec: l.yaml
    prefix: ""
`), "/srv/manifest.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]string{"compute": "compute", "legacy": "", "network": "net"}
	if len(m.Services) != len(want) {
		t.Fatalf("got %d services, want %d", len(m.Services), len(want))
	}
	for _, s := range m.Services {
		if s.Prefix != want[s.Name] {
			t.Errorf("service %q prefix = %q, want %q", s.Name, s.Prefix, want[s.Name])
		}
	}
}

func TestParseManifest_ServicesSortedByName(t *testing.T) {
	body := []byte("version: \"1.0\"\nservices:\n  zeta:\n    spec: z.yaml\n  alpha:\n    spec: a.yaml\n  mid:\n    spec: m.yaml\n")
	for range 20 {
		m, err := ParseManifest(body, "/srv/manifest.yaml")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := strings.Join(m.ServiceNames(), ",")
		if got != "alpha,mid,zeta" {
			t.Fatalf("service order = %s, want alpha,mid,zeta", got)
		}
	}
}

func TestParseManifest_JSON(t *testing.T) {
	m, err := ParseManifest(
		[]byte(`{"version": "1.0", "services": {"compute": {"spec": "c.json", "prefix": ""}}}`),
		"/srv/manifest.json")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m.Services) != 1 || m.Services[0].Prefix != "" ||
		m.Services[0].ResolvedSpec != filepath.Join("/srv", "c.json") {
		t.Errorf("unexpected services: %+v", m.Services)
	}
}

func TestParseManifest_JSONNumericVersionRejected(t *testing.T) {
	_, err := ParseManifest(
		[]byte(`{"version": 1.0, "services": {"compute": {"spec": "c.json"}}}`), "/srv/m.json")
	if err == nil || !strings.Contains(err.Error(), "must be the string") {
		t.Fatalf("expected version error, got %v", err)
	}
}

// --- spec location resolution --------------------------------------------------------------------

func TestResolveSpecLocation(t *testing.T) {
	absDir := t.TempDir()
	cases := []struct {
		name     string
		manifest string
		spec     string
		want     string
	}{
		{"relative to file manifest", filepath.Join(absDir, "m.yaml"), "./schemas/a.yaml", filepath.Join(absDir, "schemas", "a.yaml")},
		{"parent relative to file manifest", filepath.Join(absDir, "sub", "m.yaml"), "../a.yaml", filepath.Join(absDir, "a.yaml")},
		{"absolute path kept", filepath.Join(absDir, "m.yaml"), "/opt/a.yaml", "/opt/a.yaml"},
		{"absolute url kept for file manifest", filepath.Join(absDir, "m.yaml"), "https://h.example/a.json", "https://h.example/a.json"},
		{"relative to url manifest", "https://h.example/cfg/manifest.yaml", "schemas/a.yaml", "https://h.example/cfg/schemas/a.yaml"},
		{"dot relative to url manifest", "https://h.example/cfg/manifest.yaml", "./a.yaml", "https://h.example/cfg/a.yaml"},
		{"parent relative to url manifest", "https://h.example/cfg/manifest.yaml", "../a.yaml", "https://h.example/a.yaml"},
		{"root relative to url manifest", "https://h.example/cfg/manifest.yaml", "/a.yaml", "https://h.example/a.yaml"},
		{"absolute url kept for url manifest", "https://h.example/cfg/manifest.yaml", "http://o.example/a.yaml", "http://o.example/a.yaml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveSpecLocation(tc.manifest, tc.spec)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveSpecLocation_RelativeManifestPathIsNotWorkingDirectory(t *testing.T) {
	got, err := resolveSpecLocation(filepath.Join("cfg", "manifest.yaml"), "a.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if want := filepath.Join(wd, "cfg", "a.yaml"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// --- LoadManifest from a file --------------------------------------------------------------------

func TestLoadManifest_FileFixtureResolvesAgainstManifestDirectory(t *testing.T) {
	m, err := LoadManifest(filepath.Join("testdata", "manifest", "valid.yaml"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := strings.Join(m.ServiceNames(), ","); got != "compute,legacy,network" {
		t.Fatalf("services = %s", got)
	}
	dir, err := filepath.Abs(filepath.Join("testdata", "manifest"))
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	for _, s := range m.Services {
		if !strings.HasPrefix(s.ResolvedSpec, dir) {
			t.Errorf("service %q resolved to %q, want a path under %q", s.Name, s.ResolvedSpec, dir)
		}
		model, err := LoadModelWithTimeout(s.ResolvedSpec)
		if err != nil {
			t.Fatalf("LoadModelWithTimeout(%q): %v", s.ResolvedSpec, err)
		}
		if len(DiscoverResources(model)) == 0 {
			t.Errorf("service %q: no resources discovered", s.Name)
		}
	}
}

func TestLoadManifest_FileFixtureJSON(t *testing.T) {
	m, err := LoadManifest(filepath.Join("testdata", "manifest", "valid.json"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m.Services) != 1 || m.Services[0].Name != "compute" || m.Services[0].Prefix != "compute" {
		t.Errorf("unexpected services: %+v", m.Services)
	}
	if _, err := os.Stat(m.Services[0].ResolvedSpec); err != nil {
		t.Errorf("resolved spec does not exist: %v", err)
	}
}

func TestLoadManifest_MissingFile(t *testing.T) {
	_, err := LoadManifest(filepath.Join(t.TempDir(), "absent.yaml"))
	if err == nil || !strings.Contains(err.Error(), "reading manifest") {
		t.Fatalf("expected reading error, got %v", err)
	}
}

func TestLoadManifest_InvalidFileNamesSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := os.WriteFile(path, []byte("version: \"9\"\nservices:\n  a:\n    spec: a.yaml\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := LoadManifest(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "version") {
		t.Fatalf("expected version error naming the file, got %v", err)
	}
}

// --- LoadManifest over HTTP ----------------------------------------------------------------------

func newManifestServer(t *testing.T) *httptest.Server {
	t.Helper()
	specBody, err := os.ReadFile(filepath.Join("testdata", "widgets.yaml"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/cfg/manifest.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("version: \"1.0\"\nservices:\n  compute:\n    spec: schemas/compute.yaml\n  network:\n    spec: ../shared/network.yaml\n"))
	})
	mux.HandleFunc("/cfg/schemas/compute.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(specBody)
	})
	mux.HandleFunc("/shared/network.yaml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(specBody)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestLoadManifest_HTTPResolvesAgainstManifestURL(t *testing.T) {
	srv := newManifestServer(t)
	m, err := LoadManifest(srv.URL + "/cfg/manifest.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]string{
		"compute": srv.URL + "/cfg/schemas/compute.yaml",
		"network": srv.URL + "/shared/network.yaml",
	}
	for _, s := range m.Services {
		if s.ResolvedSpec != want[s.Name] {
			t.Errorf("service %q resolved to %q, want %q", s.Name, s.ResolvedSpec, want[s.Name])
		}
		model, err := LoadModelWithTimeout(s.ResolvedSpec)
		if err != nil {
			t.Fatalf("LoadModelWithTimeout(%q): %v", s.ResolvedSpec, err)
		}
		if len(DiscoverResources(model)) != 1 {
			t.Errorf("service %q: expected one resource", s.Name)
		}
	}
}

func TestLoadManifest_HTTPNonOKOmitsUserInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()
	source := strings.Replace(srv.URL, "http://", "http://alice:s3cr3t@", 1) + "/manifest.yaml"
	_, err := LoadManifest(source)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "alice") {
		t.Errorf("error leaks user-info: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("error %q does not mention the status", err.Error())
	}
}

func TestLoadManifest_ConnectionErrorOmitsUserInfo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	source := strings.Replace(addr, "http://", "http://alice:s3cr3t@", 1) + "/manifest.yaml"
	_, err := LoadManifest(source)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "alice") {
		t.Errorf("error leaks user-info: %q", err.Error())
	}
}

func TestFetchSource_Timeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	_, err := fetchSource(srv.URL, 50*time.Millisecond, MaxSpecBytes)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestManifestHTTPTimeout_Is30Seconds(t *testing.T) {
	if ManifestHTTPTimeout != 30*time.Second {
		t.Errorf("ManifestHTTPTimeout = %s, want 30s", ManifestHTTPTimeout)
	}
}

func TestLoadModelWithTimeout_Errors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	if _, err := LoadModelWithTimeout(srv.URL); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("expected 503 error, got %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1", hits.Load())
	}
	if _, err := LoadModelWithTimeout(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Error("expected error for a missing file")
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("{invalid yaml ["), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := LoadModelWithTimeout(bad); err == nil || !strings.Contains(err.Error(), "parsing spec") {
		t.Errorf("expected parsing error, got %v", err)
	}
}

// --- RedactURL -----------------------------------------------------------------------------------

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://user:pass@h.example/a.yaml": "https://h.example/a.yaml",
		"https://user@h.example/a.yaml":      "https://h.example/a.yaml",
		"https://h.example/a.yaml":           "https://h.example/a.yaml",
		"./schemas/a@b.yaml":                 "./schemas/a@b.yaml",
		"/etc/manifest.yaml":                 "/etc/manifest.yaml",
		"http://us%er:p%zz@h.example/a":      "http://h.example/a",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- review hardening ----------------------------------------------------------------------------

func TestFetchSource_SizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer srv.Close()
	if _, err := fetchSource(srv.URL, time.Second, 1024); err == nil ||
		!strings.Contains(err.Error(), "exceeds the 1024 byte limit") {
		t.Fatalf("expected size error, got %v", err)
	}
	data, err := fetchSource(srv.URL, time.Second, 2048)
	if err != nil || len(data) != 2048 {
		t.Fatalf("exact-limit download: %d bytes, err %v", len(data), err)
	}
}

func TestLoadManifest_TooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("version: \"1.0\"\n# " + strings.Repeat("x", MaxManifestBytes) + "\n"))
	}))
	defer srv.Close()
	_, err := LoadManifest(srv.URL + "/m.yaml")
	if err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("expected size error, got %v", err)
	}
}

func TestLimits(t *testing.T) {
	if MaxManifestBytes != 1<<20 || MaxSpecBytes != 32<<20 {
		t.Errorf("limits = %d, %d", MaxManifestBytes, MaxSpecBytes)
	}
}

func TestParseLocation_CaseInsensitiveScheme(t *testing.T) {
	for _, loc := range []string{"HTTPS://h.example/a.yaml", "Http://h.example/a.yaml", "https://h.example/a.yaml"} {
		u, err := parseLocation(loc)
		if err != nil || u == nil {
			t.Errorf("parseLocation(%q) = %v, %v; want a URL", loc, u, err)
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			t.Errorf("scheme = %q", u.Scheme)
		}
	}
	for _, loc := range []string{"./a.yaml", "/abs/a.yaml", "a.yaml"} {
		if u, err := parseLocation(loc); err != nil || u != nil {
			t.Errorf("parseLocation(%q) = %v, %v; want local", loc, u, err)
		}
	}
	for _, loc := range []string{"FTP://h/a", "file:///a.yaml", "HTTP:///a"} {
		if _, err := parseLocation(loc); err == nil {
			t.Errorf("parseLocation(%q): expected error", loc)
		}
	}
}

func TestUpperCaseSchemes_ResolveAndFetch(t *testing.T) {
	srv := newManifestServer(t)
	upper := strings.Replace(srv.URL, "http://", "HTTP://", 1)

	m, err := LoadManifest(upper + "/cfg/manifest.yaml")
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	for _, s := range m.Services {
		if !strings.HasPrefix(s.ResolvedSpec, srv.URL+"/") {
			t.Errorf("service %q resolved to %q", s.Name, s.ResolvedSpec)
		}
	}
	got, err := resolveSpecLocation("/srv/m.yaml", "Https://h.example/a.yaml")
	if err != nil || got != "https://h.example/a.yaml" {
		t.Errorf("resolveSpecLocation = %q, %v", got, err)
	}
	if _, err := LoadModelWithTimeout(upper + "/cfg/schemas/compute.yaml"); err != nil {
		t.Errorf("LoadModelWithTimeout with an upper-case scheme: %v", err)
	}
}

func TestRedactURL_DropsQueryAndFragment(t *testing.T) {
	cases := map[string]string{
		"https://h.example/a.yaml?X-Amz-Signature=abc&sig=def": "https://h.example/a.yaml",
		"https://u:p@h.example/a.yaml?token=abc#frag":          "https://h.example/a.yaml",
		"https://h.example/a.yaml#section":                     "https://h.example/a.yaml",
		"https://h.example/a.yaml?":                            "https://h.example/a.yaml",
		"http://us%er:p%zz@h.example/a?sig=1":                  "http://h.example/a",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}
