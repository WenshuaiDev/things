package registry

import "testing"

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
