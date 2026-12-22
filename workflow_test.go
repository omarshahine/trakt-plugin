package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestClawHubVerify(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required to test the workflow step")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is required to test the workflow step")
	}
	data, err := os.ReadFile(".github/workflows/publish-clawhub.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	var verify string
	for _, step := range workflow.Jobs["publish"].Steps {
		if step.Name == "Verify" {
			verify = step.Run
		}
	}
	if verify == "" {
		t.Fatal("missing Verify script")
	}
	for _, tt := range []struct {
		name, state, metadata, message string
		success                        bool
	}{
		{"public without metadata", "published", "", "Could not verify scan status or source commit", true},
		{"public with empty metadata", "published", "empty", "Could not verify scan status or source commit", true},
		{"public and clean", "published", "clean", "ClawHub published 2.3.4", true},
		{"suspicious scan", "published", "suspicious", "scan status suspicious", false},
		{"wrong commit", "published", "wrong", "source commit differs", false},
		{"pending", "pending", "", "state=pending", false},
		{"failed", "failed", "", "state=failed", false},
		{"absent", "absent", "", "state=absent", false},
		{"command error", "error", "", "synthetic registry error", false},
		{"invalid response", "invalid", "", "Invalid ClawHub publication response", false},
		{"wrong version", "wrong", "", "Invalid ClawHub publication response", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			script := `
sleep() { :; }
clawhub() {
  if [[ "$*" == "package inspect trakt-tools --version 2.3.4 --json" ]]; then
    case "$METADATA_FIXTURE" in
      clean|suspicious)
        printf '{"version":{"version":"2.3.4","verification":{"scanStatus":"%s","sourceCommit":"synthetic"}}}\n' "$METADATA_FIXTURE"
        return 0 ;;
      wrong)
        echo '{"version":{"version":"2.3.4","verification":{"scanStatus":"clean","sourceCommit":"another"}}}'
        return 0 ;;
      empty) return 0 ;;
      *) echo 'synthetic metadata unavailable' >&2; return 1 ;;
    esac
  fi
  if [[ "$*" != "package publication trakt-tools --version 2.3.4 --json" ]]; then
    echo "unexpected command: $*" >&2
    return 1
  fi
  case "$PUBLICATION_FIXTURE" in
    error) echo 'synthetic registry error' >&2; return 1 ;;
    invalid) echo '<html>'; return 0 ;;
    wrong) echo '{"name":"trakt-tools","state":"published","version":"2.3.3"}'; return 0 ;;
  esac
  printf '{"name":"trakt-tools","state":"%s","version":"2.3.4"}\n' "$PUBLICATION_FIXTURE"
}
`
			cmd := exec.Command(bash, "--noprofile", "--norc", "-eo", "pipefail", "-c", script+verify)
			cmd.Env = append(os.Environ(), "EXPECTED=2.3.4", "PUBLICATION_FIXTURE="+tt.state, "GITHUB_SHA=synthetic", "METADATA_FIXTURE="+tt.metadata)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tt.success || !strings.Contains(string(out), tt.message) {
				t.Errorf("Verify error = %v, want success %t and %q in output:\n%s", err, tt.success, tt.message, out)
			}
		})
	}
}
