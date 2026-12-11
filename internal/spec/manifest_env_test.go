package spec

import (
	"strings"
	"testing"
)

func manifestWith(names ...string) string {
	var b strings.Builder
	b.WriteString("version: \"1.0\"\nservices:\n")
	for _, n := range names {
		b.WriteString("  " + n + ":\n    spec: ./" + n + ".yaml\n")
	}
	return b.String()
}

func TestParseManifest_ServiceEnvNamespacesOverlap(t *testing.T) {
	for _, pair := range [][2]string{
		{"foo", "foo_credential"},
		{"foo", "foo_credential_x"},
		{"foo", "foo_credentials"},
		{"foo", "foo_header"},
		{"foo", "foo_header_region"},
		{"a_b", "a_b_header"},
	} {
		_, err := ParseManifest([]byte(manifestWith(pair[0], pair[1])), "/etc/manifest.yaml")
		if err == nil || !strings.Contains(err.Error(), `"`+pair[0]+`"`) ||
			!strings.Contains(err.Error(), `"`+pair[1]+`"`) || !strings.Contains(err.Error(), "overlap") {
			t.Errorf("%v: err = %v", pair, err)
		}
	}
}

func TestParseManifest_ServiceEnvNamespacesDistinct(t *testing.T) {
	for _, names := range [][]string{
		{"foo", "foo_bar"},
		{"foo", "foo_url"},
		{"foo", "foo_token"},
		{"foo", "foo_insecure"},
		{"foo", "foocredential"},
		{"credential", "header"},
		{"foo", "bar_credential"},
	} {
		if _, err := ParseManifest([]byte(manifestWith(names...)), "/etc/manifest.yaml"); err != nil {
			t.Errorf("%v: %v", names, err)
		}
	}
}
