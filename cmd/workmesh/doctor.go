package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"workmesh/internal/config"
	"workmesh/internal/playbook"
	"workmesh/internal/store"
)

func runDoctor(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh doctor: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")
	profilesFlag := fs.String("profiles", cfg.ProfilesPath, "Path to runtime-profiles.yaml")
	playbooksFlag := fs.String("playbooks", cfg.PlaybooksDir, "Path to playbooks directory")
	skillsFlag := fs.String("skills", cfg.SkillsDir, "Path to skills directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg.DBPath = *dbFlag
	cfg.ProfilesPath = *profilesFlag
	cfg.PlaybooksDir = *playbooksFlag
	cfg.SkillsDir = *skillsFlag

	profilesErr := error(nil)
	if cfg.ProfilesPath != "" {
		if rp, rerr := config.LoadRuntimeProfiles(cfg.ProfilesPath, cfg.SkillsDir); rerr != nil {
			profilesErr = rerr
		} else {
			cfg.RuntimeProfiles = rp
		}
	}

	dbWritable := checkDBWritable(cfg.DBPath)
	report := cfg.BuildHealthReport(dbWritable)

	fmt.Fprintln(stdout, "Workmesh Environment Doctor")
	fmt.Fprintln(stdout, "===========================")
	fmt.Fprintf(stdout, "Database       : %s (writable=%v)\n", cfg.DBPath, report.DBWritable)
	fmt.Fprintf(stdout, "Bind / TS IP   : %s:%d (tailscale=%s)\n", cfg.Bind, cfg.Port, report.TailscaleIP)
	if profilesErr != nil {
		fmt.Fprintf(stdout, "Profiles       : ERROR (%v)\n", profilesErr)
	} else {
		fmt.Fprintf(stdout, "Profiles       : %d loaded from %s\n", report.ProfilesLoaded, cfg.ProfilesPath)
	}

	pbCount := 0
	var pbErr error
	if _, statErr := os.Stat(cfg.PlaybooksDir); statErr == nil && profilesErr == nil {
		_, list, lerr := playbook.LoadDir(cfg.PlaybooksDir, cfg.RuntimeProfiles)
		pbCount = len(list)
		pbErr = lerr
	}
	if pbErr != nil {
		fmt.Fprintf(stdout, "Playbooks      : ERROR (%v)\n", pbErr)
	} else {
		fmt.Fprintf(stdout, "Playbooks      : %d validated in %s\n", pbCount, cfg.PlaybooksDir)
	}

	fmt.Fprintln(stdout, "\nTools & Executors:")
	fmt.Fprintf(stdout, "  %-32s %-8s %-10s %s\n", "NAME", "STATUS", "REQUIRED", "LOCATION / NOTE")
	reqFailed := false
	for _, tc := range report.Tools {
		status := "MISSING"
		if tc.Available {
			status = "READY"
		}
		if tc.Required && !tc.Available {
			reqFailed = true
		}
		reqStr := "optional"
		if tc.Required {
			reqStr = "required"
		}
		loc := tc.Path
		if loc == "" {
			loc = tc.Note
		} else if tc.Note != "" {
			loc = tc.Path + " (" + tc.Note + ")"
		}
		fmt.Fprintf(stdout, "  %-32s %-8s %-10s %s\n", tc.Name, status, reqStr, loc)
	}

	fmt.Fprintln(stdout, "\nAPI Keys & Integrations (presence only):")
	flagKeys := make([]string, 0, len(report.EnvFlags))
	for k := range report.EnvFlags {
		flagKeys = append(flagKeys, k)
	}
	sort.Strings(flagKeys)
	for _, k := range flagKeys {
		state := "UNSET"
		if report.EnvFlags[k] {
			state = "SET"
		}
		fmt.Fprintf(stdout, "  %-24s %s\n", k, state)
	}

	if reqFailed || !dbWritable {
		fmt.Fprintln(stderr, "\nDoctor check failed: missing required tool or unwritable database.")
		return 1
	}
	return 0
}

func checkDBWritable(dbPath string) bool {
	if strings.TrimSpace(dbPath) == "" {
		return false
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return false
	}
	defer st.Close()

	tx, err := st.DB().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: false})
	if err != nil {
		return false
	}
	_, execErr := tx.ExecContext(context.Background(), `UPDATE actors SET display_name = display_name WHERE 1 = 0`)
	_ = tx.Rollback()
	return execErr == nil
}
