package dockerupdate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The new container gets exactly the old one's settings with only the
// image changed. An inspect's Config mixes what the person gave (`docker
// run -e`, `--label`, the command) with what the OLD image set (its ENV,
// LABELs, CMD, ENTRYPOINT, ...). Copying it whole would pin the old
// image's defaults on the new one (its version label, its PATH); so a
// value equal to the old image's default is left out, and the new image's
// default applies, exactly as when the person runs their own line again
// with the new tag. Everything else, and all of HostConfig (ports,
// volumes, restart policy, shm size, ...), is passed through as Docker
// reported it, including fields this program does not know.

// imageDefaulted are the Config keys a container inherits from its image
// as a whole value.
var imageDefaulted = []string{"Cmd", "Entrypoint", "WorkingDir", "User", "StopSignal", "Healthcheck", "OnBuild", "Shell", "ArgsEscaped"}

// Plan is how the new container is made.
type Plan struct {
	Name string
	// Body is the create request (Config fields, HostConfig,
	// NetworkingConfig).
	Body map[string]any
	// Connect: networks to connect after create (create takes one).
	Connect map[string]map[string]any
	// Notes: things worth telling the person (never secrets).
	Notes []string
}

// Unsupported is a setting the new container could not get exactly.
type Unsupported struct{ Why string }

func (u *Unsupported) Error() string { return u.Why }

// Recreate builds the create request for old with image newRef. oldImage is
// the image old was made from (its defaults are left to the new image).
func Recreate(old *Inspect, oldImage *ImageConfig, newRef string) (*Plan, error) {
	if old.HostConfig.AutoRemove {
		return nil, &Unsupported{Why: fmt.Sprintf("%s was started with --rm: Docker deletes it the moment it stops, so it cannot be kept aside until the new one is running. Update it by hand (the steps: %s)", old.Name, manualStepsRef)}
	}
	if len(old.HostConfig.Links) > 0 {
		return nil, &Unsupported{Why: fmt.Sprintf("%s uses --link (%s), which cannot be made again exactly. Update it by hand (the steps: %s)", old.Name, strings.Join(old.HostConfig.Links, ", "), manualStepsRef)}
	}
	if id := old.Config.Labels["com.docker.swarm.task.id"]; id != "" {
		return nil, &Unsupported{Why: fmt.Sprintf("%s is run by Docker Swarm (a service task); update the service with docker service update --image instead", old.Name)}
	}
	var cfg map[string]any
	if err := json.Unmarshal(old.Raw["Config"], &cfg); err != nil {
		return nil, fmt.Errorf("read %s's settings: %w", old.Name, err)
	}
	var host map[string]any
	if err := json.Unmarshal(old.Raw["HostConfig"], &host); err != nil {
		return nil, fmt.Errorf("read %s's host settings: %w", old.Name, err)
	}
	img := map[string]any{}
	for k, v := range oldImage.Config {
		var x any
		if err := json.Unmarshal(v, &x); err == nil {
			img[k] = x
		}
	}
	p := &Plan{Name: old.Name, Body: map[string]any{}, Connect: map[string]map[string]any{}}

	cfg["Image"] = newRef
	// Docker names a container's host after its short ID unless told
	// otherwise; the new one then gets its own ID.
	if h, _ := cfg["Hostname"].(string); h != "" && strings.HasPrefix(old.ID, h) {
		delete(cfg, "Hostname")
	}
	for _, k := range imageDefaulted {
		if v, ok := cfg[k]; ok && (v == nil || jsonEqual(v, img[k])) {
			delete(cfg, k)
		}
	}
	cfg["Env"] = minusList(cfg["Env"], img["Env"])
	cfg["Labels"] = minusMap(cfg["Labels"], img["Labels"], true)
	cfg["ExposedPorts"] = minusMap(cfg["ExposedPorts"], img["ExposedPorts"], false)
	cfg["Volumes"] = minusMap(cfg["Volumes"], img["Volumes"], false)
	for k, v := range cfg {
		p.Body[k] = v
	}

	// A volume Docker made without a name for the image's VOLUME (the
	// person gave no -v for it) belongs to the old container only; the new
	// one would get a new, empty one. Name it, so the new container uses
	// the same volume.
	covered := map[string]bool{}
	for _, b := range listOf(host["Binds"]) {
		parts := strings.Split(fmt.Sprint(b), ":")
		if len(parts) >= 2 {
			covered[parts[1]] = true
		}
	}
	for _, m := range listOf(host["Mounts"]) {
		if mm, ok := m.(map[string]any); ok {
			covered[fmt.Sprint(mm["Target"])] = true
		}
	}
	for _, m := range old.Mounts {
		if m.Type == "volume" && !covered[m.Destination] && isAnonymous(m.Name) {
			mounts := listOf(host["Mounts"])
			host["Mounts"] = append(mounts, map[string]any{"Type": "volume", "Source": m.Name, "Target": m.Destination, "ReadOnly": !m.RW})
			p.Notes = append(p.Notes, fmt.Sprintf("%s keeps its data in a volume without a name (%s…); the new container uses that same volume.", old.Name, m.Name[:12]))
		}
	}
	// The cidfile is the docker command's own business.
	delete(host, "ContainerIDFile")
	p.Body["HostConfig"] = host

	// Networks: the mode's network goes with create, the others are
	// connected before the start, each with its own settings.
	var ns struct {
		Networks map[string]map[string]any `json:"Networks"`
	}
	if raw := old.Raw["NetworkSettings"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &ns); err != nil {
			return nil, fmt.Errorf("read %s's networks: %w", old.Name, err)
		}
	}
	mode := old.HostConfig.NetworkMode
	if mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:") {
		return p, nil
	}
	first := mode
	if first == "default" || first == "" {
		first = "bridge"
	}
	eps := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(ns.Networks)) {
		ep := endpoint(ns.Networks[name], old.ID)
		if name == first {
			eps[name] = ep
		} else {
			p.Connect[name] = ep
		}
	}
	if len(eps) > 0 {
		p.Body["NetworkingConfig"] = map[string]any{"EndpointsConfig": eps}
	}
	return p, nil
}

// endpoint keeps what the person set on a network: a fixed address,
// aliases (not the old container's ID, which Docker adds), links, driver
// options. Addresses and the MAC address Docker picked are left to it.
func endpoint(ep map[string]any, oldID string) map[string]any {
	out := map[string]any{}
	if v, ok := ep["IPAMConfig"]; ok && v != nil {
		out["IPAMConfig"] = v
	}
	var aliases []any
	for _, a := range listOf(ep["Aliases"]) {
		s := fmt.Sprint(a)
		if s != "" && !strings.HasPrefix(oldID, s) {
			aliases = append(aliases, s)
		}
	}
	if len(aliases) > 0 {
		out["Aliases"] = aliases
	}
	for _, k := range []string{"Links", "DriverOpts"} {
		if v, ok := ep[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

// minusList drops the entries of l that are in base (the image's ENV).
func minusList(l, base any) any {
	b := map[string]bool{}
	for _, x := range listOf(base) {
		b[fmt.Sprint(x)] = true
	}
	var out []any
	for _, x := range listOf(l) {
		if !b[fmt.Sprint(x)] {
			out = append(out, x)
		}
	}
	if out == nil {
		return nil
	}
	return out
}

// minusMap drops the keys of m that base has (with the same value, when
// sameValue).
func minusMap(m, base any, sameValue bool) any {
	mm, _ := m.(map[string]any)
	bb, _ := base.(map[string]any)
	out := map[string]any{}
	for k, v := range mm {
		if bv, ok := bb[k]; ok && (!sameValue || jsonEqual(v, bv)) {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func jsonEqual(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// isAnonymous: Docker names a volume it makes for an image's VOLUME with 64
// hex characters.
func isAnonymous(name string) bool {
	if len(name) != 64 {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
