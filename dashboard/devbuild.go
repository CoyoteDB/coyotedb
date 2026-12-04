//go:build !release

package dashboard

// ReleaseBuild reports that this binary was built with -tags release
// (release.go). A developer's `go build` / `make build` is not one: it may
// carry Fallback when dist/ was not built.
const ReleaseBuild = false
