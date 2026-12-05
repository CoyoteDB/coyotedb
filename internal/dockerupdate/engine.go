// Package dockerupdate is `coyote update` (D90): run from the NEW image with
// the Docker socket mounted, it replaces this computer's CoyoteDB container
// with one that has exactly the same settings and the new image, in the
// order that keeps the database up, and never touches the data volume.
//
// It speaks the Docker Engine API over the socket with net/http (no Docker
// SDK: one more dependency for a handful of calls).
package dockerupdate

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Engine is a Docker Engine API client over a unix socket.
type Engine struct {
	hc *http.Client
}

// NewEngine talks to the engine at socket (a unix socket path).
func NewEngine(socket string) *Engine {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true,
		MaxIdleConns:       4,
		IdleConnTimeout:    30 * time.Second,
	}
	return &Engine{hc: &http.Client{Transport: tr}}
}

// EngineError is an answer of the engine other than 2xx.
type EngineError struct {
	Status  int
	Message string
}

func (e *EngineError) Error() string {
	return fmt.Sprintf("Docker answered %d: %s", e.Status, e.Message)
}

// IsNotFound reports a 404 from the engine.
func IsNotFound(err error) bool {
	var ee *EngineError
	return errors.As(err, &ee) && ee.Status == http.StatusNotFound
}

func (e *Engine) request(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct {
			Message string `json:"message"`
		}
		msg := strings.TrimSpace(string(b))
		if json.Unmarshal(b, &m) == nil && m.Message != "" {
			msg = m.Message
		}
		return nil, &EngineError{Status: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

// call sends a request and decodes a JSON answer into out (nil: dropped).
func (e *Engine) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	resp, err := e.request(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Ping checks the engine answers.
func (e *Engine) Ping(ctx context.Context) error {
	return e.call(ctx, http.MethodGet, "/_ping", nil, nil, nil)
}

// Summary is one entry of GET /containers/json.
type Summary struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Labels map[string]string `json:"Labels"`
}

// Name is the container's name without the leading slash.
func (s Summary) Name() string {
	if len(s.Names) == 0 {
		return s.ID[:min(12, len(s.ID))]
	}
	return strings.TrimPrefix(s.Names[0], "/")
}

// List lists every container (running or not) with the label key=value.
func (e *Engine) List(ctx context.Context, label string) ([]Summary, error) {
	f, _ := json.Marshal(map[string][]string{"label": {label}})
	var out []Summary
	err := e.call(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(f)}}, nil, &out)
	return out, err
}

// Inspect is GET /containers/{id}/json, kept raw (every field passes
// through to the new container) and decoded for the fields read here.
type Inspect struct {
	Raw   map[string]json.RawMessage
	ID    string
	Name  string
	Image string // the image ID
	State struct {
		Status     string    `json:"Status"`
		Running    bool      `json:"Running"`
		ExitCode   int       `json:"ExitCode"`
		Error      string    `json:"Error"`
		StartedAt  time.Time `json:"StartedAt"`
		FinishedAt time.Time `json:"FinishedAt"`
	}
	Config struct {
		Image       string            `json:"Image"`
		Hostname    string            `json:"Hostname"`
		Cmd         []string          `json:"Cmd"`
		Entrypoint  []string          `json:"Entrypoint"`
		Labels      map[string]string `json:"Labels"`
		StopTimeout *int              `json:"StopTimeout"`
	}
	HostConfig struct {
		AutoRemove    bool     `json:"AutoRemove"`
		NetworkMode   string   `json:"NetworkMode"`
		Links         []string `json:"Links"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
	}
	Mounts []Mount
}

// Mount is one entry of an inspect's Mounts.
type Mount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}

// Started reports whether the container's process ever started.
func (i *Inspect) Started() bool {
	return !i.State.StartedAt.IsZero() && i.State.StartedAt.Year() > 1
}

// InspectContainer reads a container.
func (e *Engine) InspectContainer(ctx context.Context, id string) (*Inspect, error) {
	resp, err := e.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	in := &Inspect{}
	if err := json.Unmarshal(b, &in.Raw); err != nil {
		return nil, err
	}
	var typed struct {
		ID         string          `json:"Id"`
		Name       string          `json:"Name"`
		Image      string          `json:"Image"`
		State      json.RawMessage `json:"State"`
		Config     json.RawMessage `json:"Config"`
		HostConfig json.RawMessage `json:"HostConfig"`
		Mounts     []Mount         `json:"Mounts"`
	}
	if err := json.Unmarshal(b, &typed); err != nil {
		return nil, err
	}
	in.ID, in.Name, in.Image, in.Mounts = typed.ID, strings.TrimPrefix(typed.Name, "/"), typed.Image, typed.Mounts
	for _, p := range []struct {
		raw json.RawMessage
		out any
	}{{typed.State, &in.State}, {typed.Config, &in.Config}, {typed.HostConfig, &in.HostConfig}} {
		if len(p.raw) > 0 && string(p.raw) != "null" {
			if err := json.Unmarshal(p.raw, p.out); err != nil {
				return nil, err
			}
		}
	}
	return in, nil
}

// ImageConfig is the part of an image's inspect a container inherits.
type ImageConfig struct {
	ID     string
	Config map[string]json.RawMessage
}

// InspectImage reads an image by reference or ID.
func (e *Engine) InspectImage(ctx context.Context, ref string) (*ImageConfig, error) {
	var v struct {
		ID     string                     `json:"Id"`
		Config map[string]json.RawMessage `json:"Config"`
	}
	if err := e.call(ctx, http.MethodGet, "/images/"+ref+"/json", nil, nil, &v); err != nil {
		return nil, err
	}
	return &ImageConfig{ID: v.ID, Config: v.Config}, nil
}

// Rename renames a container.
func (e *Engine) Rename(ctx context.Context, id, name string) error {
	return e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/rename", url.Values{"name": {name}}, nil, nil)
}

// SetRestart changes a container's restart policy.
func (e *Engine) SetRestart(ctx context.Context, id, policy string, retries int) error {
	body := map[string]any{"RestartPolicy": map[string]any{"Name": policy, "MaximumRetryCount": retries}}
	return e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/update", nil, body, nil)
}

// Stop stops a container, giving it timeout to stop by itself (SIGTERM,
// then SIGKILL).
func (e *Engine) Stop(ctx context.Context, id string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout+time.Minute)
	defer cancel()
	err := e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop", url.Values{"t": {fmt.Sprint(int(timeout.Seconds()))}}, nil, nil)
	var ee *EngineError
	if errors.As(err, &ee) && ee.Status == http.StatusNotModified {
		return nil // already stopped
	}
	return err
}

// Start starts a container.
func (e *Engine) Start(ctx context.Context, id string) error {
	err := e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil, nil)
	var ee *EngineError
	if errors.As(err, &ee) && ee.Status == http.StatusNotModified {
		return nil // already running
	}
	return err
}

// Create creates a container named name; body is the create request.
func (e *Engine) Create(ctx context.Context, name string, body map[string]any) (string, error) {
	var v struct {
		ID string `json:"Id"`
	}
	err := e.call(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, &v)
	return v.ID, err
}

// Connect connects a (created) container to another network.
func (e *Engine) Connect(ctx context.Context, network, id string, endpoint map[string]any) error {
	body := map[string]any{"Container": id, "EndpointConfig": endpoint}
	return e.call(ctx, http.MethodPost, "/networks/"+url.PathEscape(network)+"/connect", nil, body, nil)
}

// Remove removes a container. Its volumes are never removed (v=0): the
// data volume outlives every container.
func (e *Engine) Remove(ctx context.Context, id string, force bool) error {
	q := url.Values{"v": {"0"}}
	if force {
		q.Set("force", "1")
	}
	return e.call(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), q, nil, nil)
}

// Exec runs cmd in a running container as its own user and returns what it
// printed and its exit code.
func (e *Engine) Exec(ctx context.Context, id string, cmd ...string) (stdout, stderr string, code int, err error) {
	var c struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": cmd}
	if err := e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", nil, body, &c); err != nil {
		return "", "", -1, err
	}
	resp, err := e.request(ctx, http.MethodPost, "/exec/"+c.ID+"/start", nil, map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return "", "", -1, err
	}
	var out, errb bytes.Buffer
	err = demux(resp.Body, &out, &errb)
	resp.Body.Close()
	if err != nil {
		return out.String(), errb.String(), -1, err
	}
	var st struct {
		Running  bool `json:"Running"`
		ExitCode int  `json:"ExitCode"`
	}
	// The exec's state can trail the end of its output by a moment.
	for range 50 {
		if err := e.call(ctx, http.MethodGet, "/exec/"+c.ID+"/json", nil, nil, &st); err != nil {
			return out.String(), errb.String(), -1, err
		}
		if !st.Running {
			return out.String(), errb.String(), st.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return out.String(), errb.String(), -1, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return out.String(), errb.String(), -1, errors.New("the command did not finish")
}

// demux splits the engine's multiplexed stream (no TTY): frames of an
// 8-byte header (stream, 0, 0, 0, big-endian size) and the payload.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	var h [8]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(h[4:]))
		w := stdout
		if h[0] == 2 {
			w = stderr
		}
		if _, err := io.CopyN(w, r, n); err != nil {
			return err
		}
	}
}
