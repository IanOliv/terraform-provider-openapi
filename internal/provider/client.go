package provider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-resty/resty/v2"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// conflictMaxAttempts is the number of times Delete retries on HTTP 409 Conflict.
// Copied from aria provider internal/provider/utils_client_core.go DeleteIt().
const conflictMaxAttempts = 60

// Client wraps resty with auth and structured logging following aria conventions.
type Client struct {
	host     string
	token    string
	insecure bool
	resty    *resty.Client
	okLevel  string
	koLevel  string
	// auth selects the credentials and headers of each request; nil sends only the token.
	auth *authSettings
	// secrets are scrubbed from every error and log; queryKeys matches API keys in URLs.
	secrets   []string
	queryKeys *regexp.Regexp
}

// userAgentPrefix starts the User-Agent of every request; the provider version follows.
const userAgentPrefix = "terraform-provider-openapi/"

// clientOptions are the settings a Client is built from.
type clientOptions struct {
	host, token, okLevel, koLevel, version string
	insecure                               bool
	auth                                   *authSettings
}

// NewClient creates a resty-backed Client configured with auth and TLS settings.
// No global HTTP timeout is set; context deadlines are the sole enforcement mechanism.
func NewClient(host, token string, insecure bool, okLevel, koLevel string) (*Client, error) {
	return newClient(clientOptions{
		host: host, token: token, insecure: insecure, okLevel: okLevel, koLevel: koLevel,
	})
}

// newClient creates a Client. Without credentials the token is the bearer token of every
// request; with credentials each request carries what its operation's security requirement
// selects, and the token only stands in for http bearer schemes without a credential.
func newClient(o clientOptions) (*Client, error) {
	if o.okLevel == "" {
		o.okLevel = "TRACE"
	}
	if o.koLevel == "" {
		o.koLevel = "ERROR"
	}
	if o.version == "" {
		o.version = "dev"
	}
	auth := o.auth
	if auth == nil {
		auth = &authSettings{}
	}
	auth.token = o.token

	rc := resty.New()
	rc.SetBaseURL(o.host)
	rc.SetTLSClientConfig(&tls.Config{InsecureSkipVerify: o.insecure}) //nolint:gosec
	rc.SetHeader("User-Agent", userAgentPrefix+o.version)
	if o.token != "" && !auth.specDriven() {
		rc.SetAuthToken(o.token)
	}
	if auth.active() {
		rc.SetRedirectPolicy(resty.RedirectPolicyFunc(sameOriginRedirects))
	}

	return &Client{
		host:      o.host,
		token:     o.token,
		insecure:  o.insecure,
		resty:     rc,
		okLevel:   o.okLevel,
		koLevel:   o.koLevel,
		auth:      auth,
		secrets:   auth.secrets(),
		queryKeys: auth.queryRedaction(),
	}, nil
}

// maxRedirects matches the limit of the Go HTTP client used when no policy is set.
const maxRedirects = 10

// errRedirectRefused is returned for a redirect to another origin while credentials or headers
// are configured. It names no URL.
var errRedirectRefused = errors.New("the API answered with a redirect to another origin " +
	"(scheme, host or port), or from https to http; it was refused because configured " +
	"credentials and headers are only sent to the configured API URL. Set url to the final " +
	"API location")

// sameOriginRedirects follows redirects that keep the scheme, host and port of the first
// request, and drops the Referer header, which would repeat a query string API key. The Go
// client strips only Authorization and Cookie when the host changes, so API keys in other headers
// and configured headers would otherwise reach another origin.
func sameOriginRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if len(via) == 0 {
		return nil
	}
	first := via[0].URL
	if !strings.EqualFold(req.URL.Scheme, first.Scheme) || !strings.EqualFold(req.URL.Host, first.Host) {
		return errRedirectRefused
	}
	req.Header.Del("Referer")
	return nil
}

// requestAuth selects what a request of the named operation carries, from the operations the
// context records. Without credentials and headers nothing is needed. An error means no request
// may be made.
func (self *Client) requestAuth(ctx context.Context, name string) (*requestAuth, error) {
	if !self.auth.active() {
		return nil, nil
	}
	ra, ok := resourceAuthFrom(ctx)
	if !ok {
		return nil, errNoOperation
	}
	return self.auth.prepare(name, pick(ra, name))
}

// newRequest starts a request carrying the context and the selected authentication.
func (self *Client) newRequest(ctx context.Context, ra *requestAuth) *resty.Request {
	r := self.resty.R().SetContext(ctx)
	ra.apply(r)
	return r
}

// scrub removes every secret and every query string API key from text.
func (self *Client) scrub(text string) string {
	text = string(scrubSecrets([]byte(text), self.secrets))
	if self.queryKeys != nil {
		text = self.queryKeys.ReplaceAllString(text, "${1}[REDACTED]")
	}
	return text
}

// redactedError is an error whose text had secrets removed; it still unwraps to the original.
type redactedError struct {
	msg string
	err error
}

func (self *redactedError) Error() string { return self.msg }
func (self *redactedError) Unwrap() error { return self.err }

// sanitize returns err with every secret removed from its text. Transport errors quote the full
// request URL, query string included.
func (self *Client) sanitize(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errRedirectRefused) {
		return errRedirectRefused // the transport error would quote the redirect URL
	}
	msg := err.Error()
	if clean := self.scrub(msg); clean != msg {
		return &redactedError{msg: clean, err: err}
	}
	return err
}

// Create POSTs body to path and returns the decoded response.
func (self *Client) Create(
	ctx context.Context,
	path string,
	body map[string]any,
) (map[string]any, error) {
	ra, err := self.requestAuth(ctx, opCreate)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", path, err)
	}
	var result map[string]any
	resp, err := self.newRequest(ctx, ra).SetBody(body).SetResult(&result).Post(path)
	if err = self.handle(ctx, resp, err, http.StatusCreated, http.StatusOK); err != nil {
		return nil, fmt.Errorf("POST %s: %w", path, err)
	}
	return result, nil
}

// Read GETs path and returns the decoded response. Returns found=false on 404.
// readTimeout is applied as a per-call sub-context deadline (bounded by the parent ctx deadline).
func (self *Client) Read(ctx context.Context, path string, readTimeout time.Duration) (map[string]any, bool, error) {
	ra, err := self.requestAuth(ctx, opRead)
	if err != nil {
		return nil, false, fmt.Errorf("GET %s: %w", path, err)
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	var result map[string]any
	resp, err := self.newRequest(ctx, ra).SetResult(&result).Get(path)
	if err != nil {
		return nil, false, fmt.Errorf("GET %s: %w", path, self.sanitize(err))
	}
	if resp.StatusCode() == http.StatusNotFound {
		self.logCall(ctx, self.okLevel, resp, nil)
		return nil, false, nil
	}
	if err = self.handle(ctx, resp, err, http.StatusOK); err != nil {
		return nil, false, fmt.Errorf("GET %s: %w", path, err)
	}
	return result, true, nil
}

// Update sends body to path using the given HTTP method (PUT or PATCH).
func (self *Client) Update(
	ctx context.Context,
	path, method string,
	body map[string]any,
) (map[string]any, error) {
	ra, err := self.requestAuth(ctx, opUpdate)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	var result map[string]any
	resp, err := self.newRequest(ctx, ra).SetBody(body).SetResult(&result).Execute(method, path)
	if err = self.handle(ctx, resp, err, http.StatusOK); err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	return result, nil
}

// List GETs the collection path and returns items as a slice of maps.
// Handles both a direct JSON array response and an object wrapping an array in any of its top-level
// keys (e.g. {"results": [...]} or {"items": [...]}).
// readTimeout is applied as a per-call sub-context deadline (bounded by the parent ctx deadline).
func (self *Client) List(ctx context.Context, path string, readTimeout time.Duration) ([]map[string]any, error) {
	ra, err := self.requestAuth(ctx, opList)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	var raw any
	resp, err := self.newRequest(ctx, ra).SetResult(&raw).Get(path)
	if err = self.handle(ctx, resp, err, http.StatusOK); err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	return extractList(raw), nil
}

// extractList normalises a decoded JSON value into a flat slice of maps.
func extractList(v any) []map[string]any {
	switch t := v.(type) {
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		// Keys are visited in sorted order so the chosen array does not depend on map iteration.
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if arr, ok := t[k].([]any); ok {
				out := make([]map[string]any, 0, len(arr))
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						out = append(out, m)
					}
				}
				return out
			}
		}
	}
	return nil
}

// Delete sends a DELETE request to path, retrying on 409 Conflict and polling until gone.
// The outer ctx carries the delete operation deadline; readTimeout bounds each individual
// polling GET so one hung request cannot exhaust the whole delete budget.
// All sleeps respect context cancellation so the x-timeout deadline is honoured.
// Copied/modified from aria provider internal/provider/utils_client_core.go DeleteIt().
func (self *Client) Delete(ctx context.Context, path string, readTimeout time.Duration) error {
	// Both the DELETE and the polling GET must be authorised before the first request.
	ra, err := self.requestAuth(ctx, opDelete)
	if err != nil {
		return fmt.Errorf("DELETE %s: %w", path, err)
	}
	if _, err := self.requestAuth(ctx, opRead); err != nil {
		return fmt.Errorf("DELETE %s poll: %w", path, err)
	}
	for attempt := 0; attempt <= conflictMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("DELETE %s: %w", path, err)
		}
		resp, err := self.newRequest(ctx, ra).Delete(path)
		if err == nil && resp != nil && resp.StatusCode() == http.StatusNotFound {
			self.logCall(ctx, self.okLevel, resp, nil)
			return nil
		}
		if err = self.handle(ctx, resp, err, http.StatusNoContent, http.StatusOK); err != nil {
			if attempt < conflictMaxAttempts && resp != nil &&
				resp.StatusCode() == http.StatusConflict {
				select {
				case <-ctx.Done():
					return fmt.Errorf("DELETE %s: %w", path, ctx.Err())
				case <-time.After(3 * time.Second):
				}
				continue
			}
			return fmt.Errorf("DELETE %s: %w", path, err)
		}

		for retry := range []int{0, 1, 2, 3, 4} {
			if retry > 0 {
				select {
				case <-ctx.Done():
					return fmt.Errorf("DELETE %s poll: %w", path, ctx.Err())
				case <-time.After(time.Duration(retry) * time.Second):
				}
			}
			_, found, err := self.Read(ctx, path, readTimeout)
			if err != nil {
				return fmt.Errorf("DELETE %s poll: %w", path, err)
			}
			if !found {
				return nil
			}
		}
	}
	return fmt.Errorf(
		"DELETE %s: resource still present after %d attempts",
		path,
		conflictMaxAttempts)
}

// handle checks the response status against expected codes, logs the call, and returns a
// descriptive error if the status does not match.
func (self *Client) handle(
	ctx context.Context,
	resp *resty.Response,
	err error,
	expected ...int,
) error {
	if err != nil {
		err = self.sanitize(err)
		self.logCall(ctx, self.koLevel, resp, err)
		return err
	}
	if !codeIn(resp.StatusCode(), expected) {
		err = fmt.Errorf("HTTP %d: %s", resp.StatusCode(),
			self.scrub(errorBody(resp.Body(), self.secretsWithToken()...)))
	}
	level := self.okLevel
	if err != nil {
		level = self.koLevel
	}
	self.logCall(ctx, level, resp, err)
	return err
}

// maxErrorBodyBytes caps the response body text placed in an error, and therefore in a
// Terraform diagnostic.
const maxErrorBodyBytes = 4096

// secretsWithToken returns the scrub list, which always holds the token when one is set.
func (self *Client) secretsWithToken() []string {
	if len(self.secrets) == 0 {
		return []string{self.token}
	}
	return self.secrets
}

// errorBody returns the response body for an error message. Every secret, such as the client's
// token or a configured credential, is scrubbed from any body, sensitive JSON keys are redacted
// with the same rules as the logs, JSON is compacted, and the text is truncated to
// maxErrorBodyBytes.
func errorBody(body []byte, secrets ...string) string {
	body = scrubSecrets(body, secrets)
	text := string(body)
	var data any
	if json.Unmarshal(body, &data) == nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if enc.Encode(redactSensitiveKeys(data)) == nil {
			text = string(scrubSecrets(buf.Bytes(), secrets))
		}
	}
	text = strings.TrimSpace(text)
	if len(text) <= maxErrorBodyBytes {
		return text
	}
	cut := maxErrorBodyBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + " ... (truncated)"
}

// logCall emits a structured log entry for an API call at the given level.
// Copied/modified from aria provider internal/provider/utils_client_core.go LogAPIResponseInfo().
func (self *Client) logCall(ctx context.Context, level string, resp *resty.Response, err error) {
	if resp == nil {
		fields := map[string]any{"error": self.scrub(fmt.Sprintf("%v", err))}
		tflog.Error(ctx, "API call failed (no response)", fields)
		return
	}

	req := resp.Request
	requestBody, reqErr := json.MarshalIndent(req.Body, "", "\t")
	if reqErr != nil {
		requestBody = []byte("<body>")
	}
	requestBody = redactJSON(requestBody, self.secretsWithToken()...)
	responseBody := redactJSON(resp.Body(), self.secretsWithToken()...)

	errStr := "<nil>"
	if err != nil {
		errStr = self.scrub(err.Error())
	}

	msg := strings.Join([]string{
		"",
		"Request Info:",
		fmt.Sprintf("  URL         : %s", self.scrub(req.URL)),
		fmt.Sprintf("  Method      : %s", req.Method),
		fmt.Sprintf("  Body        : %s", requestBody),
		"Response Info:",
		fmt.Sprintf("  Error       : %s", errStr),
		fmt.Sprintf("  Status Code : %d", resp.StatusCode()),
		fmt.Sprintf("  Status      : %s", resp.Status()),
		fmt.Sprintf("  Time        : %s", resp.Time()),
		fmt.Sprintf("  Body        : %s", responseBody),
	}, "\n")
	msg = self.scrub(msg)

	switch level {
	case "DEBUG":
		tflog.Debug(ctx, msg)
	case "INFO":
		tflog.Info(ctx, msg)
	case "WARN":
		tflog.Warn(ctx, msg)
	case "ERROR":
		tflog.Error(ctx, msg)
	default:
		tflog.Trace(ctx, msg)
	}
}
