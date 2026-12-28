package main

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestExternalRoutes(t *testing.T) {
	fsys := fstest.MapFS{
		"external.yaml":   {Data: []byte("paths:\n  /jobs/{id}:\n    $ref: './paths/jobs.yaml#/paths/~1jobs~1{id}'\n  /files:\n    post: {}\n")},
		"paths/jobs.yaml": {Data: []byte("paths:\n  /jobs/{id}:\n    get:\n      parameters:\n        - $ref: '../params.yaml#/ids/0/a~0b'\n")},
		"params.yaml":     {Data: []byte("ids:\n  - a~b: {name: id}\n")},
	}
	docs, err := load(fsys)
	require.NoError(t, err)
	clear(fsys)
	declared, err := docs.declared()
	require.NoError(t, err)
	require.Equal(t, routes{"GET /jobs/{}": true, "POST /files": true}, declared)
	require.NoError(t, check(declared, routes{routeKey("GET", "/jobs/:job"): true, "POST /files": true}))
	require.Error(t, check(declared, routes{"POST /jobs/{}": true, "POST /files": true}))
	require.Error(t, check(declared, routes{"GET /jobs/{}": true}))
	require.Error(t, check(declared, routes{"GET /jobs/{}": true, "POST /files": true, "GET /extra": true}))
}

func TestOpenAPIInvalidReferences(t *testing.T) {
	for _, ref := range []any{false, "", "absent.yaml", "#/paths/x/missing", "#items/0", "#/items/3", "#/items/x", "#/items/0/not-an-object"} {
		doc := object{"items": []any{"value"}, "paths": object{"/x": object{"get": object{"$ref": ref}}}}
		_, err := documents{"external.yaml": doc}.declared()
		require.Error(t, err)
	}
	for _, doc := range []object{nil, {}, {"paths": object{"/empty": object{}}}, {"paths": object{"/x/{id}": object{"get": object{}}, "/x/{other}": object{"get": object{}}}}} {
		_, err := documents{"external.yaml": doc}.declared()
		require.Error(t, err)
	}
	_, err := load(fstest.MapFS{"doc.yaml": {Data: []byte("paths: [")}})
	require.Error(t, err)
}
