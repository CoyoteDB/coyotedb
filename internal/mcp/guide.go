package mcp

import _ "embed"

//go:embed guide.md
var guide string

// Guide is `coyote agent-guide`: what CoyoteDB is, how to connect, the
// tools and the safety defaults, in Markdown.
func Guide() string { return guide }
