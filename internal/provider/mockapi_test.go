package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// recordedRequest is one request received by a crudServer.
type recordedRequest struct {
	Method        string
	Path          string
	Authorization string
	// Body is the decoded JSON object body; nil when the request had no JSON object body.
	Body map[string]any
}

// crudServer is a generic in-memory REST API for acceptance tests. It serves a collection
// endpoint (GET list, POST create) and an item endpoint (GET, PATCH, PUT, DELETE) under
// basePath for every registered collection, assigns integer ids, and records every request with
// its method, path and Authorization header.
type crudServer struct {
	srv      *httptest.Server
	basePath string
	token    string // expected bearer token; empty accepts any request

	mu          sync.Mutex
	nextID      int
	collections map[string]map[int]map[string]any
	requests    []recordedRequest
	failStatus  int
	failBody    string
}

// newCRUDServer starts a mock API serving the given collections, e.g. "vms", under /api/v1/.
func newCRUDServer(t *testing.T, token string, collections ...string) *crudServer {
	t.Helper()
	s := &crudServer{
		basePath:    "/api/v1/",
		token:       token,
		collections: map[string]map[int]map[string]any{},
	}
	for _, c := range collections {
		s.collections[c] = map[int]map[string]any{}
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

// URL returns the base URL of the mock API.
func (self *crudServer) URL() string { return self.srv.URL }

// failWith makes every subsequent request fail with status and body.
func (self *crudServer) failWith(status int, body string) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.failStatus, self.failBody = status, body
}

// Requests returns a copy of every recorded request.
func (self *crudServer) Requests() []recordedRequest {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]recordedRequest(nil), self.requests...)
}

// Count returns the number of stored items in a collection.
func (self *crudServer) Count(collection string) int {
	self.mu.Lock()
	defer self.mu.Unlock()
	return len(self.collections[collection])
}

// Items returns a copy of the stored items of a collection ordered by id.
func (self *crudServer) Items(collection string) []map[string]any {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.sortedItems(collection)
}

func (self *crudServer) sortedItems(collection string) []map[string]any {
	ids := make([]int, 0, len(self.collections[collection]))
	for id := range self.collections[collection] {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		item := map[string]any{}
		for k, v := range self.collections[collection][id] {
			item[k] = v
		}
		out = append(out, item)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (self *crudServer) handle(w http.ResponseWriter, r *http.Request) {
	self.mu.Lock()
	defer self.mu.Unlock()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "unreadable body"})
		return
	}
	var recorded map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &recorded) != nil {
		recorded = nil
	}
	self.requests = append(self.requests, recordedRequest{
		Method:        r.Method,
		Path:          r.URL.Path,
		Authorization: r.Header.Get("Authorization"),
		Body:          recorded,
	})
	r.Body = io.NopCloser(bytes.NewReader(raw))

	if self.token != "" && r.Header.Get("Authorization") != "Bearer "+self.token {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"detail": "invalid token"})
		return
	}
	if self.failStatus != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(self.failStatus)
		_, _ = w.Write([]byte(self.failBody))
		return
	}

	rest, ok := strings.CutPrefix(r.URL.Path, self.basePath)
	if !ok {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	items, ok := self.collections[parts[0]]
	if !ok || len(parts) > 2 {
		http.NotFound(w, r)
		return
	}

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, self.sortedItems(parts[0]))
		case http.MethodPost:
			body := map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "invalid JSON"})
				return
			}
			self.nextID++
			body["id"] = self.nextID
			items[self.nextID] = body
			writeJSON(w, http.StatusCreated, body)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	id, err := strconv.Atoi(parts[1])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	item, found := items[id]
	if !found {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, item)
	case http.MethodPatch, http.MethodPut:
		body := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "invalid JSON"})
			return
		}
		for k, v := range body {
			if v == nil {
				delete(item, k)
				continue
			}
			item[k] = v
		}
		item["id"] = id
		writeJSON(w, http.StatusOK, item)
	case http.MethodDelete:
		delete(items, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// --- acceptance test provider factories ----------------------------------------------------------

// writeManifest writes a service manifest into a temporary directory. specs maps a service name
// to a fixture file under testdata; prefixes optionally overrides the prefix of a service.
func writeManifest(t *testing.T, specs map[string]string, prefixes map[string]string) string {
	t.Helper()
	names := make([]string, 0, len(specs))
	for name := range specs {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("version: \"1.0\"\nservices:\n")
	for _, name := range names {
		abs, err := filepath.Abs(fixture(specs[name]))
		if err != nil {
			t.Fatalf("Abs: %v", err)
		}
		b.WriteString("  " + name + ":\n    spec: " + strconv.Quote(abs) + "\n")
		if p, ok := prefixes[name]; ok {
			b.WriteString("    prefix: " + strconv.Quote(p) + "\n")
		}
	}
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// accFactories builds in-process provider factories with the error-returning constructor and an
// injected environment, so these tests never read or change the process environment.
func accFactories(t *testing.T, env map[string]string) map[string]func() (tfprotov6.ProviderServer, error) {
	t.Helper()
	factory, err := NewWithEnv("test", envMap(env))
	if err != nil {
		t.Fatalf("NewWithEnv: %v", err)
	}
	return map[string]func() (tfprotov6.ProviderServer, error){
		"openapi": func() (tfprotov6.ProviderServer, error) {
			return providerserver.NewProtocol6WithError(factory())()
		},
	}
}

// providerSource is the registry address the provider binary serves.
const providerSource = "registry.terraform.io/republique-et-canton-de-geneve/openapi"

// binaryProviders builds the provider binary into a local filesystem mirror and returns the
// ExternalProviders entry that makes Terraform launch it.
//
// Terraform starts one provider process per provider configuration, which is what isolates the
// clients of two aliases. In-process factories cannot reproduce that: plugin-testing serves every
// alias from one reattached server, so tests with several aliases need the real binary. A separate
// process cannot receive an injected lookup function, so the environment of this test (and only
// this test) is set with t.Setenv; OPENAPI_SPEC is blanked so the legacy variables exported by
// `make testacc` cannot select single-spec mode.
func binaryProviders(t *testing.T, env map[string]string) map[string]resource.ExternalProvider {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test: set TF_ACC=1 to build and run the provider binary")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("Abs: %v", err)
	}
	mirror := t.TempDir()
	dir := filepath.Join(mirror, filepath.FromSlash(providerSource), "0.0.1", runtime.GOOS+"_"+runtime.GOARCH)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o",
		filepath.Join(dir, "terraform-provider-openapi_v0.0.1"), ".")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	cliConfig := filepath.Join(t.TempDir(), "terraform.rc")
	rc := fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path    = %q
    include = [%q]
  }
  direct {
    exclude = [%q]
  }
}
`, mirror, providerSource, providerSource)
	if err := os.WriteFile(cliConfig, []byte(rc), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("TF_CLI_CONFIG_FILE", cliConfig)
	t.Setenv("OPENAPI_SPEC", "")
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Setenv(k, env[k])
	}
	return map[string]resource.ExternalProvider{
		"openapi": {Source: providerSource, VersionConstraint: "0.0.1"},
	}
}
