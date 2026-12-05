package testports

import "testing"

func TestPortRange(t *testing.T) {
	for _, c := range []struct {
		env       string
		low, high int
	}{
		{"", defaultLow, defaultHigh},
		{"26000-26999", 26000, 27000},
		{"26000-26000", 26000, 26001},
		{"26999-26000", defaultLow, defaultHigh},
		{"26000", defaultLow, defaultHigh},
		{"a-b", defaultLow, defaultHigh},
		{"0-10", defaultLow, defaultHigh},
		{"60000-70000", defaultLow, defaultHigh},
	} {
		t.Setenv("COYOTE_TEST_PORTS", c.env)
		if l, h := portRange(); l != c.low || h != c.high {
			t.Errorf("%q: [%d, %d), want [%d, %d)", c.env, l, h, c.low, c.high)
		}
	}
	t.Setenv("COYOTE_TEST_PORTS", "26000-26999")
	p, err := Free()
	if err != nil {
		t.Fatal(err)
	}
	if p < 26000 || p > 26999 {
		t.Errorf("Free() = %d, outside 26000-26999", p)
	}
}
