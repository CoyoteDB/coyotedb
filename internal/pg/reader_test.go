package pg

import (
	"slices"
	"strings"
	"testing"
)

func TestReaderPassword(t *testing.T) {
	a, b := ReaderPassword("super-one"), ReaderPassword("super-two")
	if len(a) != 64 || a == b || a != ReaderPassword("super-one") {
		t.Fatalf("not a stable 64-hex derivation: %d %v", len(a), a == b)
	}
	if a == HealthPassword("super-one") {
		t.Fatal("reader and health passwords are the same")
	}
}

func TestScramVerifierRoundTrip(t *testing.T) {
	v, err := scramVerifier("secret pw")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v, "SCRAM-SHA-256$4096:") {
		t.Fatalf("format: %s", v)
	}
	if !scramMatches(v, "secret pw") {
		t.Fatal("own verifier does not match")
	}
	for _, bad := range []string{"secret pX", "", "secret pw "} {
		if scramMatches(v, bad) {
			t.Fatalf("matched %q", bad)
		}
	}
	w, _ := scramVerifier("secret pw")
	if v == w {
		t.Fatal("same salt twice")
	}
	for _, junk := range []string{"", "md5abc", "SCRAM-SHA-256$x:y$z:w", "SCRAM-SHA-256$4096:!!$a:b", "SCRAM-SHA-256$0:AAAA$AAAA:AAAA"} {
		if scramMatches(junk, "secret pw") {
			t.Fatalf("junk %q matched", junk)
		}
	}
}

func TestReaderShape(t *testing.T) {
	if !strings.Contains(readerAttrs, "CONNECTION LIMIT 10 ") || !strings.Contains(readerAttrs, "NOSUPERUSER") || strings.Contains(readerAttrs, "REPLICATION ") && !strings.Contains(readerAttrs, "NOREPLICATION") {
		t.Fatalf("attrs: %s", readerAttrs)
	}
	if slices.Contains(InternalRoles, ReaderUser) {
		t.Fatal("the reader is a client role: it must log in over TLS like the app role, not as an internal role")
	}
	if !strings.Contains(RenderHBA(), "hostssl   all          all   127.0.0.1/32   scram-sha-256") {
		t.Fatal("the reader's way in (TLS, scram) is gone from pg_hba")
	}
	if !slices.Contains(ReaderSettings, "default_transaction_read_only=on") {
		t.Fatal("reader not read-only by default")
	}
}
