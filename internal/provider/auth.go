package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/go-resty/resty/v2"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// Operation names used to pick the OperationAuth of a request.
const (
	opList   = "list"
	opCreate = "create"
	opRead   = "read"
	opUpdate = "update"
	opDelete = "delete"
)

// authSettings is the resolved authentication and header configuration of one provider
// configuration. With no credential configured it reproduces the behaviour that predates
// spec-driven authentication: the token, when set, is sent as a bearer token on every request.
type authSettings struct {
	// token is the token attribute; in spec-driven mode it is the credential of every http bearer
	// scheme without an explicit entry.
	token string
	// credentials maps a security scheme name to its configured value.
	credentials map[string]string
	// schemes are the security schemes of the bound service's spec.
	schemes map[string]*spec.SecurityScheme
	// headers maps a lower-cased header name to its configured value.
	headers map[string]string
	// envPrefix is OPENAPI_ or OPENAPI_<SERVICE>_, used to name variables in messages.
	envPrefix string
}

// specDriven reports whether credentials select the authentication of each request from the
// spec. Without any credential the spec's security section is ignored.
func (self *authSettings) specDriven() bool {
	return self != nil && len(self.credentials) > 0
}

// active reports whether requests need the operation they belong to: credentials or headers are
// applied per operation.
func (self *authSettings) active() bool {
	return self != nil && (len(self.credentials) > 0 || len(self.headers) > 0)
}

// secrets returns every literal that must never appear in an error or a log: the token, every
// credential and header value, the password and base64 form of basic credentials, and the
// query-escaped form of every value. Longer values come first so that a value containing another
// is replaced whole.
func (self *authSettings) secrets() []string {
	if self == nil {
		return nil
	}
	set := map[string]bool{}
	add := func(v string) {
		if v == "" {
			return
		}
		for _, form := range secretForms(v) {
			set[form] = true
		}
	}
	add(self.token)
	for name, v := range self.credentials {
		add(v)
		if s := self.schemes[name]; s != nil && s.Kind == spec.SchemeBasic {
			if _, password, ok := strings.Cut(v, ":"); ok {
				add(password)
			}
			add(base64.StdEncoding.EncodeToString([]byte(v)))
		}
	}
	for _, v := range self.headers {
		add(v)
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// secretForms returns a secret as it may appear in text: literally, query-escaped,
// path-escaped, and JSON-escaped with and without HTML escaping (for secrets containing quotes,
// backslashes or control characters).
func secretForms(v string) []string {
	forms := []string{v, url.QueryEscape(v), url.PathEscape(v)}
	if b, err := json.Marshal(v); err == nil {
		forms = append(forms, string(b[1:len(b)-1]))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) == nil {
		text := strings.TrimSpace(buf.String())
		forms = append(forms, text[1:len(text)-1])
	}
	return forms
}

// queryRedaction returns a pattern matching the value of every query parameter that carries an
// API key, or nil when no scheme puts a key in the query string.
func (self *authSettings) queryRedaction() *regexp.Regexp {
	if self == nil {
		return nil
	}
	var names []string
	for _, s := range self.schemes {
		if s.Kind == spec.SchemeAPIKey && s.In == spec.APIKeyInQuery {
			names = append(names, regexp.QuoteMeta(url.QueryEscape(s.Param)))
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return regexp.MustCompile(`([?&](?:` + strings.Join(names, "|") + `)=)[^&#\s"']*`)
}

// digest summarises the credentials and headers so that two provider configurations that differ
// only in them are told apart, without keeping another copy of the values.
func (self *authSettings) digest() [sha256.Size]byte {
	if self == nil {
		return [sha256.Size]byte{}
	}
	var b strings.Builder
	for _, part := range []struct {
		kind string
		m    map[string]string
	}{{"credential", self.credentials}, {"header", self.headers}} {
		keys := make([]string, 0, len(part.m))
		for k := range part.m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s\x00%d:%s\x00%d:%s\x00", part.kind, len(k), k, len(part.m[k]), part.m[k])
		}
	}
	return sha256.Sum256([]byte(b.String()))
}

// requestAuth is what one request carries besides the client defaults.
type requestAuth struct {
	headers map[string]string
	query   map[string]string
	cookies []*http.Cookie
	bearer  string
	basic   *[2]string
}

// apply sets the headers, query parameters, cookies and authorization of a request.
func (self *requestAuth) apply(r *resty.Request) {
	if self == nil {
		return
	}
	for name, v := range self.headers {
		r.SetHeader(name, v)
	}
	for name, v := range self.query {
		r.SetQueryParam(name, v)
	}
	for _, c := range self.cookies {
		r.SetCookie(c)
	}
	if self.bearer != "" {
		r.SetAuthToken(self.bearer)
	}
	if self.basic != nil {
		r.SetBasicAuth(self.basic[0], self.basic[1])
	}
}

// operationLabel names an operation in messages, e.g. `create (POST /api/v1/vms/)`.
func operationLabel(name string, op *spec.OperationAuth) string {
	if op == nil {
		return name
	}
	return fmt.Sprintf("%s (%s %s)", name, op.Method, op.Path)
}

// prepare selects what a request of operation name carries. It never sends anything: an error
// means the request must not be made. Errors name operations, schemes and headers, never values.
func (self *authSettings) prepare(name string, op *spec.OperationAuth) (*requestAuth, error) {
	out := &requestAuth{}
	if self == nil {
		return out, nil
	}
	if op != nil && len(self.headers) > 0 {
		for _, h := range op.Headers {
			v, ok := self.headers[strings.ToLower(h.Name)]
			switch {
			case ok:
				if out.headers == nil {
					out.headers = map[string]string{}
				}
				out.headers[h.Name] = v
			case h.Required:
				return nil, fmt.Errorf("operation %s requires the header %q, which is not "+
					"configured: set it in the provider headers attribute or in %s. No API "+
					"request was made", operationLabel(name, op), h.Name,
					self.envPrefix+"HEADER_"+envSuffix(h.Name))
			}
		}
	}
	if !self.specDriven() || op == nil || len(op.Security) == 0 {
		return out, nil
	}
	reasons := make([]string, 0, len(op.Security))
	for i, alt := range op.Security {
		if len(alt) == 0 {
			return out, nil // anonymous access is acceptable
		}
		missing := self.unsatisfied(alt)
		if len(missing) == 0 {
			self.applyAlternative(out, alt)
			return out, nil
		}
		reasons = append(reasons, fmt.Sprintf("alternative %d [%s]: %s",
			i+1, strings.Join(alt, " AND "), strings.Join(missing, ", ")))
	}
	return nil, fmt.Errorf("operation %s requires authentication, but no security requirement "+
		"of the OpenAPI spec can be satisfied: %s. Set a credential for the schemes of one "+
		"alternative in the provider credentials attribute or in %sCREDENTIAL_<NAME>. No API "+
		"request was made", operationLabel(name, op), strings.Join(reasons, "; "), self.envPrefix)
}

// credential returns the credential of a scheme: its configured value or, for an http bearer
// scheme without one, the token.
func (self *authSettings) credential(s *spec.SecurityScheme) (string, bool) {
	if v, ok := self.credentials[s.Name]; ok {
		return v, true
	}
	if s.Kind == spec.SchemeBearer && self.token != "" {
		return self.token, true
	}
	return "", false
}

// unsatisfied explains, scheme by scheme, why an alternative cannot be applied; empty when it
// can.
func (self *authSettings) unsatisfied(alt spec.SecurityRequirement) []string {
	var missing []string
	writers := map[string][]string{}
	var slots []string
	for _, name := range alt {
		s := self.schemes[name]
		switch {
		case s == nil:
			missing = append(missing, fmt.Sprintf("%q is not declared in components.securitySchemes", name))
			continue
		case !s.Supported():
			missing = append(missing, fmt.Sprintf("%q has the unsupported type %s", name, s.Declared))
			continue
		}
		if _, ok := self.credential(s); !ok {
			missing = append(missing, fmt.Sprintf("no credential for %q", name))
		}
		slot := requestSlot(s)
		if _, seen := writers[slot]; !seen {
			slots = append(slots, slot)
		}
		writers[slot] = append(writers[slot], name)
	}
	for _, slot := range slots {
		if names := writers[slot]; len(names) > 1 {
			missing = append(missing, fmt.Sprintf("schemes %s all write the %s",
				quotedList(names), slot))
		}
	}
	return missing
}

// requestSlot names the part of a request a supported scheme writes, case-insensitively, e.g.
// `header "authorization"`. Two schemes of one alternative writing the same slot would overwrite
// each other, so such an alternative cannot be satisfied.
func requestSlot(s *spec.SecurityScheme) string {
	if s.Kind != spec.SchemeAPIKey {
		return `header "authorization"`
	}
	kind := s.In
	if kind == spec.APIKeyInQuery {
		kind = "query parameter"
	}
	return fmt.Sprintf("%s %q", kind, strings.ToLower(s.Param))
}

// quotedList renders names as "a", "b".
func quotedList(names []string) string {
	q := make([]string, 0, len(names))
	for _, n := range names {
		q = append(q, fmt.Sprintf("%q", n))
	}
	return strings.Join(q, ", ")
}

// applyAlternative adds every scheme of a satisfiable alternative to a request.
func (self *authSettings) applyAlternative(out *requestAuth, alt spec.SecurityRequirement) {
	for _, name := range alt {
		s := self.schemes[name]
		v, _ := self.credential(s)
		switch s.Kind {
		case spec.SchemeBearer:
			out.bearer = v
		case spec.SchemeBasic:
			user, password, _ := strings.Cut(v, ":")
			out.basic = &[2]string{user, password}
		case spec.SchemeAPIKey:
			switch s.In {
			case spec.APIKeyInHeader:
				if out.headers == nil {
					out.headers = map[string]string{}
				}
				out.headers[s.Param] = v
			case spec.APIKeyInQuery:
				if out.query == nil {
					out.query = map[string]string{}
				}
				out.query[s.Param] = v
			case spec.APIKeyInCookie:
				out.cookies = append(out.cookies, &http.Cookie{Name: s.Param, Value: v})
			}
		}
	}
}

// pick returns the OperationAuth of an operation name.
func pick(ra *spec.ResourceAuth, name string) *spec.OperationAuth {
	if ra == nil {
		return nil
	}
	switch name {
	case opList:
		return ra.List
	case opCreate:
		return ra.Create
	case opRead:
		return ra.Read
	case opUpdate:
		return ra.Update
	case opDelete:
		return ra.Delete
	}
	return nil
}

// resourceAuthKey is the context key of the operations of the resource a request belongs to.
type resourceAuthKey struct{}

// resourceAuthValue wraps the operations so that a resource without declarations (nil) is told
// apart from a context that carries nothing.
type resourceAuthValue struct{ auth *spec.ResourceAuth }

// withResourceAuth records the operations of the resource or data source making requests.
func withResourceAuth(ctx context.Context, ra *spec.ResourceAuth) context.Context {
	return context.WithValue(ctx, resourceAuthKey{}, resourceAuthValue{auth: ra})
}

// resourceAuthFrom returns the operations recorded by withResourceAuth.
func resourceAuthFrom(ctx context.Context) (*spec.ResourceAuth, bool) {
	v, ok := ctx.Value(resourceAuthKey{}).(resourceAuthValue)
	return v.auth, ok
}

// errNoOperation is returned when a request is attempted without the operation it belongs to
// while credentials or headers are configured.
var errNoOperation = errors.New("internal error: the request does not name its OpenAPI " +
	"operation, so its credentials and headers cannot be selected. No API request was made; " +
	"please report this issue to the provider developers")

// envSuffix maps a scheme or header name to an environment variable suffix: upper case, every
// character other than A-Z and 0-9 replaced with "_".
func envSuffix(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, strings.ToUpper(name))
}

// envSuffixes maps each name to its environment variable suffix, leaving out every name whose
// suffix is shared with another name: such variables would be ambiguous, so they are ignored.
func envSuffixes(names []string) map[string]string {
	owners := map[string][]string{}
	for _, n := range names {
		s := envSuffix(n)
		owners[s] = append(owners[s], n)
	}
	out := map[string]string{}
	for s, ns := range owners {
		if len(ns) == 1 {
			out[ns[0]] = s
		}
	}
	return out
}
