package podsearch

import "testing"

func TestSearchUsesCurrentPodSearchHost(t *testing.T) {
	if BaseURL != "https://podsearch.david-smith.org" {
		t.Fatalf("outdated host: %s", BaseURL)
	}
}
