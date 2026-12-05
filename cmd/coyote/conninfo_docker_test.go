package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/agent"
)

func testConnInfo() agent.ConnInfo {
	hosts := []string{"node1:5432", "node2:5432", "node3:5432"}
	return agent.ConnInfo{URL: agent.AppURL(hosts, "pw", "/data/coyote/ca.crt", 0), Hosts: hosts, User: "app", Database: "app", Password: "pw", CAFile: "/data/coyote/ca.crt"}
}

// The outside form: a string for the published addresses that points at
// the copied certificate, and the one docker cp line that makes the copy,
// naming this container by its ID.
func TestOutsideConninfoKnown(t *testing.T) {
	var out, errw bytes.Buffer
	code := outsideConninfo(&out, &errw, testConnInfo(), "docker", "3f2a1b9c8d7e", []string{"127.0.0.1:5432", "127.0.0.1:5433", "127.0.0.1:5434"}, nil, true, false)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	url := strings.TrimSpace(out.String())
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("stdout must be the string alone: %q", out.String())
	}
	if !strings.Contains(url, "@127.0.0.1:5432,127.0.0.1:5433,127.0.0.1:5434/app?") || !strings.Contains(url, "sslrootcert=./coyote-ca.crt&") ||
		strings.Contains(url, "node1") || strings.Contains(url, "%2Fdata") || !strings.Contains(url, "connect_timeout=30") {
		t.Fatalf("string: %s", url)
	}
	words := errw.String()
	for _, want := range []string{
		"docker cp 3f2a1b9c8d7e:/data/coyote/ca.crt ./coyote-ca.crt",
		"3f2a1b9c8d7e is this container's ID",
		"for an app outside Docker",
		"docker exec 3f2a1b9c8d7e coyote conninfo --inside",
		"Any of the computers in it works",
	} {
		if !strings.Contains(words, want) {
			t.Errorf("no %q in:\n%s", want, words)
		}
	}
	if strings.Contains(words, "Left out") || strings.Contains(words, "published under another number") {
		t.Errorf("nothing was left out, and the env gave the ports:\n%s", words)
	}

	// Some addresses left out, the container's ID unknown, a witness.
	out.Reset()
	errw.Reset()
	outsideConninfo(&out, &errw, testConnInfo(), "docker", "", []string{"10.0.0.10:5432"}, []string{"node2:5432"}, false, true)
	words = errw.String()
	for _, want := range []string{"docker cp CONTAINER:/data/coyote/ca.crt ./coyote-ca.crt", "CONTAINER is the container's name, for example coyote",
		"Left out: node2:5432 (only containers can use this address)", "holds no data (a witness)",
		"if it is published under another number (docker ps shows it, for example 0.0.0.0:6000->5432), use that number"} {
		if !strings.Contains(words, want) {
			t.Errorf("no %q in:\n%s", want, words)
		}
	}
	if strings.Contains(words, "Any of the computers") {
		t.Errorf("one host only:\n%s", words)
	}
}

// Nothing outside is known (try-it without COYOTE_APP_HOSTS): it says so,
// gives the inside string as what it is, and how to get the outside one.
// It invents no address.
func TestOutsideConninfoUnknown(t *testing.T) {
	var out, errw bytes.Buffer
	ci := testConnInfo()
	if code := outsideConninfo(&out, &errw, ci, "docker", "3f2a1b9c8d7e", nil, ci.Hosts, false, false); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.TrimSpace(out.String()) != ci.URL {
		t.Fatalf("stdout: %q", out.String())
	}
	words := errw.String()
	for _, want := range []string{"only containers can use (node1, node2 and node3)", "is not known here",
		"works only for an app in another container", "docker exec 3f2a1b9c8d7e coyote conninfo --inside prints the same",
		"docker cp 3f2a1b9c8d7e:/data/coyote/ca.crt ./coyote-ca.crt", "docker ps",
		"\n       docker exec -e COYOTE_APP_HOSTS=HOST:PORT,HOST:PORT,HOST:PORT 3f2a1b9c8d7e coyote conninfo\n",
		"put -e COYOTE_APP_HOSTS=HOST:PORT,HOST:PORT,HOST:PORT in the docker run line, before the image name"} {
		if !strings.Contains(words, want) {
			t.Errorf("no %q in:\n%s", want, words)
		}
	}
	if strings.Contains(out.String()+words, "127.0.0.1:5432/") || strings.Contains(out.String(), "coyote-ca.crt") {
		t.Fatalf("an invented address or path:\n%s%s", out.String(), words)
	}

	// Linux: computers that advertise host.docker.internal (there the
	// docker0 bridge's address, container-only) on their own ports. The
	// name once; for Podman the lines say podman.
	out.Reset()
	errw.Reset()
	hdi := []string{"host.docker.internal:27450", "host.docker.internal:27199"}
	ci.Hosts = hdi
	outsideConninfo(&out, &errw, ci, "podman", "3f2a1b9c8d7e", nil, hdi, false, false)
	words = errw.String()
	for _, want := range []string{"only containers can use (host.docker.internal), so",
		"\n       podman exec -e COYOTE_APP_HOSTS=HOST:PORT,HOST:PORT 3f2a1b9c8d7e coyote conninfo\n", "outside Podman"} {
		if !strings.Contains(words, want) {
			t.Errorf("no %q in:\n%s", want, words)
		}
	}
}

// Status on a container whose setup page waits names the docker exec
// line for a sign-in link (finding B_cli_stuck); elsewhere it is as before.
func TestWaitingForSetupText(t *testing.T) {
	d := waitingForSetupText("docker", "3f2a1b9c8d7e")
	for _, want := range []string{"docker exec 3f2a1b9c8d7e coyote dashboard", "docker logs 3f2a1b9c8d7e", "computer that runs it"} {
		if !strings.Contains(d, want) {
			t.Errorf("no %q in %q", want, d)
		}
	}
	if d := waitingForSetupText("docker", ""); !strings.Contains(d, "docker exec CONTAINER coyote dashboard") || !strings.Contains(d, "for example coyote") {
		t.Errorf("unknown ID: %q", d)
	}
	if p := waitingForSetupText("podman", "abcabcabcabc"); !strings.Contains(p, "podman exec abcabcabcabc coyote dashboard") {
		t.Errorf("podman: %q", p)
	}
	if n := waitingForSetupText("", ""); n != "Waiting for setup: this computer is not set up yet. Finish the setup page (`coyote dashboard` prints a sign-in link).\n" {
		t.Errorf("not a container: %q", n)
	}
}

// Times on the command line are local time with the zone (a container
// without a time zone says UTC, so a person comparing with their own clock
// sees why they differ).
func TestTimesCarryTheirZone(t *testing.T) {
	old := time.Local
	t.Cleanup(func() { time.Local = old })
	time.Local = time.FixedZone("CST", -6*3600)
	now := time.Date(2026, 12, 3, 13, 5, 0, 0, time.UTC) // 07:05 CST
	at := now.Add(10 * time.Minute)
	if got := whenText(at, now); got != "at 07:15 CST today" {
		t.Errorf("whenText: %q", got)
	}
	if got := stamp(at, now); got != "today 07:15 CST" {
		t.Errorf("stamp: %q", got)
	}
	if got := stamp(at.Add(72*time.Hour), now); got != "Sun 6 Dec 07:15 CST" {
		t.Errorf("stamp, another day: %q", got)
	}
	time.Local = time.UTC
	if got := whenText(now.Add(6*time.Hour+10*time.Minute), now); got != "at 19:15 UTC today" {
		t.Errorf("whenText in UTC: %q", got)
	}
}

// The container cannot see which port of the computer its control panel
// is published on, and the panel answers only under its own port number
// (D89): the sentence under the link says so.
func TestPublishedPortNote(t *testing.T) {
	got := publishedPortNote("http://127.0.0.1:7480/login#t=abc")
	if got != "The link works only if this container's port 7480 is published under the same number, as -p 127.0.0.1:7480:7480." {
		t.Errorf("note: %q", got)
	}
	if publishedPortNote("not a url\x7f") != "" {
		t.Error("a bad link got a note")
	}
}

func TestInsideNoteNamesCertificate(t *testing.T) {
	got := insideNote(containerCAFile)
	for _, want := range []string{"same Docker network", "conninfo (without --inside)", "needs the certificate /data/coyote/ca.crt", "same volume", "sslrootcert"} {
		if !strings.Contains(got, want) {
			t.Errorf("insideNote: missing %q in:\n%s", want, got)
		}
	}
}
