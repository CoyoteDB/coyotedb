package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// maxInviteTTL is the longest an invite code stays valid (the agent
// refuses more).
const maxInviteTTL = 7 * 24 * time.Hour

// parseTTL reads `invite --ttl` (audit B5): 30m, 24h, 7d, or a mix such as
// 1d12h. A bare number has no unit and is refused with examples.
func parseTTL(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	examples := "for example 30m (minutes), 24h (hours) or 7d (days)"
	if s == "" {
		return 0, fmt.Errorf("--ttl needs a time, %s", examples)
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return 0, fmt.Errorf("--ttl %s has no unit: give it as %sm, %sh or %sd (%s)", s, s, s, s, examples)
	}
	var total time.Duration
	rest := s
	if i := strings.IndexByte(rest, 'd'); i >= 0 {
		n, err := strconv.Atoi(rest[:i])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("--ttl %s is not a time, %s", s, examples)
		}
		total = time.Duration(n) * 24 * time.Hour
		rest = rest[i+1:]
	}
	if rest != "" {
		d, err := time.ParseDuration(rest)
		if err != nil {
			return 0, fmt.Errorf("--ttl %s is not a time, %s", s, examples)
		}
		total += d
	}
	switch {
	case total <= 0:
		return 0, fmt.Errorf("--ttl must be longer than zero, %s", examples)
	case total > maxInviteTTL:
		return 0, fmt.Errorf("--ttl %s is longer than an invite code can stay valid: at most 7d", s)
	}
	return total, nil
}
