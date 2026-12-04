//go:build release

package dashboard

import "embed"

// A release build (go build -tags release; docker/Dockerfile always uses
// it) must carry the real control panel, never Fallback (D86). These
// patterns match nothing when dist/ holds only .gitkeep, and go:embed
// then stops the build: "pattern dist/index.html: no matching files
// found". 0.3.1's image was built from a tree without dist/ and shipped
// the fallback page; with this tag that tree does not compile.
//
//go:embed dist/index.html dist/assets
var releasePanel embed.FS

// ReleaseBuild reports that this binary was built with -tags release.
const ReleaseBuild = true

// releasePanelFS keeps releasePanel referenced; the tests read it.
func releasePanelFS() embed.FS { return releasePanel }
