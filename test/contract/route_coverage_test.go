package contract_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
)

// TestContract_RouteCoverageMatchesSpec compares the operations documented in
// the spec with the routes the chi router actually serves, in BOTH
// directions:
//
//   - every spec operation must have a route (otherwise generated clients
//     call endpoints that do not exist),
//   - every route must exist in the spec (otherwise the server exposes
//     endpoints generated clients cannot know about).
func TestContract_RouteCoverageMatchesSpec(t *testing.T) {
	t.Parallel()
	spec := LoadSpec(t)

	h := NewContractRouter(t, ContractRouterOptions{})

	// Collect "METHOD path" pairs actually served by the router.
	type routePair struct{ method, path string }
	var served []routePair
	require.NoError(
		t,
		chi.Walk(h, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			for m := range strings.SplitSeq(method, "|") {
				served = append(served, routePair{method: m, path: route})
			}
			return nil
		}),
	)

	// Collect "METHOD path" pairs documented in the spec.
	var documented []routePair
	for path, pathItem := range spec.Paths.Map() {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if pathItem.GetOperation(method) != nil {
				documented = append(documented, routePair{method: method, path: path})
			}
		}
	}

	slices.SortFunc(served, func(a, b routePair) int { return strings.Compare(a.method+a.path, b.method+b.path) })
	slices.SortFunc(documented, func(a, b routePair) int { return strings.Compare(a.method+a.path, b.method+b.path) })

	require.Equal(t, documented, served,
		"spec operations and chi routes diverge; both sides must be updated together")
}
