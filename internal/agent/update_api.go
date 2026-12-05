package agent

import (
	"net/http"
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
)

// The one line that updates CoyoteDB in Docker on a computer (D90): run
// from the NEW image, with the Docker socket, it replaces that computer's
// container with the same settings and the new image, in the safe order.
// `-u 0`: the socket belongs to root (root:docker on Linux, root:root in
// Docker Desktop), and the image runs as the coyote user.

// UpdateLinePlaceholder stands for the version in UpdateView.Line.
const UpdateLinePlaceholder = "VERSION"

// UpdateLine is the line for image (a reference: coyotedb/coyote:0.3.3).
func UpdateLine(image string) string {
	return "docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock " + image + " update"
}

// ImageRepo is brand.DockerImage without its tag (coyotedb/coyote).
func ImageRepo() string {
	r := brand.DockerImage
	if i := strings.LastIndexByte(r, ':'); i > strings.LastIndexByte(r, '/') {
		r = r[:i]
	}
	return r
}

// UpdateView is GET /v1/update: what the control panel's Update page
// needs to print the line. The panel never looks for new versions itself
// (no requests outside this computer); the person types the version.
type UpdateView struct {
	Line         string `json:"line"`
	Placeholder  string `json:"placeholder"`
	Image        string `json:"image"`
	ReleaseNotes string `json:"release_notes"`
	Docs         string `json:"docs"`
}

func apiUpdate(w http.ResponseWriter, _ *http.Request) {
	control.WriteJSON(w, http.StatusOK, UpdateView{
		Line:         UpdateLine(ImageRepo() + ":" + UpdateLinePlaceholder),
		Placeholder:  UpdateLinePlaceholder,
		Image:        ImageRepo(),
		ReleaseNotes: brand.ReleaseNotesURL,
		Docs:         brand.UpdateDocsURL,
	})
}
