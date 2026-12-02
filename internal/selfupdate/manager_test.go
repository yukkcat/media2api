package selfupdate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/updatecheck"
)

type managerTestChecker func(context.Context, bool) updatecheck.Result

func (f managerTestChecker) Check(ctx context.Context, force bool) updatecheck.Result {
	return f(ctx, force)
}

type managerTestTransport func(*http.Request) (*http.Response, error)

func (f managerTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func newTestManager(t *testing.T, directory string, checker ReleaseChecker, restart func()) *Manager {
	t.Helper()
	if checker == nil {
		checker = managerTestChecker(func(context.Context, bool) updatecheck.Result {
			return updatecheck.Result{Status: "update_available", Latest: "v1.1.0", UpdateAvailable: true}
		})
	}
	manager := newManager(context.Background(), Config{Directory: directory, CurrentVersion: "1.0.0", Enabled: true, Checker: checker, Restart: restart}, "linux", "amd64")
	t.Cleanup(manager.Close)
	if state := manager.Status(); !state.Supported {
		t.Fatalf("test manager unsupported: %+v", state)
	}
	return manager
}

func serveManagerAssets(t *testing.T, manager *Manager, binary, manifest string) {
	t.Helper()
	if manifest == "" {
		manifest = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(binary)), manager.assetName)
	}
	manager.client.Transport = managerTestTransport(func(request *http.Request) (*http.Response, error) {
		if state := manager.Status(); state.Phase != "DOWNLOADING" {
			t.Errorf("download started before durable DOWNLOADING: %+v", state)
		}
		const base = "https://github.com/yukkcat/media2api/releases/download/v1.1.0/"
		var body string
		switch request.URL.String() {
		case base + "SHA256SUMS":
			body = manifest
		case base + manager.assetName:
			body = binary
		default:
			return nil, fmt.Errorf("unexpected download URL: %s", request.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: request}, nil
	})
}

func awaitManager(t *testing.T, manager *Manager) State {
	t.Helper()
	finished := make(chan struct{})
	go func() { manager.wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("update did not finish")
	}
	return manager.Status()
}

func TestManagerStagesVerifiedCandidateBeforeRestart(t *testing.T) {
	directory := t.TempDir()
	current := filepath.Join(directory, "media2api.current")
	if err := os.WriteFile(current, []byte("current program"), 0700); err != nil {
		t.Fatal(err)
	}
	var restarts atomic.Int32
	manager := newTestManager(t, directory, nil, func() { restarts.Add(1) })
	serveManagerAssets(t, manager, "new program", "")
	manager.validate = func(ctx context.Context, path, target string) string {
		if state := manager.Status(); state.Phase != "PREFLIGHT" {
			t.Errorf("candidate execution preceded durable preflight: %+v", state)
		}
		if target != "v1.1.0" {
			t.Errorf("preflight target = %q", target)
		}
		contents, err := os.ReadFile(path)
		if err != nil || string(contents) != "new program" {
			t.Errorf("preflight candidate %q, %v", contents, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0700 {
			t.Errorf("candidate permissions: %v, %v", info, err)
		}
		return ""
	}
	accepted, err := manager.Start("v1.1.0")
	if err != nil || accepted.Phase != "CHECKING" {
		t.Fatalf("start: %+v, %v", accepted, err)
	}
	state := awaitManager(t, manager)
	if state.Phase != "RESTARTING" || state.TargetVersion != "v1.1.0" || restarts.Load() != 1 {
		t.Fatalf("completed handoff: %+v, restarts=%d", state, restarts.Load())
	}
	for name, want := range map[string]string{"media2api.current": "current program", "media2api.next": "new program"} {
		contents, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil || string(contents) != want {
			t.Errorf("%s = %q, %v", name, contents, err)
		}
	}
	if _, err := manager.Start("v1.1.0"); !errors.Is(err, ErrBusy) {
		t.Errorf("restart handoff accepted another update: %v", err)
	}
}

func TestManagerPreservesRecoverableHandoffWhenRestartIsInterrupted(t *testing.T) {
	for _, mode := range []string{"restart write uncertain", "cancelled", "cancellation write failed"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			for name, content := range map[string]string{
				"media2api.current":  "current program",
				"media2api.previous": "older program",
			} {
				if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0700); err != nil {
					t.Fatal(err)
				}
			}
			manager := newTestManager(t, directory, nil, func() { t.Error("unexpected restart") })
			serveManagerAssets(t, manager, "new program", "")
			manager.validate = func(context.Context, string, string) string { return "" }
			manager.persistState = func(directory string, state State) error {
				if state.Phase == "FAILED" {
					if _, err := os.Stat(filepath.Join(directory, "media2api.next")); err != nil {
						t.Errorf("pending binary removed before cancellation was durable: %v", err)
					}
					if mode == "cancellation write failed" {
						return errors.New("state write failed")
					}
				}
				if err := writeState(directory, state); err != nil {
					return err
				}
				if state.Phase == "RESTARTING" {
					if mode == "restart write uncertain" {
						// Model state.json being renamed before directory sync fails.
						return errors.New("directory sync failed after state rename")
					}
					manager.cancel()
				}
				return nil
			}
			if _, err := manager.Start("v1.1.0"); err != nil {
				t.Fatal(err)
			}
			awaitManager(t, manager)
			state, err := readState(directory)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				if state.Phase != "FAILED" || state.ErrorCode != "INTERRUPTED" {
					t.Fatalf("cancellation state: %+v", state)
				}
				if _, err := os.Stat(filepath.Join(directory, "media2api.next")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("cancelled update remains staged: %v", err)
				}
				return
			}
			if state.Phase != "RESTARTING" {
				t.Fatalf("uncertain handoff state: %+v", state)
			}
			if content, err := os.ReadFile(filepath.Join(directory, "media2api.next")); err != nil || string(content) != "new program" {
				t.Fatalf("recoverable pending binary = %q, %v", content, err)
			}
			// A subsequent supervisor must install the new program and retain the
			// actual current program for rollback, never the earlier update's backup.
			if err := installPending(directory); err != nil {
				t.Fatal(err)
			}
			if content, err := os.ReadFile(filepath.Join(directory, "media2api.current")); err != nil || string(content) != "new program" {
				t.Fatalf("recovered current binary = %q, %v", content, err)
			}
			if err := rollback(directory); err != nil {
				t.Fatal(err)
			}
			if content, err := os.ReadFile(filepath.Join(directory, "media2api.current")); err != nil || string(content) != "current program" {
				t.Fatalf("rollback restored stale binary = %q, %v", content, err)
			}
		})
	}
}

func TestManagerFailedValidationNeverStagesOrRestarts(t *testing.T) {
	for _, failure := range []string{"CHECKSUM_MISMATCH", "VERSION_MISMATCH", "SCHEMA_INCOMPATIBLE", "PREFLIGHT_FAILED"} {
		t.Run(failure, func(t *testing.T) {
			directory := t.TempDir()
			var restarted, validated atomic.Bool
			manager := newTestManager(t, directory, nil, func() { restarted.Store(true) })
			manifest := ""
			if failure == "CHECKSUM_MISMATCH" {
				manifest = strings.Repeat("0", 64) + "  " + manager.assetName + "\n"
			}
			serveManagerAssets(t, manager, "candidate", manifest)
			manager.validate = func(context.Context, string, string) string { validated.Store(true); return failure }
			if _, err := manager.Start("v1.1.0"); err != nil {
				t.Fatal(err)
			}
			state := awaitManager(t, manager)
			if state.Phase != "FAILED" || state.ErrorCode != failure || restarted.Load() {
				t.Fatalf("failure state %+v, restarted=%v", state, restarted.Load())
			}
			if failure == "CHECKSUM_MISMATCH" && validated.Load() {
				t.Error("executed a candidate with an invalid checksum")
			}
			if _, err := os.Stat(filepath.Join(directory, "media2api.next")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("failed candidate remains staged: %v", err)
			}
			files, err := filepath.Glob(filepath.Join(directory, ".candidate-*"))
			if err != nil || len(files) != 0 {
				t.Errorf("temporary candidate not cleaned up: %v, %v", files, err)
			}
		})
	}
}

func TestManagerRechecksReleaseBeforeDownloading(t *testing.T) {
	for _, test := range []struct {
		name    string
		release updatecheck.Result
		code    string
	}{
		{"changed", updatecheck.Result{Status: "update_available", Latest: "v1.2.0", UpdateAvailable: true}, "TARGET_CHANGED"},
		{"unavailable", updatecheck.Result{Status: "check_failed"}, "RELEASE_UNAVAILABLE"},
		{"current", updatecheck.Result{Status: "up_to_date"}, "NO_UPDATE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			checker := managerTestChecker(func(ctx context.Context, force bool) updatecheck.Result {
				if !force {
					t.Error("install used cached release metadata")
				}
				return test.release
			})
			manager := newTestManager(t, t.TempDir(), checker, func() { t.Error("unexpected restart") })
			manager.client.Transport = managerTestTransport(func(*http.Request) (*http.Response, error) {
				t.Error("downloaded without confirming the chosen release")
				return nil, errors.New("unexpected request")
			})
			if _, err := manager.Start("v1.1.0"); err != nil {
				t.Fatal(err)
			}
			if state := awaitManager(t, manager); state.Phase != "FAILED" || state.ErrorCode != test.code {
				t.Fatalf("state %+v, want %s", state, test.code)
			}
		})
	}
}

func TestManagerConcurrentStartsAcceptOnlyOne(t *testing.T) {
	release := make(chan struct{})
	checker := managerTestChecker(func(ctx context.Context, force bool) updatecheck.Result {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return updatecheck.Result{Status: "check_failed"}
	})
	manager := newTestManager(t, t.TempDir(), checker, func() { t.Error("unexpected restart") })
	const count = 16
	results := make(chan error, count)
	var callers sync.WaitGroup
	for range count {
		callers.Add(1)
		go func() { defer callers.Done(); _, err := manager.Start("v1.1.0"); results <- err }()
	}
	callers.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrBusy) {
			t.Errorf("unexpected start error: %v", err)
		}
	}
	if accepted != 1 {
		t.Errorf("accepted %d concurrent requests", accepted)
	}
	close(release)
	awaitManager(t, manager)
}

func TestManagerRecoversInterruptedStateAndPreservesSupervisorHandoff(t *testing.T) {
	for _, phase := range []string{"CHECKING", "DOWNLOADING", "VERIFYING", "PREFLIGHT", "RESTARTING", "SUCCEEDED", "FAILED"} {
		t.Run(phase, func(t *testing.T) {
			directory := t.TempDir()
			if err := writeState(directory, State{Phase: phase, CurrentVersion: "1.0.0", TargetVersion: "v1.1.0"}); err != nil {
				t.Fatal(err)
			}
			manager := newTestManager(t, directory, nil, func() {})
			state := manager.Status()
			if phase == "CHECKING" || phase == "DOWNLOADING" || phase == "VERIFYING" || phase == "PREFLIGHT" {
				if state.Phase != "FAILED" || state.ErrorCode != "INTERRUPTED" {
					t.Errorf("recovered state: %+v", state)
				}
			} else if state.Phase != phase {
				t.Errorf("changed supervisor/terminal state: %+v", state)
			}
			if state.TargetVersion != "v1.1.0" {
				t.Errorf("lost target on restart: %+v", state)
			}
		})
	}
}

func TestManagerCloseCancelsWorkAndRejectsFurtherUpdates(t *testing.T) {
	started := make(chan struct{})
	checker := managerTestChecker(func(ctx context.Context, force bool) updatecheck.Result {
		close(started)
		<-ctx.Done()
		return updatecheck.Result{Status: "check_failed"}
	})
	manager := newTestManager(t, t.TempDir(), checker, func() { t.Error("unexpected restart") })
	if _, err := manager.Start("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	<-started
	manager.Close()
	if state := manager.Status(); state.Phase != "FAILED" || state.ErrorCode != "INTERRUPTED" {
		t.Errorf("close state: %+v", state)
	}
	if _, err := manager.Start("v1.1.0"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("start after close: %v", err)
	}
}

func TestValidateCandidateRunsVersionBeforeSchema(t *testing.T) {
	for _, test := range []struct{ name, version, schemaExit, want string }{
		{"valid", "1.1.0", "0", ""},
		{"wrong version", "1.2.0", "0", "VERSION_MISMATCH"},
		{"incompatible", "1.1.0", "2", "SCHEMA_INCOMPATIBLE"},
		{"database unavailable", "1.1.0", "1", "PREFLIGHT_FAILED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			candidate := filepath.Join(directory, "candidate")
			marker := filepath.Join(directory, "schema-ran")
			body := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\nversion) printf '%%s\\n' '%s';;\ncheck-schema) touch '%s'; exit %s;;\n*) exit 9;;\nesac\n", test.version, marker, test.schemaExit)
			if err := os.WriteFile(candidate, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			if got := validateCandidate(context.Background(), candidate, "v1.1.0"); got != test.want {
				t.Errorf("validation = %q, want %q", got, test.want)
			}
			_, err := os.Stat(marker)
			if test.want == "VERSION_MISMATCH" && !errors.Is(err, os.ErrNotExist) {
				t.Error("schema command ran for wrong version")
			}
			if test.want != "VERSION_MISMATCH" && err != nil {
				t.Errorf("schema command did not run: %v", err)
			}
		})
	}
}

func TestReleaseDownloadTrustAndRedirects(t *testing.T) {
	manager := newTestManager(t, t.TempDir(), nil, func() {})
	for _, address := range []string{
		"https://github.com/yukkcat/media2api/releases/download/v1.1.0/SHA256SUMS",
		"https://release-assets.githubusercontent.com/asset?signature=abc",
		"https://objects.githubusercontent.com:443/asset",
	} {
		parsed, err := url.Parse(address)
		if err != nil || !trustedDownloadURL(parsed) {
			t.Errorf("rejected trusted release URL %q: %v", address, err)
		}
	}
	for _, address := range []string{
		"http://github.com/asset", "https://github.com:444/asset", "https://github.com/asset#fragment",
		"https://user@github.com/asset", "https://github.com.evil.example/asset", "https://127.0.0.1/asset",
		"https://github.com@evil.example/asset", "https://raw.githubusercontent.com/asset",
	} {
		parsed, err := url.Parse(address)
		if err == nil && trustedDownloadURL(parsed) {
			t.Errorf("trusted unsafe release URL %q", address)
		}
	}
	var requests atomic.Int32
	manager.client.Transport = managerTestTransport(func(request *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://127.0.0.1/private"}}, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})
	if body, code := manager.download(context.Background(), "https://github.com/asset", 10); body != nil || code != "DOWNLOAD_FAILED" || requests.Load() != 1 {
		t.Errorf("unsafe redirect followed: body=%v code=%s requests=%d", body, code, requests.Load())
	}
	if body, code := manager.download(context.Background(), "https://127.0.0.1/private", 10); body != nil || code != "DOWNLOAD_FAILED" || requests.Load() != 1 {
		t.Errorf("unsafe initial URL fetched: body=%v code=%s requests=%d", body, code, requests.Load())
	}
}

func TestChecksumManifestRejectsMissingMalformedAndDuplicateAssets(t *testing.T) {
	const asset = "media2api_linux_amd64"
	hash := strings.Repeat("a", 64)
	for _, manifest := range []string{hash + "  " + asset + "\n", strings.ToUpper(hash) + " *" + asset + "\n"} {
		if got, err := checksumFor([]byte(manifest), asset); err != nil || got != hash {
			t.Errorf("valid manifest = %q, %v", got, err)
		}
	}
	for _, manifest := range []string{"", hash + " other", "bad " + asset, hash + "  " + asset + "\n" + hash + "  " + asset} {
		if _, err := checksumFor([]byte(manifest), asset); err == nil {
			t.Errorf("accepted invalid manifest %q", manifest)
		}
	}
}
