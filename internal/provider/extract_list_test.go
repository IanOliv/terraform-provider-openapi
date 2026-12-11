package provider

import "testing"

// TestExtractList_PicksFirstArrayBySortedKey checks that the array chosen from a list response
// object does not depend on map iteration order.
func TestExtractList_PicksFirstArrayBySortedKey(t *testing.T) {
	body := map[string]any{
		"zeta":  []any{map[string]any{"id": "z"}},
		"alpha": []any{map[string]any{"id": "a"}},
		"count": 2,
	}
	for range 50 {
		got := extractList(body)
		if len(got) != 1 || got[0]["id"] != "a" {
			t.Fatalf("expected the array under the first sorted key, got %v", got)
		}
	}
}
