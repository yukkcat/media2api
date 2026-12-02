package selfupdate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// These tests run actual child processes so a supervisor that exits when its
// child first becomes healthy, loses its Wait result, or fails to restart a
// rolled-back executable cannot pass merely by updating state files.
func TestSupervisorUpdateLifecycle(t *testing.T) {
	for _, mode := range []string{"healthy", "crash", "exited", "unready"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("MEDIA2API_SUPERVISOR_TEST_DIR", directory)
			seed := filepath.Join(t.TempDir(), "seed")
			writeTestExecutable(t, seed, `echo old >> "$MEDIA2API_SUPERVISOR_TEST_DIR/started"
while :; do
  if [ -f "$MEDIA2API_SUPERVISOR_TEST_DIR/request" ]; then
    rm "$MEDIA2API_SUPERVISOR_TEST_DIR/request"
    exit 75
  fi
  sleep 0.02
done`)
			ctx, cancel := context.WithCancel(context.Background())
			finished := make(chan error, 1)
			options := supervisorOptions{
				interval: 5 * time.Millisecond, healthTimeout: time.Second, shutdownTimeout: time.Second,
				probe: func(context.Context, string) error {
					content, _ := os.ReadFile(filepath.Join(directory, "started"))
					if mode == "healthy" && strings.Contains(string(content), "candidate") {
						return nil
					}
					return errors.New("not ready")
				},
			}
			go func() { finished <- supervise(ctx, directory, "1.0.0", seed, nil, io.Discard, io.Discard, options) }()
			t.Cleanup(func() {
				cancel()
				select {
				case err := <-finished:
					if err != nil {
						t.Errorf("supervisor stopped: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Error("supervisor did not stop its child")
				}
			})
			awaitTestCondition(t, func() bool {
				content, _ := os.ReadFile(filepath.Join(directory, "started"))
				return string(content) == "old\n"
			})
			candidate := "echo candidate >> \"$MEDIA2API_SUPERVISOR_TEST_DIR/started\"\nwhile :; do sleep 0.02; done"
			switch mode {
			case "crash":
				candidate = "exit 9"
			case "exited":
				candidate = "exit 0"
			}
			writeTestExecutable(t, filepath.Join(directory, "media2api.next"), candidate)
			if err := writeState(directory, State{Supported: true, Phase: "RESTARTING", CurrentVersion: "1.0.0", TargetVersion: "v1.1.0"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "request"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			wantPhase := "FAILED"
			if mode == "healthy" {
				wantPhase = "SUCCEEDED"
			}
			awaitTestCondition(t, func() bool {
				state, err := readState(directory)
				if err != nil || state.Phase != wantPhase {
					return false
				}
				if mode == "healthy" {
					return state.CurrentVersion == "v1.1.0"
				}
				content, _ := os.ReadFile(filepath.Join(directory, "started"))
				return strings.Count(string(content), "old\n") == 2 && state.ErrorCode == "RESTART_FAILED"
			})
			select {
			case err := <-finished:
				finished <- err
				t.Fatalf("supervisor exited while serving child should remain running: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
		})
	}
}

func TestSupervisorStopsCandidateWhenSuccessfulProbeCancelsContext(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("MEDIA2API_SUPERVISOR_TEST_DIR", directory)
	seed := filepath.Join(t.TempDir(), "seed")
	writeTestExecutable(t, seed, "exit 0")
	if err := initializeSeed(directory, "1.0.0", seed); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, filepath.Join(directory, "media2api.next"), `echo $$ > "$MEDIA2API_SUPERVISOR_TEST_DIR/candidate.pid"
while :; do sleep 0.02; done`)
	if err := writeState(directory, State{Supported: true, Phase: "RESTARTING", CurrentVersion: "1.0.0", TargetVersion: "1.1.0"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var candidatePID int
	t.Cleanup(func() {
		if candidatePID > 0 {
			_ = unix.Kill(candidatePID, unix.SIGKILL)
		}
	})
	options := supervisorOptions{
		interval: 5 * time.Millisecond, healthTimeout: time.Second, shutdownTimeout: time.Second,
		probe: func(context.Context, string) error {
			content, err := os.ReadFile(filepath.Join(directory, "candidate.pid"))
			if err != nil {
				return err
			}
			candidatePID, err = strconv.Atoi(strings.TrimSpace(string(content)))
			if err != nil {
				return err
			}
			// Return success after cancellation so awaitHealthy takes its success
			// path while supervise observes the canceled parent immediately after.
			cancel()
			return nil
		},
	}
	if err := supervise(ctx, directory, "1.0.0", seed, nil, io.Discard, io.Discard, options); err != nil {
		t.Fatal(err)
	}
	if candidatePID == 0 {
		t.Fatal("candidate never reached its successful health probe")
	}
	if err := unix.Kill(candidatePID, 0); !errors.Is(err, unix.ESRCH) {
		t.Errorf("candidate process still exists after supervisor returned: %v", err)
	}
	lock, err := os.OpenFile(filepath.Join(directory, "supervisor.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("supervisor did not release its directory lock: %v", err)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()
}

func TestPendingInstallRecoversInterruptedRename(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "media2api.previous"), []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "media2api.next"), []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := installPending(directory); err != nil {
		t.Fatal(err)
	}
	// Calling it again models a container restart before health was recorded.
	if err := installPending(directory); err != nil {
		t.Fatal(err)
	}
	if err := rollback(directory); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(directory, "media2api.current"))
	if err != nil || string(content) != "old" {
		t.Fatalf("rollback content %q, %v", content, err)
	}
}

func TestSeedIdentityPreservesOnlineUpdateAndReplacesPulledImage(t *testing.T) {
	directory := t.TempDir()
	seed := filepath.Join(t.TempDir(), "seed")
	writeTestExecutable(t, seed, "exit 0")
	if err := initializeSeed(directory, "1.0.0", seed); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(directory, "media2api.current")
	if err := os.WriteFile(current, []byte("downloaded"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := initializeSeed(directory, "1.0.0", seed); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(current)
	if string(content) != "downloaded" {
		t.Fatal("same image overwrote persistent online update")
	}
	writeTestExecutable(t, seed, "exit 1")
	if err := initializeSeed(directory, "1.0.0", seed); err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(current)
	if !strings.Contains(string(content), "exit 1") {
		t.Fatal("rebuilt image did not replace persistent binary")
	}
	state, err := readState(directory)
	if err != nil || state.Phase != "IDLE" || state.CurrentVersion != "1.0.0" {
		t.Fatalf("reset state: %+v, %v", state, err)
	}
}

func TestProbeHealthRequiresReadyAndExpectedVersion(t *testing.T) {
	var version atomic.Value
	version.Store("1.1.0")
	var ready atomic.Bool
	ready.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health/ready":
			if !ready.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		case "/version":
			_, _ = io.WriteString(w, `{"version":"`+version.Load().(string)+`"}`)
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("MEDIA2API_HTTP_ADDR", server.Listener.Addr().String())
	if err := probeHealth(context.Background(), "v1.1.0"); err != nil {
		t.Fatal(err)
	}
	version.Store("1.0.0")
	if err := probeHealth(context.Background(), "v1.1.0"); err == nil {
		t.Fatal("accepted old version")
	}
	version.Store("1.1.0")
	ready.Store(false)
	if err := probeHealth(context.Background(), "v1.1.0"); err == nil {
		t.Fatal("accepted unready candidate")
	}
}

func writeTestExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntrap 'exit 0' INT TERM\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func awaitTestCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for supervisor lifecycle transition")
}
