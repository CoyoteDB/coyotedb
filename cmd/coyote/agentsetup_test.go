package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"coyotedb.com/coyote/internal/mcp"
	"coyotedb.com/coyote/internal/netdetect"
)

// Inside a Docker container agent-setup writes nothing (the project is on
// the host) and gives the docker exec form instead.
func TestAgentSetupInContainer(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "docker")
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := cmdAgentSetup([]string{"--dir", dir, "--allow-writes"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, out.String(), errb.String())
	}
	msg := errb.String()
	for _, want := range []string{
		"Nothing was written",
		"claude mcp add coyotedb -- docker exec -i coyote coyote mcp\n",
		"codex mcp add coyotedb -- docker exec -i coyote coyote mcp\n",
		"the arguments exec -i coyote coyote mcp\n",
		"docker exec -i coyote coyote mcp --allow-writes",
		"gemini mcp add coyotedb docker -- exec -i coyote coyote mcp\n",
		"grok mcp add --scope project coyotedb -- docker exec -i coyote coyote mcp\n",
		"opencode mcp add coyotedb -- docker exec -i coyote coyote mcp\n",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("wrote %d files into the folder", len(ents))
	}
	if out.Len() != 0 {
		t.Errorf("stdout: %s", out.String())
	}
}

// Each tool chosen gets its one next step; the generic line is always
// there; nothing outside the project folder is written.
func TestAgentSetupNextSteps(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "")
	dir := t.TempDir()
	var out, errb bytes.Buffer
	args := []string{"--dir", dir, "--tools", "claude,gemini,grok,agy,opencode,copilot,agents", "--read-only", "--data-dir", t.TempDir()}
	if code := cmdAgentSetup(args, &out, &errb); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out.String(), errb.String())
	}
	msg := out.String()
	for _, want := range []string{
		"Created   .agents/mcp_config.json (Antigravity / Gemini CLI)",
		"Created   .gemini/settings.json (Antigravity / Gemini CLI)",
		"Created   GEMINI.md (Antigravity / Gemini CLI)",
		"Created   .mcp.json (Claude Code, VS Code)",
		"Claude Code: start `claude` in this folder",
		"Antigravity / Gemini CLI: run `agy` in this folder and trust it when it asks; `/mcp` shows coyotedb from .agents/mcp_config.json (`agy mcp list` shows only global servers, not this one). Allow the coyotedb tools when it asks. In the Antigravity app, add this folder as a project: a conversation there starts coyotedb (Customizations > MCP Servers lists only global servers). Gemini CLI: run `gemini` in this folder, trust it, and check with `/mcp`.",
		"Grok Build: start `grok`",
		"OpenCode: start `opencode`",
		"VS Code: open this folder and trust it if VS Code asks; Copilot Chat starts coyotedb from .mcp.json by itself",
		"needs your own GitHub Copilot sign-in",
		"agent-setup --print",
	} {
		if !strings.Contains(strings.ReplaceAll(msg, `\`, "/"), want) {
			t.Errorf("output lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "Codex:") || strings.Contains(msg, "Unchanged") {
		t.Errorf("a tool not chosen, or a file not there, is named:\n%s", msg)
	}
	if n := strings.Count(msg, "Antigravity / Gemini CLI: run `agy`"); n != 1 {
		t.Errorf("the Antigravity / Gemini CLI step is there %d times, want once:\n%s", n, msg)
	}
	// Unknown tool: the list and the generic way.
	out.Reset()
	errb.Reset()
	if code := cmdAgentSetup([]string{"--dir", dir, "--tools", "windsurf"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "antigravity") || !strings.Contains(errb.String(), "--print") {
		t.Fatalf("unknown tool: %d %s", code, errb.String())
	}
}

// --print writes nothing and gives the command, the arguments and JSON.
func TestAgentSetupPrint(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "")
	dir := t.TempDir()
	data := filepath.Join(t.TempDir(), "my data")
	var out, errb bytes.Buffer
	if code := cmdAgentSetup([]string{"--dir", dir, "--print", "--allow-writes", "--data-dir", data}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	msg := out.String()
	for _, want := range []string{"name         coyotedb", "arguments    mcp --data-dir ", "--allow-writes", `"mcpServers":{"coyotedb":{"command":`, `"args":["mcp","--data-dir",`, "environment  none"} {
		if !strings.Contains(msg, want) {
			t.Errorf("lacks %q:\n%s", want, msg)
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatal("--print wrote files")
	}
	// In a container: the docker exec form.
	t.Setenv(netdetect.TestContainerEnv, "docker")
	out.Reset()
	if code := cmdAgentSetup([]string{"--print"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "command      docker\n") || !strings.Contains(out.String(), "arguments    exec -i coyote coyote mcp\n") {
		t.Fatalf("container print: %d\n%s", code, out.String())
	}
}

// A file that cannot be changed: the others are written, a Skipped line
// says why and what to do, the exit code is 1, and that tool gets no next
// step. The same on --remove.
func TestAgentSetupSkipsOneFile(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "opencode.jsonc"), []byte("{ // mine\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := cmdAgentSetup([]string{"--dir", dir, "--tools", "claude,opencode,agents", "--read-only", "--data-dir", t.TempDir()}, &out, &errb)
	msg := out.String()
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, msg, errb.String())
	}
	for _, want := range []string{"Created   .mcp.json (Claude Code)", "Created   AGENTS.md", "Skipped   opencode.jsonc (OpenCode): it is not plain JSON", "Add this under", "1 file was left alone", "fix it and run", "Claude Code: start `claude`"} {
		if !strings.Contains(msg, want) {
			t.Errorf("lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "OpenCode: start") {
		t.Errorf("next step for a skipped tool:\n%s", msg)
	}
	// Auto-detected: the same (opencode.jsonc makes OpenCode found).
	out.Reset()
	if code := cmdAgentSetup([]string{"--dir", dir, "--read-only", "--data-dir", t.TempDir()}, &out, &errb); code != 1 || !strings.Contains(out.String(), "Skipped   opencode.jsonc") {
		t.Fatalf("detected: exit %d\n%s", code, out.String())
	}
	// Remove: ours goes from the others; removal words for the skipped one.
	// (The test binary is not named coyote, so the entries it wrote are not
	// ours: write them as an installed coyote would.)
	ours := `{"mcpServers": {"coyotedb": {"type": "stdio", "command": "coyote", "args": ["mcp"]}}}`
	_ = os.Remove(filepath.Join(dir, ".agents", "mcp_config.json"))
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(ours), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code = cmdAgentSetup([]string{"--dir", dir, "--remove"}, &out, &errb)
	msg = out.String()
	if code != 1 || !strings.Contains(msg, "Deleted   .mcp.json") || !strings.Contains(msg, "could not be read") || !strings.Contains(msg, "delete that entry by hand") || strings.Contains(msg, "Add this") {
		t.Fatalf("remove: exit %d\n%s", code, msg)
	}
}

// D85: a project with .gemini, GEMINI.md, .agents or .agent picks the one
// Antigravity / Gemini CLI entry, named once; a project with none of them
// (and no tool program on the PATH) does not.
func TestDetectAntigravityGemini(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no coding tool program is found
	for _, marker := range []string{".gemini", "GEMINI.md", ".agents", ".agent"} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, marker), 0o755); err != nil {
			t.Fatal(err)
		}
		got, note := detectTools(dir)
		if strings.Join(got, ",") != strings.Join([]string{mcp.ToolAntigravity, mcp.ToolGemini, mcp.ToolAgents}, ",") {
			t.Errorf("%s: %v", marker, got)
		}
		if note != "Found: Antigravity / Gemini CLI (choose others with --tools)." {
			t.Errorf("%s: note %q", marker, note)
		}
	}
	got, _ := detectTools(t.TempDir())
	if slices.Contains(got, mcp.ToolAntigravity) || slices.Contains(got, mcp.ToolGemini) {
		t.Errorf("empty project: %v", got)
	}
}

// Either key, or an alias, gives the same rows and one next step (removal
// with either key: TestSetupAntigravityGeminiRemoveBoth in internal/mcp).
func TestAgentSetupAntigravityGeminiOneEntry(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "")
	for _, key := range []string{"gemini", "antigravity", "agy", "gemini-cli"} {
		dir := t.TempDir()
		var out, errb bytes.Buffer
		if code := cmdAgentSetup([]string{"--dir", dir, "--tools", key, "--read-only", "--data-dir", t.TempDir()}, &out, &errb); code != 0 {
			t.Fatalf("%s: exit %d\n%s%s", key, code, out.String(), errb.String())
		}
		msg := out.String()
		for _, want := range []string{
			"Created   .agents/mcp_config.json (Antigravity / Gemini CLI)\n",
			"Created   .gemini/settings.json (Antigravity / Gemini CLI)\n",
		} {
			if !strings.Contains(strings.ReplaceAll(msg, `\`, "/"), want) {
				t.Errorf("%s: lacks %q:\n%s", key, want, msg)
			}
		}
		if n := strings.Count(msg, "  Antigravity / Gemini CLI: run `agy` in this folder"); n != 1 {
			t.Errorf("%s: next step %d times:\n%s", key, n, msg)
		}
		if strings.Contains(msg, "GEMINI.md") || strings.Contains(msg, "AGENTS.md") {
			t.Errorf("%s: instructions written without agents:\n%s", key, msg)
		}
	}
}
