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
		{"public without metadata", "published", "unavailable", "could not verify scan status and source commit after 20 attempts", true},
		{"inspect fails before malicious scan", "published", "unavailable-to-malicious", "scan status malicious", false},
		{"inspect fails before clean scan", "published", "unavailable-to-clean", "ClawHub published 2.3.4", true},
		{"clean scan without a commit", "published", "missing-commit", "could not verify scan status and source commit after 20 attempts", true},
		{"public with empty metadata", "published", "empty", "could not verify scan status and source commit after 20 attempts", true},
		{"public and clean", "published", "clean", "ClawHub published 2.3.4", true},
		{"pending scan becomes clean", "published", "pending-to-clean", "attempt 2: version=2.3.4 state=published", true},
		{"pending scan at deadline", "published", "pending", "scan status is still pending after 20 attempts", true},
		{"scan did not run by deadline", "published", "not-run", "scan status is still not-run after 20 attempts", true},
		{"publication fails after pending scan", "withdrawn", "pending", "last state: absent", false},
		{"malicious scan", "published", "malicious", "scan status malicious", false},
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
    scan=$METADATA_FIXTURE
    if [[ "$scan" == pending-to-clean ]]; then
      scan=pending
      if [[ "$attempt" -ge 2 ]]; then scan=clean; fi
    fi
    if [[ "$scan" == unavailable-to-* && "$attempt" -ge 2 ]]; then
      scan=${scan#unavailable-to-}
    fi
    case "$scan" in
      clean|suspicious|malicious|pending|not-run)
        printf '{"version":{"version":"2.3.4","verification":{"scanStatus":"%s","sourceCommit":"synthetic"}}}\n' "$scan"
        return 0 ;;
      wrong)
        echo '{"version":{"version":"2.3.4","verification":{"scanStatus":"clean","sourceCommit":"another"}}}'
        return 0 ;;
      missing-commit)
        echo '{"version":{"version":"2.3.4","verification":{"scanStatus":"clean"}}}'
        return 0 ;;
      empty) return 0 ;;
      *) echo 'synthetic metadata unavailable' >&2; return 1 ;;
    esac
  fi
  if [[ "$*" != "package publication trakt-tools --version 2.3.4 --json" ]]; then
    echo "unexpected command: $*" >&2
    return 1
  fi
  state=$PUBLICATION_FIXTURE
  if [[ "$state" == withdrawn ]]; then
    state=absent
    if [[ "$attempt" -eq 1 ]]; then state=published; fi
  fi
  case "$state" in
    error) echo 'synthetic registry error' >&2; return 1 ;;
    invalid) echo '<html>'; return 0 ;;
    wrong) echo '{"name":"trakt-tools","state":"published","version":"2.3.3"}'; return 0 ;;
  esac
  printf '{"name":"trakt-tools","state":"%s","version":"2.3.4"}\n' "$state"
}
`
			cmd := exec.Command(bash, "--noprofile", "--norc", "-eo", "pipefail", "-c", script+verify)
			cmd.Env = append(os.Environ(), "EXPECTED=2.3.4", "PUBLICATION_FIXTURE="+tt.state, "GITHUB_SHA=synthetic", "METADATA_FIXTURE="+tt.metadata)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tt.success || !strings.Contains(string(out), tt.message) {
				t.Errorf("Verify error = %v, want success %t and %q in output:\n%s", err, tt.success, tt.message, out)
			}
			switch tt.metadata {
			case "unavailable", "unavailable-to-clean", "unavailable-to-malicious":
				if !strings.Contains(string(out), "synthetic metadata unavailable") {
					t.Errorf("Verify dropped the inspect error:\n%s", out)
				}
			}
			switch tt.metadata {
			case "pending-to-clean", "unavailable-to-clean", "unavailable-to-malicious":
				if !strings.Contains(string(out), "attempt 2:") || strings.Contains(string(out), "attempt 3:") {
					t.Errorf("Verify should finish on attempt 2:\n%s", out)
				}
			case "unavailable", "empty", "missing-commit":
				if !strings.Contains(string(out), "attempt 20:") {
					t.Errorf("Verify should poll until attempt 20:\n%s", out)
				}
			}
		})
	}
}
