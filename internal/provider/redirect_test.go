package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// recorder is an httptest server recording every request; handler answers it.
type recorder struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func newRecorder(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *recorder {
	t.Helper()
	rec := &recorder{}
	rec.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.reqs = append(rec.reqs, r.Clone(r.Context()))
		rec.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(rec.srv.Close)
	return rec
}

func (self *recorder) requests() []*http.Request {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]*http.Request(nil), self.reqs...)
}

func okJSON(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`[]`))
}

func redirectTo(target string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}
}

// redirectAuth configures an apiKey in a header and one in the query string, plus a header.
func redirectAuth() (*authSettings, *spec.ResourceAuth) {
	a := &authSettings{schemes: testSchemes(),
		credentials: map[string]string{"hkey": "redirect-hkey", "qkey": "redirect-qkey"},
		headers:     map[string]string{"x-trace": "redirect-trace"}}
	ra := &spec.ResourceAuth{List: &spec.OperationAuth{Method: "GET", Path: "/x/",
		Security: []spec.SecurityRequirement{{"hkey", "qkey"}},
		Headers:  []spec.HeaderParam{{Name: "X-Trace"}}}}
	return a, ra
}

func TestRedirect_CrossOriginRefused(t *testing.T) {
	other := newRecorder(t, okJSON)
	first := newRecorder(t, redirectTo(other.srv.URL+"/x/"))
	a, ra := redirectAuth()
	c := authClient(t, first.srv.URL, a)
	_, err := c.List(withResourceAuth(t.Context(), ra), "/x/", time.Second)
	if err == nil || !errors.Is(err, errRedirectRefused) {
		t.Fatalf("err = %v, want the refused redirect", err)
	}
	if strings.Contains(err.Error(), other.srv.URL) || strings.Contains(err.Error(), "redirect-qkey") {
		t.Errorf("error names a URL or a secret: %s", err)
	}
	if n := len(other.requests()); n != 0 {
		t.Errorf("the other origin received %d requests, want 0", n)
	}
	if n := len(first.requests()); n != 1 {
		t.Errorf("the API received %d requests, want 1", n)
	}
}

func TestRedirect_SameOriginFollowedWithoutReferer(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/x/" {
			http.Redirect(w, r, "/y/?"+r.URL.RawQuery, http.StatusFound)
			return
		}
		okJSON(w, r)
	})
	a, ra := redirectAuth()
	c := authClient(t, rec.srv.URL, a)
	if _, err := c.List(withResourceAuth(t.Context(), ra), "/x/", time.Second); err != nil {
		t.Fatalf("List: %v", err)
	}
	reqs := rec.requests()
	if len(reqs) != 2 || reqs[1].URL.Path != "/y/" {
		t.Fatalf("requests = %d, want the redirect followed", len(reqs))
	}
	if ref := reqs[1].Header.Get("Referer"); ref != "" {
		t.Errorf("Referer sent on redirect: %q", ref)
	}
	if reqs[1].Header.Get("X-API-Key") != "redirect-hkey" || reqs[1].Header.Get("X-Trace") != "redirect-trace" {
		t.Errorf("same-origin redirect lost its headers: %v", reqs[1].Header)
	}
}

func TestRedirect_TooMany(t *testing.T) {
	rec := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/x/", http.StatusFound)
	})
	a, ra := redirectAuth()
	c := authClient(t, rec.srv.URL, a)
	if _, err := c.List(withResourceAuth(t.Context(), ra), "/x/", 5*time.Second); err == nil ||
		!strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Errorf("err = %v", err)
	}
}

func TestRedirect_LegacyUnchanged(t *testing.T) {
	other := newRecorder(t, okJSON)
	first := newRecorder(t, redirectTo(other.srv.URL+"/x/"))
	c, err := NewClient(first.srv.URL, "legacy-redirect-token", false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.List(t.Context(), "/x/", time.Second); err != nil {
		t.Fatalf("List: %v", err)
	}
	reqs := other.requests()
	if len(reqs) != 1 {
		t.Fatalf("the redirect target received %d requests, want 1 (followed as before)", len(reqs))
	}
	// As before, header forwarding is left to the Go client: it keeps Authorization when only
	// the port changes, which this legacy configuration still does.
	if got := reqs[0].Header.Get("Authorization"); got != "Bearer legacy-redirect-token" {
		t.Errorf("Authorization = %q, want the unchanged Go client behaviour", got)
	}
}
