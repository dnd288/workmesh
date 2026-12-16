package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/export"
	"workmesh/internal/store"
)

func runExport(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh export: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")
	roomFlag := fs.String("room", "", "Room ID (required)")
	artFlag := fs.String("artifact", "", "Artifact key (required)")
	verFlag := fs.Int("version", 0, "Specific artifact version (defaults to latest)")
	formatFlag := fs.String("format", "md", "Export format: docx | pdf | md")
	outFlag := fs.String("out", "", "Output file path (or '-' for stdout)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	roomID := strings.TrimSpace(*roomFlag)
	artKey := strings.TrimSpace(*artFlag)
	format := strings.ToLower(strings.TrimSpace(*formatFlag))
	outPath := strings.TrimSpace(*outFlag)
	if roomID == "" || artKey == "" || outPath == "" {
		fmt.Fprintln(stderr, "workmesh export: --room, --artifact, and --out are required")
		return 2
	}

	st, err := store.Open(*dbFlag)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh export: open db %s: %v\n", *dbFlag, err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	var art domain.Artifact
	if *verFlag > 0 {
		art, err = st.GetArtifactVersion(ctx, roomID, artKey, *verFlag)
	} else {
		art, err = st.GetLatestArtifact(ctx, roomID, artKey)
	}
	if err != nil {
		fmt.Fprintf(stderr, "workmesh export: load artifact %s (%s): %v\n", artKey, roomID, err)
		return 1
	}

	var data []byte
	switch format {
	case "md", "markdown":
		data = export.ExportMarkdown(art.Title, art.ContentMD)
	case "docx":
		data, err = export.ExportDOCX(art.Title, art.ContentMD)
	case "pdf":
		data, err = export.NewExporter().ExportPDF(ctx, art.Title, art.ContentMD)
	default:
		fmt.Fprintf(stderr, "workmesh export: unsupported format %q (expected docx|pdf|md)\n", format)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "workmesh export: render %s: %v\n", format, err)
		return 1
	}

	if outPath == "-" {
		if _, err := stdout.Write(data); err != nil {
			fmt.Fprintf(stderr, "workmesh export: write stdout: %v\n", err)
			return 1
		}
		return 0
	}

	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(stderr, "workmesh export: mkdir %s: %v\n", dir, err)
			return 1
		}
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		fmt.Fprintf(stderr, "workmesh export: write %s: %v\n", outPath, err)
		return 1
	}

	fmt.Fprintf(stdout, "Exported %s v%d (%s, %d bytes) -> %s\n", art.ArtifactKey, art.Version, format, len(data), outPath)
	return 0
}
