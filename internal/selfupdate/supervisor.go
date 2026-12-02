package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	supervisedEnv = "MEDIA2API_SUPERVISED"
	// UpdateExitCode is reserved for a verified update awaiting installation.
	UpdateExitCode      = 75
	healthCheckInterval = 500 * time.Millisecond
	healthCheckTimeout  = 2 * time.Minute
	shutdownGrace       = 30 * time.Second
)

// ErrRestartRequested asks the supervisor to activate an already verified update.
var ErrRestartRequested = errors.New("restart requested for application update")

var errActivationUncertain = errors.New("update activation could not be safely restored")

func IsSupervised() bool { return os.Getenv(supervisedEnv) == "1" }

type supervisorOptions struct {
	probe           func(context.Context, string) error
	interval        time.Duration
	healthTimeout   time.Duration
	shutdownTimeout time.Duration
}

// Supervisor remains alive for the complete lifetime of its serving child. The
// container executable is only the bootstrap; replaceable binaries live on the
// persistent data volume, including the previous binary until health succeeds.
func Supervisor(ctx context.Context, directory, seedVersion string, stdout, stderr io.Writer) error {
	seed, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate supervisor executable: %w", err)
	}
	return supervise(ctx, directory, seedVersion, seed, os.Args[1:], stdout, stderr, supervisorOptions{})
}

func supervise(ctx context.Context, directory, seedVersion, seed string, args []string, stdout, stderr io.Writer, options supervisorOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if options.probe == nil {
		options.probe = probeHealth
	}
	if options.interval <= 0 {
		options.interval = healthCheckInterval
	}
	if options.healthTimeout <= 0 {
		options.healthTimeout = healthCheckTimeout
	}
	if options.shutdownTimeout <= 0 {
		options.shutdownTimeout = shutdownGrace
	}
	if strings.TrimSpace(directory) == "" {
		return errors.New("update directory is required")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(directory, "supervisor.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("update directory already belongs to another supervisor: %w", err)
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN) }()
	if err := initializeSeed(directory, seedVersion, seed); err != nil {
		return fmt.Errorf("initialize update runtime: %w", err)
	}
	for ctx.Err() == nil {
		state, err := stateOrEmpty(directory)
		if err != nil {
			return fmt.Errorf("read update state: %w", err)
		}
		pending := state.Phase == "RESTARTING"
		if pending {
			if err := installPending(directory); err != nil {
				if errors.Is(err, errActivationUncertain) {
					return err
				}
				// An interrupted activation may have already moved current aside.
				if _, statErr := os.Stat(filepath.Join(directory, "media2api.current")); errors.Is(statErr, os.ErrNotExist) {
					if restoreErr := rollback(directory); restoreErr != nil {
						return errors.Join(err, restoreErr)
					}
				}
				if writeErr := writeFailed(directory, state.TargetVersion, "RESTART_FAILED"); writeErr != nil {
					return errors.Join(err, writeErr)
				}
				pending = false
			}
		}
		child, done := startChild(filepath.Join(directory, "media2api.current"), args, stdout, stderr)
		if pending {
			if err := awaitHealthy(ctx, child, done, state.TargetVersion, options); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				if rollbackErr := rollback(directory); rollbackErr != nil {
					return errors.Join(err, rollbackErr)
				}
				if writeErr := writeFailed(directory, state.TargetVersion, "RESTART_FAILED"); writeErr != nil {
					return errors.Join(err, writeErr)
				}
				_, _ = fmt.Fprintln(stderr, "application update failed health validation; restored previous binary")
				continue
			}
			if ctx.Err() != nil {
				stopChild(child, done, options.shutdownTimeout)
				return nil
			}
			state.Phase = "SUCCEEDED"
			state.CurrentVersion = state.TargetVersion
			state.ErrorCode = ""
			state.UpdatedAt = time.Now().UTC()
			if err := writeState(directory, state); err != nil {
				stopChild(child, done, options.shutdownTimeout)
				return fmt.Errorf("record healthy update: %w", err)
			}
			// Keep previous until the next install. A crash after the successful
			// state write must not make the next startup reinstall or roll back.
		}
		select {
		case <-ctx.Done():
			stopChild(child, done, options.shutdownTimeout)
			return nil
		case err := <-done:
			if exitCode(err) == UpdateExitCode {
				state, stateErr := readState(directory)
				if stateErr != nil {
					return fmt.Errorf("read requested update: %w", stateErr)
				}
				if state.Phase != "RESTARTING" {
					return errors.New("application requested update without verified restart state")
				}
				continue
			}
			if err != nil {
				return fmt.Errorf("application process exited: %w", err)
			}
			return nil
		}
	}
	return nil
}

func startChild(executable string, args []string, stdout, stderr io.Writer) (*exec.Cmd, <-chan error) {
	cmd := exec.Command(executable, args...)
	cmd.Env = supervisedEnvironment(os.Environ())
	cmd.Stdout, cmd.Stderr = stdout, stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		done <- err
		return cmd, done
	}
	go func() { done <- cmd.Wait() }()
	return cmd, done
}

func supervisedEnvironment(environment []string) []string {
	filtered := make([]string, 0, len(environment)+1)
	for _, value := range environment {
		if !strings.HasPrefix(value, supervisedEnv+"=") {
			filtered = append(filtered, value)
		}
	}
	return append(filtered, supervisedEnv+"=1")
}

// awaitHealthy consumes a failed child's Wait result, or leaves a healthy child
// running with its Wait result available to the supervisor's lifetime monitor.
func awaitHealthy(ctx context.Context, child *exec.Cmd, done <-chan error, version string, options supervisorOptions) error {
	if child.Process == nil {
		return <-done
	}
	healthCtx, cancel := context.WithTimeout(ctx, options.healthTimeout)
	defer cancel()
	ticker := time.NewTicker(options.interval)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return errors.Join(errors.New("application exited before update validation"), err)
		default:
		}
		if err := options.probe(healthCtx, version); err == nil {
			select {
			case err := <-done:
				return errors.Join(errors.New("application exited during update validation"), err)
			default:
				return nil
			}
		}
		select {
		case err := <-done:
			return errors.Join(errors.New("application exited before update validation"), err)
		case <-healthCtx.Done():
			stopChild(child, done, options.shutdownTimeout)
			return fmt.Errorf("application update did not become healthy: %w", healthCtx.Err())
		case <-ticker.C:
		}
	}
}

func stopChild(child *exec.Cmd, done <-chan error, timeout time.Duration) {
	if child.Process == nil {
		return
	}
	_ = child.Process.Signal(os.Interrupt)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = child.Process.Kill()
		<-done
	}
}

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func initializeSeed(directory, seedVersion, seed string) error {
	if strings.TrimSpace(directory) == "" {
		return errors.New("update directory is required")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	input, err := os.Open(seed)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, input)
	_ = input.Close()
	if err != nil {
		return err
	}
	identity := fmt.Sprintf("%s:%x", seedVersion, hash.Sum(nil))
	marker := filepath.Join(directory, "seed-version")
	previous, err := os.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	current := filepath.Join(directory, "media2api.current")
	if err == nil && string(previous) == identity {
		for _, candidate := range []string{current, filepath.Join(directory, "media2api.previous")} {
			if _, statErr := os.Stat(candidate); statErr == nil {
				return nil
			}
		}
	}
	// A newly pulled image is authoritative. Write the identity last so an
	// interrupted reset repeats rather than keeping stale update handoff files.
	if err := copyExecutable(seed, current); err != nil {
		return err
	}
	for _, name := range []string{"media2api.next", "media2api.previous"} {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := writeState(directory, State{Supported: true, Phase: "IDLE", CurrentVersion: seedVersion, UpdatedAt: time.Now().UTC()}); err != nil {
		return err
	}
	return atomicWrite(marker, []byte(identity), 0600)
}

func copyExecutable(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("seed executable is not a regular file")
	}
	return atomicCopy(input, destination, info.Mode().Perm()|0100)
}

func atomicCopy(input io.Reader, destination string, mode os.FileMode) error {
	directory := filepath.Dir(destination)
	file, err := os.CreateTemp(directory, ".update-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := io.Copy(file, input); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, destination); err != nil {
		return err
	}
	return syncDirectory(directory)
}

func atomicWrite(destination string, value []byte, mode os.FileMode) error {
	return atomicCopy(strings.NewReader(string(value)), destination, mode)
}

func installPending(directory string) error {
	current := filepath.Join(directory, "media2api.current")
	previous := filepath.Join(directory, "media2api.previous")
	next := filepath.Join(directory, "media2api.next")
	if _, err := os.Stat(next); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Recovery after next was renamed but before health was recorded.
			if _, currentErr := os.Stat(current); currentErr == nil {
				if _, previousErr := os.Stat(previous); previousErr == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("verified update binary is missing: %w", err)
	}
	if _, err := os.Stat(current); err == nil {
		if err := os.Remove(previous); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(current, previous); err != nil {
			return err
		}
		if err := syncDirectory(directory); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if _, err := os.Stat(previous); err != nil {
		return fmt.Errorf("previous binary is missing: %w", err)
	}
	if err := os.Rename(next, current); err != nil {
		_ = os.Rename(previous, current)
		return err
	}
	if err := syncDirectory(directory); err != nil {
		// We already activated the candidate. On a persistence failure restore
		// the previous executable before the caller can resume normal serving.
		if rollbackErr := rollback(directory); rollbackErr != nil {
			return errors.Join(errActivationUncertain, err, rollbackErr)
		}
		return err
	}
	return nil
}

func rollback(directory string) error {
	// Rename directly over current: there is no crash window with neither
	// current nor previous available, and no need to keep a failed executable.
	if err := os.Rename(filepath.Join(directory, "media2api.previous"), filepath.Join(directory, "media2api.current")); err != nil {
		return fmt.Errorf("restore previous application binary: %w", err)
	}
	_ = os.Remove(filepath.Join(directory, "media2api.next"))
	return syncDirectory(directory)
}

func writeFailed(directory, targetVersion, code string) error {
	state, err := stateOrEmpty(directory)
	if err != nil {
		return err
	}
	state.Phase, state.TargetVersion, state.ErrorCode = "FAILED", targetVersion, code
	state.UpdatedAt = time.Now().UTC()
	return writeState(directory, state)
}

func probeHealth(ctx context.Context, version string) error {
	address := strings.TrimSpace(os.Getenv("MEDIA2API_HTTP_ADDR"))
	if address == "" {
		address = ":8080"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	endpoint := "http://" + net.JoinHostPort(host, port)
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, route := range []string{"/health/ready", "/version"} {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+route, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			return fmt.Errorf("%s returned %d", route, response.StatusCode)
		}
		if route == "/version" {
			var payload struct {
				Version string `json:"version"`
			}
			err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&payload)
			_ = response.Body.Close()
			if err != nil {
				return err
			}
			if strings.TrimPrefix(payload.Version, "v") != strings.TrimPrefix(version, "v") {
				return errors.New("health endpoint belongs to a different application version")
			}
		} else {
			_ = response.Body.Close()
		}
	}
	return nil
}

func syncDirectory(directory string) error {
	file, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	return file.Sync()
}
