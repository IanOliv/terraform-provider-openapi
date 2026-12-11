package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pb33f/libopenapi"
	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
	yaml "go.yaml.in/yaml/v4"
)

// ManifestVersion is the only service manifest format version this provider understands.
const ManifestVersion = "1.0"

// ManifestHTTPTimeout bounds every HTTP(S) download of a service manifest or of a spec it lists.
const ManifestHTTPTimeout = 30 * time.Second

// MaxManifestBytes caps the size of a downloaded service manifest.
const MaxManifestBytes = 1 << 20

// MaxSpecBytes caps the size of a spec downloaded in manifest mode.
const MaxSpecBytes = 32 << 20

// manifestNameRE validates service names and non-empty service prefixes.
var manifestNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Manifest is a validated service manifest. Services are sorted by name.
type Manifest struct {
	Version  string
	Services []ManifestService
}

// ManifestService is one validated service entry of a manifest.
type ManifestService struct {
	// Name is the service name, the key of the entry under `services`.
	Name string
	// Spec is the spec location exactly as written in the manifest.
	Spec string
	// ResolvedSpec is the spec location resolved against the manifest location: an absolute
	// local path or an absolute HTTP(S) URL.
	ResolvedSpec string
	// Prefix is the effective service prefix: the declared value, or the service name when the
	// key is absent. It may be empty.
	Prefix string
}

// ServiceNames returns the service names in ascending order.
func (self *Manifest) ServiceNames() []string {
	names := make([]string, 0, len(self.Services))
	for _, s := range self.Services {
		names = append(names, s.Name)
	}
	return names
}

// rawManifest mirrors the manifest file for strict decoding.
type rawManifest struct {
	Version  yaml.Node             `yaml:"version"`
	Services map[string]rawService `yaml:"services"`
}

// rawService mirrors one service entry for strict decoding. Pointers distinguish an absent
// key from an empty value.
type rawService struct {
	Spec   *string `yaml:"spec"`
	Prefix *string `yaml:"prefix"`
}

// LoadManifest reads a service manifest from a local path or an HTTP(S) URL, validates it and
// resolves every spec location against the manifest location.
func LoadManifest(source string) (*Manifest, error) {
	data, err := fetchSource(source, ManifestHTTPTimeout, MaxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("reading manifest %s: %w", RedactURL(source), err)
	}
	m, err := ParseManifest(data, source)
	if err != nil {
		return nil, fmt.Errorf("invalid manifest %s: %w", RedactURL(source), err)
	}
	return m, nil
}

// ParseManifest decodes and validates manifest bytes. source is the manifest location and is
// used only to resolve relative spec locations.
func ParseManifest(data []byte, source string) (*Manifest, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var raw rawManifest
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the manifest is empty")
		}
		return nil, fmt.Errorf("decoding: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("the manifest must contain exactly one YAML document")
	}

	if raw.Version.Kind == 0 {
		return nil, fmt.Errorf("`version` is required and must be %q", ManifestVersion)
	}
	if raw.Version.Kind != yaml.ScalarNode || raw.Version.ShortTag() != "!!str" ||
		raw.Version.Value != ManifestVersion {
		return nil, fmt.Errorf(
			"unsupported `version` %q: it must be the string %q (quote it in YAML)",
			raw.Version.Value, ManifestVersion)
	}
	if len(raw.Services) == 0 {
		return nil, errors.New("`services` is required and must declare at least one service")
	}

	names := make([]string, 0, len(raw.Services))
	for name := range raw.Services {
		names = append(names, name)
	}
	sort.Strings(names)

	m := &Manifest{Version: ManifestVersion, Services: make([]ManifestService, 0, len(names))}
	for _, name := range names {
		svc, err := validateService(name, raw.Services[name], source)
		if err != nil {
			return nil, err
		}
		m.Services = append(m.Services, svc)
	}
	if err := checkServiceEnvNamespaces(names); err != nil {
		return nil, err
	}
	return m, nil
}

// serviceEnvInfixes are the per-service variable families whose names continue with a free
// scheme or header name: OPENAPI_<SERVICE>_CREDENTIAL_<NAME> and OPENAPI_<SERVICE>_HEADER_<NAME>.
var serviceEnvInfixes = []string{"CREDENTIAL", "HEADER"}

// checkServiceEnvNamespaces rejects two services whose environment variables can be the same
// variable. Service "foo_credential" reads OPENAPI_FOO_CREDENTIAL_TOKEN as its token, which is
// also the credential of scheme "token" of service "foo". Any service whose upper-cased name
// equals or starts with <OTHER>_CREDENTIAL or <OTHER>_HEADER is refused. The fixed variables
// _URL, _TOKEN and _INSECURE cannot overlap by themselves: a longer service name always adds a
// segment before them, and the only free-form continuations are the two families above.
func checkServiceEnvNamespaces(names []string) error {
	for _, owner := range names {
		for _, other := range names {
			if owner == other {
				continue
			}
			for _, infix := range serviceEnvInfixes {
				prefix := strings.ToUpper(owner) + "_" + infix
				if strings.HasPrefix(strings.ToUpper(other), prefix) {
					return fmt.Errorf("services %q and %q cannot both be declared: the "+
						"environment variables of %q (OPENAPI_%s_*) overlap the "+
						"OPENAPI_%s_* variables of %q, so one service could read the other's "+
						"credentials; rename one of the services",
						owner, other, other, strings.ToUpper(other), prefix, owner)
				}
			}
		}
	}
	return nil
}

// validateService checks one service entry and resolves its spec location.
func validateService(name string, raw rawService, manifestSource string) (ManifestService, error) {
	if !manifestNameRE.MatchString(name) {
		return ManifestService{}, fmt.Errorf(
			"invalid service name %q: it must match %s", name, manifestNameRE.String())
	}
	if raw.Spec == nil || strings.TrimSpace(*raw.Spec) == "" {
		return ManifestService{}, fmt.Errorf(
			"service %q: `spec` is required and must be a local path or an HTTP(S) URL", name)
	}
	prefix := name
	if raw.Prefix != nil {
		prefix = *raw.Prefix
		if prefix != "" && !manifestNameRE.MatchString(prefix) {
			return ManifestService{}, fmt.Errorf(
				"service %q: invalid `prefix` %q: it must match %s or be empty",
				name, prefix, manifestNameRE.String())
		}
	}
	resolved, err := resolveSpecLocation(manifestSource, *raw.Spec)
	if err != nil {
		return ManifestService{}, fmt.Errorf("service %q: %w", name, err)
	}
	return ManifestService{Name: name, Spec: *raw.Spec, ResolvedSpec: resolved, Prefix: prefix}, nil
}

// resolveSpecLocation resolves a spec location written in a manifest. Absolute HTTP(S) URLs are
// kept. Otherwise the location is resolved against the manifest URL, or against the directory of
// the manifest file, never against the working directory.
func resolveSpecLocation(manifestSource, specLocation string) (string, error) {
	specURL, err := parseLocation(specLocation)
	if err != nil {
		return "", fmt.Errorf("`spec` %q: %w", RedactURL(specLocation), err)
	}
	if specURL != nil {
		return specURL.String(), nil
	}

	base, err := parseLocation(manifestSource)
	if err != nil {
		return "", fmt.Errorf("manifest location %s: %w", RedactURL(manifestSource), err)
	}
	if base != nil {
		ref, err := url.Parse(filepath.ToSlash(specLocation))
		if err != nil {
			return "", fmt.Errorf("invalid relative `spec` %q", specLocation)
		}
		return base.ResolveReference(ref).String(), nil
	}

	if filepath.IsAbs(specLocation) {
		return filepath.Clean(specLocation), nil
	}
	manifestPath, err := filepath.Abs(manifestSource)
	if err != nil {
		return "", fmt.Errorf("resolving manifest directory: %w", err)
	}
	return filepath.Join(filepath.Dir(manifestPath), specLocation), nil
}

// LoadModelWithTimeout fetches and parses an OpenAPI 3.x spec from a resolved local path or
// HTTP(S) URL. HTTP(S) downloads are bounded by ManifestHTTPTimeout and errors never contain the
// user-info component of the URL. Legacy single-spec mode uses LoadModel instead.
func LoadModelWithTimeout(source string) (*libopenapi.DocumentModel[v3high.Document], error) {
	data, err := fetchSource(source, ManifestHTTPTimeout, MaxSpecBytes)
	if err != nil {
		return nil, err
	}
	return buildModel(data)
}

// fetchSource reads raw bytes from a local path or from an HTTP(S) URL with the given timeout.
// A download larger than maxBytes is an error. The returned error never contains the URL.
func fetchSource(source string, timeout time.Duration, maxBytes int64) ([]byte, error) {
	u, err := parseLocation(source)
	if err != nil {
		return nil, err
	}
	if u == nil {
		data, err := os.ReadFile(source)
		if err != nil {
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				return nil, fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
			}
			return nil, err
		}
		return data, nil
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(u.String()) //nolint:gosec // The location is operator-provided configuration.
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			if urlErr.Timeout() {
				return nil, fmt.Errorf("download timed out after %s", timeout)
			}
			return nil, urlErr.Err
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeds the %d byte limit", maxBytes)
	}
	return data, nil
}

// parseLocation decides whether a manifest or spec location is local or remote. It returns nil
// for a local path and the parsed URL for an HTTP(S) URL. The scheme is matched
// case-insensitively; any other scheme, or an HTTP(S) URL without a host, is an error. A
// location is treated as a URL only when it contains "://".
func parseLocation(location string) (*url.URL, error) {
	if !strings.Contains(location, "://") {
		return nil, nil
	}
	u, err := url.Parse(location)
	if err != nil {
		return nil, errors.New("must be a local path or an HTTP(S) URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return nil, errors.New("must be a local path or an HTTP(S) URL")
	}
	u.Scheme = scheme
	return u, nil
}

// RedactURL returns a URL without its user-info, query string and fragment, which may carry
// credentials or signatures. Values without "://" (local paths) are returned unchanged.
func RedactURL(source string) string {
	if !strings.Contains(source, "://") {
		return source
	}
	u, err := url.Parse(source)
	if err != nil {
		// Unparseable: drop the query, the fragment and everything between the scheme and the
		// last '@' to be safe.
		scheme, rest, _ := strings.Cut(source, "://")
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		if i := strings.LastIndex(rest, "@"); i >= 0 {
			rest = rest[i+1:]
		}
		return scheme + "://" + rest
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
