package registry

import "testing"

func TestRouteIntersection(t *testing.T) {
	for _, tc := range []struct {
		left, right string
		match       bool
	}{
		{"/sites/{*}/labels/latest", "/sites/{*}/labels/{*}", true},
		{"/{*}/latest", "/labels/{*}", true},
		{"/sites/{*}:view", "/sites/{*}:edit", false},
		{"/sites/{*}:view", "/sites/{*}", true},
		{"/sites/{*}/end", "/sites/{*}/{*}/end", false},
		{"/sites/{**}:view", "/sites/a/b:view", true},
		{"/sites/{**}:view", "/sites/{**}:edit", false},
		{"/sites/{*}:view", "/sites/:view", false},
		{"/sites/{*}", "/people/{*}", false},
	} {
		a, b := routeTokens(tc.left), routeTokens(tc.right)
		if routesOverlap(a, b) != tc.match || routesOverlap(b, a) != tc.match {
			t.Errorf("intersection of %s and %s, want %t", tc.left, tc.right, tc.match)
		}
	}
}

func TestHTTPRouteKey(t *testing.T) {
	for _, tc := range []struct{ binding, key string }{
		{"GET /labels/{id}", "GET /labels/{*}"},
		{"GET /labels/latest/", "GET /labels/latest"},
		{"GET /labels/{code=*}", "GET /labels/{*}"},
		{"GET /{resource.name=projects/*/labels/*}:view", "GET /projects/{*}/labels/{*}:view"},
		{"GET /projects/{id}/labels/{label}:view", "GET /projects/{*}/labels/{*}:view"},
		{"GET /{resource=projects/**}", "GET /projects/{**}"},
		{"GET /labels/{code=fixed}", "GET /labels/fixed"},
		{"POST /labels/{id}", "POST /labels/{*}"},
		{"GET /projects/{id}:delete", "GET /projects/{*}:delete"},
	} {
		if got := httpRouteKey(tc.binding); got != tc.key {
			t.Errorf("%s: key %q, want %q", tc.binding, got, tc.key)
		}
	}
}
