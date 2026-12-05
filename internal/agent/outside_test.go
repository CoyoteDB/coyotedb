package agent

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

// The try-it compose file: the computers know each other as node1..3,
// names Docker's own resolver gives container-network addresses.
func tryItLookup(_ context.Context, h string) ([]netip.Addr, error) {
	switch h {
	case "node1":
		return []netip.Addr{netip.MustParseAddr("172.18.0.2")}, nil
	case "node2":
		return []netip.Addr{netip.MustParseAddr("172.18.0.4")}, nil
	case "node3":
		return []netip.Addr{netip.MustParseAddr("172.18.0.5")}, nil
	case "db1.example.com":
		return []netip.Addr{netip.MustParseAddr("203.0.113.7")}, nil
	}
	return nil, errors.New("no such host")
}

func TestOutsideHosts(t *testing.T) {
	ctx := context.Background()
	tryIt := []string{"node1:5432", "node2:5432", "node3:5432"}

	out, dropped, err := OutsideHosts(ctx, tryIt, "", tryItLookup)
	if err != nil || len(out) != 0 || len(dropped) != 3 {
		t.Fatalf("try-it without the env: out %v dropped %v err %v", out, dropped, err)
	}
	// The env names the published ports: they win.
	out, dropped, err = OutsideHosts(ctx, tryIt, " 127.0.0.1:5432, 127.0.0.1:5433 ,127.0.0.1:5434", tryItLookup)
	if err != nil || strings.Join(out, ",") != "127.0.0.1:5432,127.0.0.1:5433,127.0.0.1:5434" || dropped != nil {
		t.Fatalf("try-it with the env: out %v dropped %v err %v", out, dropped, err)
	}
	for _, bad := range []string{"127.0.0.1", "localhost:", ",", ":5432"} {
		if _, _, err := OutsideHosts(ctx, tryIt, bad, tryItLookup); err == nil {
			t.Errorf("env %q accepted", bad)
		}
	}
	// Docker Desktop (D80/D81) and Linux --network host: real addresses
	// and real names are kept; a name that does not resolve here too.
	mixed := []string{"10.0.0.10:5432", "db1.example.com:5432", "node2:5432", "172.17.0.3:5432", "192.168.65.3:5432", "unknown.lan:5432", "[fd7a:115c:a1e0::1]:5432"}
	out, dropped, err = OutsideHosts(ctx, mixed, "", tryItLookup)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out, ","); got != "10.0.0.10:5432,db1.example.com:5432,unknown.lan:5432,[fd7a:115c:a1e0::1]:5432" {
		t.Errorf("kept: %s", got)
	}
	if got := strings.Join(dropped, ","); got != "node2:5432,172.17.0.3:5432,192.168.65.3:5432" {
		t.Errorf("dropped: %s", got)
	}
}

func TestContainerRef(t *testing.T) {
	if ref, note := ContainerRef("3f2a1b9c8d7e"); ref != "3f2a1b9c8d7e" || !strings.Contains(note, "this container's ID") {
		t.Errorf("with an ID: %q %q", ref, note)
	}
	if ref, note := ContainerRef(""); ref != "CONTAINER" || !strings.Contains(note, "docker ps") {
		t.Errorf("without: %q %q", ref, note)
	}
}
