package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/updatecheck"
)

const maxBinaryBytes = 256 << 20

var (
	ErrUnsupported      = errors.New("online updates are unavailable for this deployment")
	ErrBusy             = errors.New("an update is already in progress")
	ErrInvalidTarget    = errors.New("target must be a newer semantic version")
	ErrStateUnavailable = errors.New("update state cannot be persisted")
)

type ReleaseChecker interface {
	Check(context.Context, bool) updatecheck.Result
}

type Config struct {
	Directory      string
	CurrentVersion string
	Enabled        bool
	Checker        ReleaseChecker
	Egress         *egress.Factory
	Restart        func()
}

// Manager persists each phase before performing its action. Only the supervisor
// may replace the live executable, after the candidate has passed every check.
type Manager struct {
	mu           sync.Mutex
	config       Config
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	client       *http.Client
	assetName    string
	unsupported  string
	active       bool
	validate     func(context.Context, string, string) string
	persistState func(string, State) error
}

func New(ctx context.Context, config Config) *Manager {
	return newManager(ctx, config, runtime.GOOS, runtime.GOARCH)
}

func newManager(ctx context.Context, config Config, goos, goarch string) *Manager {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	factory := config.Egress
	if factory == nil {
		factory = egress.NewFactory(egress.Selector{})
	}
	client := factory.Client(egress.ClientOptions{Timeout: 10 * time.Minute})
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !trustedDownloadURL(request.URL) {
			return errors.New("untrusted release redirect")
		}
		return nil
	}
	m := &Manager{config: config, ctx: ctx, cancel: cancel, client: client, assetName: "media2api_" + goos + "_" + goarch, validate: validateCandidate, persistState: writeState}
	switch {
	case !config.Enabled || config.Restart == nil || config.Checker == nil:
		m.unsupported = "SUPERVISION_REQUIRED"
	case goos != "linux" || (goarch != "amd64" && goarch != "arm64"):
		m.unsupported = "UNSUPPORTED_PLATFORM"
	case !filepath.IsAbs(config.Directory):
		m.unsupported = "UPDATE_DIRECTORY_UNAVAILABLE"
	default:
		probe, err := os.CreateTemp(config.Directory, ".probe-*")
		if err != nil {
			m.unsupported = "UPDATE_DIRECTORY_UNAVAILABLE"
			break
		}
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		state, err := stateOrEmpty(config.Directory)
		if err != nil {
			m.unsupported = "STATE_UNAVAILABLE"
			break
		}
		if activePhase(state.Phase) && state.Phase != "RESTARTING" {
			state.Phase, state.ErrorCode = "FAILED", "INTERRUPTED"
			state.UpdatedAt = time.Now().UTC()
			if writeState(config.Directory, state) != nil {
				m.unsupported = "STATE_UNAVAILABLE"
			}
		}
	}
	return m
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	m.mu.Unlock()
	m.wg.Wait()
}

func activePhase(phase string) bool {
	switch phase {
	case "CHECKING", "DOWNLOADING", "VERIFYING", "PREFLIGHT", "RESTARTING":
		return true
	}
	return false
}

func (m *Manager) Status() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *Manager) statusLocked() State {
	state := State{Phase: "IDLE", CurrentVersion: m.config.CurrentVersion, UpdatedAt: time.Now().UTC()}
	if m.unsupported != "" {
		state.ErrorCode = m.unsupported
		return state
	}
	saved, err := stateOrEmpty(m.config.Directory)
	if err != nil {
		state.ErrorCode = "STATE_UNAVAILABLE"
		return state
	}
	saved.Supported, saved.CurrentVersion = true, m.config.CurrentVersion
	if saved.UpdatedAt.IsZero() {
		saved.UpdatedAt = state.UpdatedAt
	}
	return saved
}

func (m *Manager) Start(target string) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.statusLocked()
	if !state.Supported {
		return state, ErrUnsupported
	}
	if m.active || activePhase(state.Phase) {
		return state, ErrBusy
	}
	if m.ctx.Err() != nil {
		return state, ErrUnsupported
	}
	if len(target) > 128 || target != strings.TrimSpace(target) || !updatecheck.IsNewerVersion(target, m.config.CurrentVersion) {
		return state, ErrInvalidTarget
	}
	state = State{Supported: true, Phase: "CHECKING", CurrentVersion: m.config.CurrentVersion, TargetVersion: target, UpdatedAt: time.Now().UTC()}
	if m.persistState(m.config.Directory, state) != nil {
		return state, ErrStateUnavailable
	}
	m.active = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() { m.mu.Lock(); m.active = false; m.mu.Unlock() }()
		m.install(target)
	}()
	return state, nil
}

func (m *Manager) advance(target, phase, code string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := State{Supported: true, Phase: phase, CurrentVersion: m.config.CurrentVersion, TargetVersion: target, ErrorCode: code, UpdatedAt: time.Now().UTC()}
	if m.persistState(m.config.Directory, state) != nil {
		m.unsupported = "STATE_UNAVAILABLE"
		return false
	}
	return true
}

func (m *Manager) install(target string) {
	ctx, cancel := context.WithTimeout(m.ctx, 12*time.Minute)
	defer cancel()
	fail := func(code string) bool {
		if ctx.Err() != nil {
			code = "INTERRUPTED"
		}
		return m.advance(target, "FAILED", code)
	}
	release := m.config.Checker.Check(ctx, true)
	if release.Status == "check_failed" || release.Status == "invalid_release" {
		fail("RELEASE_UNAVAILABLE")
		return
	}
	if !release.UpdateAvailable {
		fail("NO_UPDATE")
		return
	}
	if release.Latest != target {
		fail("TARGET_CHANGED")
		return
	}
	if !m.advance(target, "DOWNLOADING", "") {
		return
	}
	base := "https://github.com/yukkcat/media2api/releases/download/" + url.PathEscape(target) + "/"
	checksums, code := m.download(ctx, base+"SHA256SUMS", 64<<10)
	if code != "" {
		fail(code)
		return
	}
	manifest, err := io.ReadAll(checksums)
	_ = checksums.Close()
	if err != nil || len(manifest) > 64<<10 {
		fail("DOWNLOAD_FAILED")
		return
	}
	expected, err := checksumFor(manifest, m.assetName)
	if err != nil {
		fail("CHECKSUM_MISMATCH")
		return
	}
	body, code := m.download(ctx, base+m.assetName, maxBinaryBytes)
	if code != "" {
		fail(code)
		return
	}
	defer func() { _ = body.Close() }()
	candidate, err := os.CreateTemp(m.config.Directory, ".candidate-*")
	if err != nil {
		fail("DOWNLOAD_FAILED")
		return
	}
	name := candidate.Name()
	defer func() { _ = os.Remove(name) }()
	defer func() { _ = candidate.Close() }()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(candidate, hash), body)
	if err != nil || size == 0 || size > maxBinaryBytes {
		fail("DOWNLOAD_FAILED")
		return
	}
	if !m.advance(target, "VERIFYING", "") {
		return
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		fail("CHECKSUM_MISMATCH")
		return
	}
	if candidate.Chmod(0700) != nil || candidate.Sync() != nil || candidate.Close() != nil {
		fail("DOWNLOAD_FAILED")
		return
	}
	if !m.advance(target, "PREFLIGHT", "") {
		return
	}
	if code = m.validate(ctx, name, target); code != "" {
		fail(code)
		return
	}
	if ctx.Err() != nil {
		fail("INTERRUPTED")
		return
	}
	next := filepath.Join(m.config.Directory, "media2api.next")
	if os.Rename(name, next) != nil || syncDirectory(m.config.Directory) != nil {
		fail("DOWNLOAD_FAILED")
		return
	}
	if !m.advance(target, "RESTARTING", "") {
		// The state rename may have succeeded before directory sync failed.
		// Keep next so recovery cannot mistake an older previous binary for
		// the executable displaced by this update.
		return
	}
	// Give the accepted response time to leave the HTTP server before shutdown.
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		// Persist cancellation before removing the verified handoff file.
		if fail("INTERRUPTED") {
			_ = os.Remove(next)
		}
	case <-timer.C:
		m.config.Restart()
	}
}

type limitedDownload struct {
	io.Reader
	io.Closer
}

func (m *Manager) download(ctx context.Context, address string, max int64) (io.ReadCloser, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || !trustedDownloadURL(req.URL) {
		return nil, "DOWNLOAD_FAILED"
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "media2api-self-update/1.0")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, "DOWNLOAD_FAILED"
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > max {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, "ASSET_UNAVAILABLE"
		}
		return nil, "DOWNLOAD_FAILED"
	}
	return limitedDownload{Reader: io.LimitReader(resp.Body, max+1), Closer: resp.Body}, ""
}

func trustedDownloadURL(address *url.URL) bool {
	if address.Scheme != "https" || address.User != nil || address.Fragment != "" || (address.Port() != "" && address.Port() != "443") {
		return false
	}
	switch address.Hostname() {
	case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return true
	}
	return false
}

func checksumFor(manifest []byte, asset string) (string, error) {
	checksum := ""
	for _, line := range strings.Split(string(manifest), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != asset {
			continue
		}
		decoded, err := hex.DecodeString(fields[0])
		if err != nil || len(decoded) != sha256.Size || checksum != "" {
			return "", errors.New("invalid or duplicate checksum")
		}
		checksum = strings.ToLower(fields[0])
	}
	if checksum == "" {
		return "", errors.New("release checksum missing")
	}
	return checksum, nil
}

type boundedOutput struct{ value []byte }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(b.value)+len(p) > 256 {
		return 0, fmt.Errorf("version output is too large")
	}
	b.value = append(b.value, p...)
	return len(p), nil
}

func validateCandidate(ctx context.Context, path, target string) string {
	versionCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var output boundedOutput
	command := exec.CommandContext(versionCtx, path, "version")
	command.Stdout = &output
	command.Stderr = io.Discard
	if command.Run() != nil || strings.TrimPrefix(strings.TrimSpace(string(output.value)), "v") != strings.TrimPrefix(target, "v") {
		return "VERSION_MISMATCH"
	}
	preflightCtx, preflightCancel := context.WithTimeout(ctx, 45*time.Second)
	defer preflightCancel()
	command = exec.CommandContext(preflightCtx, path, "check-schema")
	command.Stdout, command.Stderr = io.Discard, io.Discard
	if err := command.Run(); err != nil {
		if exitCode(err) == 2 {
			return "SCHEMA_INCOMPATIBLE"
		}
		return "PREFLIGHT_FAILED"
	}
	return ""
}
