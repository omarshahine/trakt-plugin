package cmd

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omarshahine/trakt-plugin/api"
	"github.com/omarshahine/trakt-plugin/sources"
	"github.com/spf13/cobra"
)

func TestSyncHistoryLock(t *testing.T) {
	if endpoint := os.Getenv("TRAKT_TEST_SYNC_ENDPOINT"); endpoint != "" {
		if err := runFakeSync(endpoint, false); err != nil {
			t.Fatal(err)
		}
		return
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("LocalAppData", home)
	configPath := filepath.Join(home, "sync.yaml")
	config := "enabled: true\ncookie_command: unused\nsources:\n  upnext: {enabled: true}\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAKT_SYNC_CONFIG", configPath)
	var fetches, reads, writes atomic.Int32
	fetching, finishFetch := make(chan struct{}), make(chan struct{})
	releaseFetch := sync.OnceFunc(func() { close(finishFetch) })
	reading, writing := make(chan struct{}), make(chan struct{})
	finishRead, finishWrite := make(chan struct{}), make(chan struct{})
	releaseRead := sync.OnceFunc(func() { close(finishRead) })
	releaseWrite := sync.OnceFunc(func() { close(finishWrite) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/fixture/source":
			if fetches.Add(1) == 1 {
				close(fetching)
				<-finishFetch
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/users/tester/history/shows/7":
			if reads.Add(1) == 1 {
				close(reading)
				<-finishRead
			}
			fmt.Fprint(w, "[]")
		case r.Method == http.MethodPost && r.URL.Path == "/sync/history":
			if writes.Add(1) == 1 {
				close(writing)
				<-finishWrite
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"added":{"episodes":1}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(releaseFetch)
	t.Cleanup(releaseRead)
	t.Cleanup(releaseWrite)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSyncHistoryLock$")
	child.Env = append(os.Environ(), "TRAKT_TEST_SYNC_ENDPOINT="+server.URL)
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.Stderr = child.Stdout
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			t.Log(scanner.Text())
		}
		exited <- child.Wait()
	}()
	childWaited := false
	t.Cleanup(func() {
		if !childWaited {
			_ = child.Process.Kill()
			<-exited
		}
	})

	waitFor := func(event <-chan struct{}, stage string) {
		t.Helper()
		select {
		case <-event:
		case <-ctx.Done():
			t.Fatalf("child sync did not reach %s", stage)
		}
	}
	checkBlocked := func(stage string) {
		t.Helper()
		err := runFakeSync(server.URL, false)
		if err == nil || !strings.Contains(err.Error(), "another sync is already running") {
			t.Fatalf("live sync during %s: got %v, want a lock contention error", stage, err)
		}
	}
	waitFor(fetching, "source fetch")
	checkBlocked("source fetch")
	if fetches.Load() != 1 || reads.Load() != 0 || writes.Load() != 0 {
		t.Fatal("blocked sync fetched a source or contacted Trakt")
	}
	releaseFetch()
	waitFor(reading, "history read")
	checkBlocked("history read")
	if reads.Load() != 1 || writes.Load() != 0 {
		t.Fatalf("blocked sync contacted Trakt: %d reads, %d writes", reads.Load(), writes.Load())
	}
	if err := runFakeSync(server.URL, true); err != nil {
		t.Fatalf("dry run while lock is held: %v", err)
	}
	if reads.Load() != 2 || writes.Load() != 0 {
		t.Fatalf("dry run: got %d reads, %d writes, want 2 reads and no writes", reads.Load(), writes.Load())
	}

	releaseRead()
	waitFor(writing, "history write")
	checkBlocked("history write")
	if reads.Load() != 2 || writes.Load() != 1 {
		t.Fatalf("blocked sync contacted Trakt: %d reads, %d writes", reads.Load(), writes.Load())
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = <-exited
	childWaited = true
	if err == nil {
		t.Fatal("child exited successfully after being killed")
	}
	releaseWrite()
	if err := runFakeSync(server.URL, false); err != nil {
		t.Fatalf("live sync after the lock holder was killed: %v", err)
	}
	if writes.Load() != 2 {
		t.Fatalf("expected one new write after the child was killed, got %d total", writes.Load())
	}
}

func runFakeSync(endpoint string, dryRun bool) error {
	client := api.NewAPIClientWithCredentials(api.Credentials{ClientID: "synthetic", AccessToken: "synthetic", UserSlug: "tester"})
	client.Endpoint = endpoint
	client.Client.Timeout = 5 * time.Second
	cmd := &cobra.Command{}
	cmd.Flags().Bool("dry-run", dryRun, "")
	return runSyncWith(cmd, func(rep *syncReport, cfg *sources.Config, _ []string, _ time.Duration, _ int) error {
		resp, err := client.Client.Get(endpoint + "/fixture/source")
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return fmt.Errorf("fake source returned %s", resp.Status)
		}
		cfg.Allow = []string{testShow}
		cfg.Overrides = map[string]int{testShow: 7}
		watches := []sources.Watch{{Kind: sources.KindEpisode, ShowTitle: testShow, Season: 1, Episode: 2}}
		return syncHistory(rep, &client, cfg, watches, nil, syncPlanOpts{now: testNow})
	})
}
