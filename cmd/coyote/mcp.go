package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/mcp"
	"coyotedb.com/coyote/internal/netdetect"
)

// cmdMCP is `coyote mcp`: the MCP server for coding agents, over stdin and
// stdout. Standard output carries only the protocol.
func cmdMCP(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, mcpHelp()) }
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	writes := fs.Bool("allow-writes", false, "let the coding agent create databases and users and apply migrations (default: read only)")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	node, err := resolveDataDir(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v. Next: pass the data folder with --data-dir.\n", err)
		return 1
	}
	_, svc := installedService(*dataDir)
	b := &mcp.LocalBackend{Node: node, ControlPort: *ctlPort, ServiceInstalled: svc}
	start := brand.Command + " up"
	if svc {
		start = brand.Command + " service start"
	} else if *dataDir != "" {
		start += " --data-dir " + quoteArg(node.StateDir)
	}
	// In a container the coding tool on the host starts us with `docker
	// exec -i coyote coyote mcp`; the answers speak of that.
	kind, _ := netdetect.Container()
	runtime := mcp.ContainerRuntime(kind)
	if runtime != "" {
		start = runtime + " start " + mcp.ContainerName
	}

	// One line per tool call (name, result, time; never arguments), in the
	// node's log folder when it has one.
	log := slog.New(slog.DiscardHandler)
	if st, err := os.Stat(node.LogDir()); err == nil && st.IsDir() {
		if f, err := os.OpenFile(filepath.Join(node.LogDir(), "mcp.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			defer f.Close()
			log = slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo})).With("mcp_pid", os.Getpid())
		}
	}
	log.Info("mcp start", "version", version, "allow_writes", *writes, "container", runtime)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = mcp.Run(ctx, mcp.Options{Backend: b, AllowWrites: *writes, Version: version, StartCommand: start, Log: log, Container: runtime})
	log.Info("mcp stop", "err", err)
	if err != nil && ctx.Err() == nil && !isClosedPipe(err) {
		fmt.Fprintf(stderr, "%s mcp stopped: %v. Next: restart the coding tool; if it repeats, see %s.\n", brand.Command, err, filepath.Join(node.LogDir(), "mcp.log"))
		return 1
	}
	return 0
}

// isClosedPipe: the coding tool closed our input or output (it quit).
func isClosedPipe(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed)
}

// cmdAgentGuide is `coyote agent-guide`: the guide for coding agents.
func cmdAgentGuide(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] != "-h" && args[0] != "--help" {
		fmt.Fprintf(stderr, "Usage: %s agent-guide   (prints the guide for coding agents, in Markdown)\n", brand.Command)
		return 2
	}
	if len(args) > 0 {
		fmt.Fprintf(stdout, "Usage: %s agent-guide   (prints the guide for coding agents, in Markdown)\n", brand.Command)
		return 0
	}
	fmt.Fprint(stdout, mcp.Guide())
	return 0
}
