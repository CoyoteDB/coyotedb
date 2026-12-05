package dockerupdate

import (
	"context"
	"slices"
	"strings"
)

// compose explains the Compose way for a container Docker Compose runs.
// Remaking it outside Compose would leave the compose file naming the old
// image while the container runs the new one, and the next `docker
// compose up` would quietly go back to the old version (a downgrade). So
// nothing is changed; the same safe order is given as Compose commands,
// with this project's real services.
func (u *updater) compose(ctx context.Context, cur *Inspect, project string) {
	l := cur.Config.Labels
	files := strings.Split(l["com.docker.compose.project.config_files"], ",")
	cmd := "docker compose -p " + project
	for _, f := range files {
		if f = strings.TrimSpace(f); f != "" {
			cmd += " -f " + f
		}
	}
	type svc struct{ service, node, role string }
	var copies, wits []svc
	var main *svc
	list, _ := u.e.List(ctx, "com.docker.compose.project="+project)
	for _, s := range list {
		in, err := u.e.InspectContainer(ctx, s.ID)
		if err != nil || !hasData(in) || !in.State.Running || isHelper(in) {
			continue
		}
		v, err := u.status(ctx, in)
		if err != nil {
			continue
		}
		x := svc{service: in.Config.Labels["com.docker.compose.service"], node: v.Self.Name}
		switch {
		case v.Self.Role == "witness":
			x.role = "the witness"
			wits = append(wits, x)
		case v.Self.Main:
			x.role = "the main computer"
			main = &x
		default:
			x.role = "a copy"
			copies = append(copies, x)
		}
	}
	byNode := func(a, b svc) int { return strings.Compare(a.node, b.node) }
	slices.SortFunc(copies, byNode)
	slices.SortFunc(wits, byNode)

	u.say("%s is run by Docker Compose (project %s, service %s). Updating it outside Compose would leave your compose file naming the old image, and the next `docker compose up` would go back to the old version. Nothing was changed.", cur.Name, project, l["com.docker.compose.service"])
	u.say("")
	u.say("The Compose way, one service at a time (the database stays up):")
	u.say("  1. In %s, set the image of the %s services to %s.", strings.Join(files, ", "), "CoyoteDB", u.newRef)
	u.say("  2. One at a time, in this order; after each, wait until `%s exec SERVICE coyote status` shows it back:", cmd)
	for _, x := range append(slices.Clone(copies), wits...) {
		u.say("       %s up -d --no-deps %s    (%s, %s)", cmd, x.service, x.node, x.role)
	}
	if main == nil {
		return
	}
	if len(copies) == 0 {
		u.say("       %s up -d --no-deps %s    (%s, %s; the database is down while it restarts)", cmd, main.service, main.node, main.role)
		return
	}
	u.say("  3. Switch the main computer over to an updated copy:")
	u.say("       %s exec %s coyote switch --to %s", cmd, main.service, copies[0].node)
	u.say("  4. Then the old main computer, the same way:")
	u.say("       %s up -d --no-deps %s    (%s)", cmd, main.service, main.node)
	u.say("(If you start the services with other options, use them here too. Never `docker compose up -d` for all of them at once.)")
}
