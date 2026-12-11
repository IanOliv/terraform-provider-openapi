package spec

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// baselineFixtures are the committed OpenAPI fixtures without discovery-control extensions. Their
// discovery output was recorded in testdata/baseline/ before x-tf-exclude, x-tf-name and
// x-tf-field-name existed, so the comparison proves those extensions change nothing by default.
var baselineFixtures = []string{
	"testdata/ordering.yaml",
	"testdata/schema_components.yaml",
	"testdata/timeouts.yaml",
	"testdata/validation.yaml",
	"testdata/widgets.yaml",
	"testdata/manifest/schemas/compute.yaml",
	"testdata/manifest/schemas/network.yaml",
	"../provider/testdata/acc_compute.yaml",
	"../provider/testdata/acc_legacy.yaml",
	"../provider/testdata/acc_network.yaml",
	"../provider/testdata/compute.yaml",
	"../provider/testdata/legacy.yaml",
	"../provider/testdata/network.yaml",
}

// baselineGoldenPath maps a fixture path to its recorded discovery output.
func baselineGoldenPath(fixture string) string {
	name := strings.TrimSuffix(fixture, ".yaml")
	name = strings.TrimPrefix(name, "../")
	name = strings.TrimPrefix(name, "testdata/")
	name = strings.ReplaceAll(name, "/", "__")
	return filepath.Join("testdata", "baseline", name+".json")
}

// TestDiscoverResources_BaselineUnchanged compares the discovery output of every extension-free
// fixture, names, fields and order included, with the output recorded before discovery controls.
// Set UPDATE_BASELINE=1 only to record a deliberate, reviewed change.
func TestDiscoverResources_BaselineUnchanged(t *testing.T) {
	for _, fixture := range baselineFixtures {
		t.Run(fixture, func(t *testing.T) {
			raw, err := os.ReadFile(fixture)
			if err != nil {
				t.Fatalf("read %s: %v", fixture, err)
			}
			specs, err := DiscoverResources(parseSpec(t, string(raw)))
			if err != nil {
				t.Fatalf("DiscoverResources: %v", err)
			}
			got, err := json.MarshalIndent(specs, "", "  ")
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			got = append(got, '\n')
			golden := baselineGoldenPath(fixture)
			if os.Getenv("UPDATE_BASELINE") == "1" {
				if err := os.MkdirAll(filepath.Dir(golden), 0o750); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.WriteFile(golden, got, 0o600); err != nil {
					t.Fatalf("write %s: %v", golden, err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read %s: %v", golden, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("discovery output of %s differs from %s:\ngot:\n%s", fixture, golden, got)
			}
		})
	}
}
