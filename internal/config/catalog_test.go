package config

import "testing"

func TestCatalogDecidesEachToolOnce(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, name := range append(catalogExposed(), catalogHidden()...) {
		if seen[name] {
			t.Errorf("%s is decided twice", name)
		}
		seen[name] = true
	}
}
