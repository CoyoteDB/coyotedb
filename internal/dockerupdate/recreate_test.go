package dockerupdate

import (
	"encoding/json"
	"strings"
	"testing"
)

// inspectOf builds an Inspect the way InspectContainer reads one.
func inspectOf(t *testing.T, js string) *Inspect {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(js), &raw); err != nil {
		t.Fatal(err)
	}
	in := &Inspect{Raw: raw}
	var typed struct {
		ID     string  `json:"Id"`
		Name   string  `json:"Name"`
		Mounts []Mount `json:"Mounts"`
	}
	if err := json.Unmarshal([]byte(js), &typed); err != nil {
		t.Fatal(err)
	}
	in.ID, in.Name, in.Mounts = typed.ID, strings.TrimPrefix(typed.Name, "/"), typed.Mounts
	_ = json.Unmarshal(raw["Config"], &in.Config)
	_ = json.Unmarshal(raw["HostConfig"], &in.HostConfig)
	return in
}

const oldImageConfig = `{"Env":["PATH=/usr/local/bin:/usr/bin","XDG_DATA_HOME=/data"],"Cmd":["setup"],
"Entrypoint":["/usr/bin/tini","--","/usr/local/bin/coyote"],"WorkingDir":"/data","User":"coyote",
"Labels":{"org.opencontainers.image.title":"CoyoteDB","org.opencontainers.image.version":"0.3.2"},
"ExposedPorts":{"5432/tcp":{},"7480/tcp":{},"7481/tcp":{}},"Volumes":{"/data":{}},"StopSignal":"SIGTERM",
"Healthcheck":{"Test":["CMD","/usr/local/bin/coyote","status","--json"]}}`

func imageOf(t *testing.T) *ImageConfig {
	t.Helper()
	var c map[string]json.RawMessage
	if err := json.Unmarshal([]byte(oldImageConfig), &c); err != nil {
		t.Fatal(err)
	}
	return &ImageConfig{ID: "sha256:old", Config: c}
}

func TestRecreateKeepsSettingsAndDropsImageDefaults(t *testing.T) {
	old := inspectOf(t, `{"Id":"abcdef123456aaaa","Name":"/coyote",
"Config":{"Hostname":"abcdef123456","Image":"coyotedb/coyote:0.3.2",
 "Env":["COYOTE_ADVERTISE=10.0.0.5:7481","PATH=/usr/local/bin:/usr/bin","XDG_DATA_HOME=/data","EXTRA=1"],
 "Cmd":["join","--name","n2"],"Entrypoint":["/usr/bin/tini","--","/usr/local/bin/coyote"],"WorkingDir":"/data","User":"coyote",
 "Labels":{"org.opencontainers.image.title":"CoyoteDB","org.opencontainers.image.version":"0.3.2","team":"db"},
 "ExposedPorts":{"5432/tcp":{},"7480/tcp":{},"7481/tcp":{},"9999/tcp":{}},"Volumes":{"/data":{}},"StopSignal":"SIGTERM","StopTimeout":120,
 "Healthcheck":{"Test":["CMD","/usr/local/bin/coyote","status","--json"]}},
"HostConfig":{"NetworkMode":"mynet","RestartPolicy":{"Name":"unless-stopped","MaximumRetryCount":0},"ShmSize":268435456,
 "Binds":["coyote-data:/data"],"PortBindings":{"5432/tcp":[{"HostIp":"","HostPort":"5432"}]},"ContainerIDFile":"/tmp/x","SomethingNew":true},
"Mounts":[{"Type":"volume","Name":"coyote-data","Destination":"/data","RW":true}],
"NetworkSettings":{"Networks":{"mynet":{"Aliases":["abcdef123456","db"],"IPAMConfig":{"IPv4Address":"172.30.0.9"},"MacAddress":"aa:bb"},
 "other":{"Aliases":null,"IPAMConfig":null}}}}`)
	p, err := Recreate(old, imageOf(t), "coyotedb/coyote:0.3.3")
	if err != nil {
		t.Fatal(err)
	}
	b := p.Body
	if b["Image"] != "coyotedb/coyote:0.3.3" {
		t.Errorf("image %v", b["Image"])
	}
	if _, ok := b["Hostname"]; ok {
		t.Errorf("the default hostname (the old ID) was kept: %v", b["Hostname"])
	}
	for _, k := range []string{"Entrypoint", "WorkingDir", "User", "StopSignal", "Healthcheck"} {
		if _, ok := b[k]; ok {
			t.Errorf("%s equal to the old image's was kept: %v", k, b[k])
		}
	}
	if got, _ := json.Marshal(b["Cmd"]); string(got) != `["join","--name","n2"]` {
		t.Errorf("Cmd %s", got)
	}
	if got, _ := json.Marshal(b["Env"]); string(got) != `["COYOTE_ADVERTISE=10.0.0.5:7481","EXTRA=1"]` {
		t.Errorf("Env %s", got)
	}
	if got, _ := json.Marshal(b["Labels"]); string(got) != `{"team":"db"}` {
		t.Errorf("Labels %s", got)
	}
	if got, _ := json.Marshal(b["ExposedPorts"]); string(got) != `{"9999/tcp":{}}` {
		t.Errorf("ExposedPorts %s", got)
	}
	if b["Volumes"] != nil {
		t.Errorf("Volumes %v", b["Volumes"])
	}
	if b["StopTimeout"] != float64(120) {
		t.Errorf("StopTimeout %v", b["StopTimeout"])
	}
	h := b["HostConfig"].(map[string]any)
	if h["SomethingNew"] != true || h["ShmSize"] != float64(268435456) || h["NetworkMode"] != "mynet" {
		t.Errorf("host config not passed through: %v", h)
	}
	if _, ok := h["ContainerIDFile"]; ok {
		t.Error("ContainerIDFile kept")
	}
	eps := b["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	ep, _ := json.Marshal(eps["mynet"])
	if string(ep) != `{"Aliases":["db"],"IPAMConfig":{"IPv4Address":"172.30.0.9"}}` {
		t.Errorf("mynet endpoint %s", ep)
	}
	if _, ok := p.Connect["other"]; !ok || len(p.Connect) != 1 {
		t.Errorf("connect after create: %v", p.Connect)
	}
}

func TestRecreateAnonymousVolume(t *testing.T) {
	anon := strings.Repeat("ab", 32)
	old := inspectOf(t, `{"Id":"abc","Name":"/coyote","Config":{"Image":"x"},"HostConfig":{"NetworkMode":"bridge"},
"Mounts":[{"Type":"volume","Name":"`+anon+`","Destination":"/data","RW":true}],"NetworkSettings":{"Networks":{"bridge":{}}}}`)
	p, err := Recreate(old, imageOf(t), "new")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := json.Marshal(p.Body["HostConfig"].(map[string]any)["Mounts"])
	if string(m) != `[{"ReadOnly":false,"Source":"`+anon+`","Target":"/data","Type":"volume"}]` {
		t.Errorf("mounts %s", m)
	}
	if len(p.Notes) != 1 {
		t.Errorf("notes %v", p.Notes)
	}
}

func TestRecreateRefuses(t *testing.T) {
	for name, js := range map[string]string{
		"--rm":   `{"Id":"a","Name":"/c","Config":{},"HostConfig":{"AutoRemove":true}}`,
		"--link": `{"Id":"a","Name":"/c","Config":{},"HostConfig":{"Links":["/db:/c/db"]}}`,
		"swarm":  `{"Id":"a","Name":"/c","Config":{"Labels":{"com.docker.swarm.task.id":"x"}},"HostConfig":{}}`,
	} {
		if _, err := Recreate(inspectOf(t, js), imageOf(t), "new"); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
}
