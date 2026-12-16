package main

import (
	"flag"
	"fmt"
	"io"

	"workmesh/internal/config"
	"workmesh/internal/playbook"
)

func runValidate(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh validate: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profilesFlag := fs.String("profiles", cfg.ProfilesPath, "Path to runtime-profiles.yaml")
	playbooksFlag := fs.String("playbooks", cfg.PlaybooksDir, "Path to playbooks directory")
	skillsFlag := fs.String("skills", cfg.SkillsDir, "Path to skills directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	rp, err := config.LoadRuntimeProfiles(*profilesFlag, *skillsFlag)
	if err != nil {
		fmt.Fprintf(stderr, "validate runtime-profiles FAILED: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "OK runtime-profiles: %s (%d profiles, %d evaluators, %d permission presets)\n",
		*profilesFlag, len(rp.Profiles), len(rp.Evaluators), len(rp.PermissionPresets))

	_, list, err := playbook.LoadDir(*playbooksFlag, rp)
	if err != nil {
		fmt.Fprintf(stderr, "validate playbooks FAILED: %v\n", err)
		return 1
	}
	for _, pb := range list {
		fmt.Fprintf(stdout, "OK playbook: %-30s mode=%-12s roles=%d stages=%d\n",
			pb.ID, pb.WorkspaceMode, len(pb.Roles), len(pb.Stages))
	}
	fmt.Fprintf(stdout, "Validated %d playbook(s) successfully.\n", len(list))
	return 0
}
