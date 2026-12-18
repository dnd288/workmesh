package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// Version is the Workmesh binary version (overridable via -ldflags "-X main.Version=...").
var Version = "0.1.0"

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 1
	}

	sub := strings.TrimSpace(args[0])
	rest := args[1:]

	switch sub {
	case "serve":
		return runServe(rest, stdout, stderr)
	case "setup", "init":
		return runSetup(rest, stdout, stderr)
	case "worker":
		return runWorker(rest, stdout, stderr)
	case "step":
		return runStep(rest, stdout, stderr)
	case "mcp":
		return runMCP(rest, stdout, stderr)
	case "doctor":
		return runDoctor(rest, stdout, stderr)
	case "validate":
		return runValidate(rest, stdout, stderr)
	case "export":
		return runExport(rest, stdout, stderr)
	case "trace":
		return runTrace(rest, stdout, stderr)
	case "--version", "-v", "version":
		fmt.Fprintf(stdout, "workmesh %s\n", Version)
		return 0
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", sub)
		printUsage(stderr)
		return 1
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Workmesh — Multi-Agent DAG War-Room Orchestrator

Usage:
  workmesh <command> [flags]

Commands:
  setup       Interactive TUI installer: plug MCP, Skills & Agent into your coding harnesses and sync host runners
  serve       Start the Workmesh HTTP/SSE control plane & embedded UI
  worker      Start a remote Tailscale worker agent polling the control plane
  step        Attempt-scoped helper CLI (post-message, add-finding, write-artifact, resolve-finding, list-evidence, assert-json, validate-openspec, merge-worktree)
  mcp         Start the stdio MCP server (or 'workmesh mcp config' for setup JSON)
  doctor      Verify DB writability, git/dotnet/gh/libreoffice/pdftotext, 7 CLIs, and API env flags
  validate    Validate configs/runtime-profiles.yaml and all playbooks/*.yaml
  export      Export an artifact version from SQLite to .docx, .pdf, or .md
  trace       Inspect waterfall spans, 0-token bottlenecks, payloads, run diffs & Chrome traces
  --version   Print Workmesh version
`)
}
