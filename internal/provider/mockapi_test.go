package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	Method string
	// Path is the decoded request path.
	Path string
	// RawPath is the path as sent on the wire, with its percent-encoding.
	RawPath       string
	Authorization string
	// Body is the decoded JSON object body; nil when the request had no JSON object body.
	Body map[string]any
	// Header is a copy of every request header, cookies and User-Agent included.
	Header http.Header
	// RawQuery is the query string as sent on the wire.
	RawQuery string
}

// requestHook inspects a request before the mock serves it. A non-zero status makes the mock
// answer with that status and body instead, as an API enforcing credentials does with 401.
type requestHook func(r *http.Request) (status int, body string)

// collectionKind describes how the items of a collection are identified.
type collectionKind struct {
	// field is the item property that holds the key.
	field string
	// clientAssigned is true when the client sends the key in the create body; otherwise the
	// server assigns an integer.
	clientAssigned bool
	// parentField, when set on a nested collection, is the property the server fills with the
	// integer key of the parent item on create, as APIs echoing a foreign key do.
	parentField string
	// omitOnCreate, when set, is a property left out of the create response, as APIs that answer
	// a create with a partial object do.
	omitOnCreate string
}

// crudServer is a generic in-memory REST API for acceptance tests. Under basePath it serves, for
// every registered collection, a collection endpoint (GET list, POST create) and an item endpoint
// (GET, PATCH, PUT, DELETE). Collections nest below an item of another collection, as in
// /api/v1/projects/{project}/variables/{key}/, at any depth. Items are keyed by "id", an integer
// the server assigns, unless withKey declares another key. Every item also gets a server-assigned
// integer "id". Every request is recorded with its method, path and Authorization header.
type crudServer struct {
	srv      *httptest.Server
	basePath string
	token    string // expected bearer token; empty accepts any request

	mu     sync.Mutex
	nextID int
	kinds  map[string]collectionKind
	// collections maps a collection path below basePath, such as "vms" or
	// "projects/1/variables", to its items by key.
	collections map[string]map[string]map[string]any
	requests    []recordedRequest
	failStatus  int
	failBody    string
	hook        requestHook
}

// newCRUDServer starts a mock API serving the given collections, e.g. "vms", under /api/v1/.
func newCRUDServer(t *testing.T, token string, collections ...string) *crudServer {
	t.Helper()
	s := &crudServer{
		basePath:    "/api/v1/",
		token:       token,
		kinds:       map[string]collectionKind{},
		collections: map[string]map[string]map[string]any{},
	}
	for _, c := range collections {
		s.kinds[c] = collectionKind{field: "id"}
		s.collections[c] = map[string]map[string]any{}
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

// withKey makes a registered collection keyed by field: sent by the client when clientAssigned,
// otherwise an integer assigned by the server. It returns the server for chaining.
func (self *crudServer) withKey(collection, field string, clientAssigned bool) *crudServer {
	self.mu.Lock()
	defer self.mu.Unlock()
	kind := self.kinds[collection]
	kind.field, kind.clientAssigned = field, clientAssigned
	self.kinds[collection] = kind
	return self
}

// withoutOnCreate makes the create response of a collection omit field. It returns the server for
// chaining.
func (self *crudServer) withoutOnCreate(collection, field string) *crudServer {
	self.mu.Lock()
	defer self.mu.Unlock()
	kind := self.kinds[collection]
	kind.omitOnCreate = field
	self.kinds[collection] = kind
	return self
}

// withParentField makes the server set field to the integer key of the parent item when it
// creates an item of a nested collection. It returns the server for chaining.
func (self *crudServer) withParentField(collection, field string) *crudServer {
	self.mu.Lock()
	defer self.mu.Unlock()
	kind := self.kinds[collection]
	kind.parentField = field
	self.kinds[collection] = kind
	return self
}

// withHook installs a hook that runs on every request after it is recorded. It returns the server
// for chaining.
func (self *crudServer) withHook(hook requestHook) *crudServer {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.hook = hook
	return self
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

// Count returns the number of stored items in a collection path, e.g. "vms" or
// "projects/1/variables".
func (self *crudServer) Count(collection string) int {
	self.mu.Lock()
	defer self.mu.Unlock()
	return len(self.collections[collection])
}

// Items returns a copy of the stored items of a collection path ordered by key.
func (self *crudServer) Items(collection string) []map[string]any {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.sortedItems(collection)
}

// lessKey orders keys numerically when both are integers, otherwise lexically.
func lessKey(a, b string) bool {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	if errA == nil && errB == nil {
		return na < nb
	}
	return a < b
}

func (self *crudServer) sortedItems(collection string) []map[string]any {
	keys := make([]string, 0, len(self.collections[collection]))
	for k := range self.collections[collection] {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return lessKey(keys[i], keys[j]) })
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		item := map[string]any{}
		for field, v := range self.collections[collection][k] {
			item[field] = v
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

// splitEscaped splits an escaped path below basePath into decoded segments. ok is false when a
// segment cannot be decoded or is empty.
func splitEscaped(rest string) ([]string, bool) {
	raw := strings.Split(strings.Trim(rest, "/"), "/")
	parts := make([]string, 0, len(raw))
	for _, seg := range raw {
		v, err := url.PathUnescape(seg)
		if err != nil || v == "" {
			return nil, false
		}
		parts = append(parts, v)
	}
	return parts, true
}

// collectionAt returns the items of the collection path parts, creating the map of a nested
// collection when its parent item exists. ok is false for an unknown collection or parent.
func (self *crudServer) collectionAt(parts []string) (map[string]map[string]any, bool) {
	if _, ok := self.kinds[parts[len(parts)-1]]; !ok {
		return nil, false
	}
	name := strings.Join(parts, "/")
	if items, ok := self.collections[name]; ok {
		return items, true
	}
	if len(parts) == 1 {
		return nil, false
	}
	parent, ok := self.collectionAt(parts[:len(parts)-2])
	if !ok {
		return nil, false
	}
	if _, ok := parent[parts[len(parts)-2]]; !ok {
		return nil, false
	}
	items := map[string]map[string]any{}
	self.collections[name] = items
	return items, true
}

// hasChildren reports whether any nested collection below the item path holds items.
func (self *crudServer) hasChildren(itemPath string) bool {
	for name, items := range self.collections {
		if strings.HasPrefix(name, itemPath+"/") && len(items) > 0 {
			return true
		}
	}
	return false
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
		RawPath:       r.URL.EscapedPath(),
		Authorization: r.Header.Get("Authorization"),
		Body:          recorded,
		Header:        r.Header.Clone(),
		RawQuery:      r.URL.RawQuery,
	})
	r.Body = io.NopCloser(bytes.NewReader(raw))

	if self.hook != nil {
		if status, body := self.hook(r); status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return
		}
	}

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

	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), self.basePath)
	if !ok {
		http.NotFound(w, r)
		return
	}
	parts, ok := splitEscaped(rest)
	if !ok {
		http.NotFound(w, r)
		return
	}

	if len(parts)%2 == 1 {
		items, ok := self.collectionAt(parts)
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, self.sortedItems(strings.Join(parts, "/")))
		case http.MethodPost:
			parent := ""
			if len(parts) > 1 {
				parent = parts[len(parts)-2]
			}
			self.create(w, r, items, self.kinds[parts[len(parts)-1]], parent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	collection := parts[:len(parts)-1]
	key := parts[len(parts)-1]
	items, ok := self.collectionAt(collection)
	if !ok {
		http.NotFound(w, r)
		return
	}
	item, found := items[key]
	if !found {
		http.NotFound(w, r)
		return
	}
	kind := self.kinds[collection[len(collection)-1]]
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, item)
	case http.MethodPatch, http.MethodPut:
		body := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "invalid JSON"})
			return
		}
		keyValue, id := item[kind.field], item["id"]
		for k, v := range body {
			if v == nil {
				delete(item, k)
				continue
			}
			item[k] = v
		}
		item[kind.field], item["id"] = keyValue, id
		writeJSON(w, http.StatusOK, item)
	case http.MethodDelete:
		if self.hasChildren(strings.Join(parts, "/")) {
			writeJSON(w, http.StatusConflict, map[string]any{"detail": "item has children"})
			return
		}
		delete(items, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// create stores the POST body as a new item of a collection, keyed as the collection's kind says.
func (self *crudServer) create(
	w http.ResponseWriter,
	r *http.Request,
	items map[string]map[string]any,
	kind collectionKind,
	parent string,
) {
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "invalid JSON"})
		return
	}
	self.nextID++
	key := strconv.Itoa(self.nextID)
	if kind.clientAssigned {
		v, ok := body[kind.field].(string)
		if !ok || v == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"detail": kind.field + " is required"})
			return
		}
		if _, dup := items[v]; dup {
			writeJSON(w, http.StatusConflict, map[string]any{"detail": kind.field + " exists"})
			return
		}
		key = v
	} else {
		body[kind.field] = self.nextID
	}
	body["id"] = self.nextID
	if kind.parentField != "" {
		n, err := strconv.Atoi(parent)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "parent key is not an integer"})
			return
		}
		body[kind.parentField] = n
	}
	items[key] = body
	response := make(map[string]any, len(body))
	for k, v := range body {
		if k != kind.omitOnCreate {
			response[k] = v
		}
	}
	writeJSON(w, http.StatusCreated, response)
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
