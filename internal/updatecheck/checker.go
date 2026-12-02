// Package updatecheck reads public release metadata without installing or
// changing the running application.
package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/egress"
)

const (
	DefaultAPIEndpoint       = "https://api.github.com/repos/yukkcat/media2api/releases?per_page=30"
	DefaultChangelogEndpoint = "https://api.github.com/repos/yukkcat/media2api/contents/CHANGELOG.md?ref=main"
	DefaultReleaseURL        = "https://github.com/yukkcat/media2api/releases"
	RequestTimeout           = 8 * time.Second
	MaxResponseBytes         = 256 << 10
	CacheTTL                 = 5 * time.Minute
	maxReleaseNotesBytes     = 32 << 10
	maxReleaseEntries        = 50
	maxExactReleaseLookups   = 2
)

var semanticVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

type Config struct {
	CurrentVersion    string
	APIEndpoint       string
	ChangelogEndpoint string
	Client            *http.Client
	Egress            *egress.Factory
	Now               func() time.Time
}

type Result struct {
	Current            string `json:"current"`
	Latest             string `json:"latest"`
	UpdateAvailable    bool   `json:"update_available"`
	ReleaseURL         string `json:"release_url"`
	ReleaseNotes       string `json:"release_notes"`
	PublishedAt        string `json:"published_at"`
	CurrentPublishedAt string `json:"current_published_at"`
	Status             string `json:"status"`
}

type releaseMetadata struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
}

type Checker struct {
	currentVersion    string
	endpoint          string
	changelogEndpoint string
	client            *http.Client
	now               func() time.Time

	mu        sync.Mutex
	cached    Result
	cachedAt  time.Time
	hasCached bool
}

func New(config Config) (*Checker, error) {
	endpoint := strings.TrimSpace(config.APIEndpoint)
	if endpoint == "" {
		endpoint = DefaultAPIEndpoint
	}
	if !validEndpoint(endpoint) {
		return nil, fmt.Errorf("update release endpoint is invalid")
	}
	changelogEndpoint := strings.TrimSpace(config.ChangelogEndpoint)
	if changelogEndpoint == "" {
		changelogEndpoint = DefaultChangelogEndpoint
	}
	if !validEndpoint(changelogEndpoint) {
		return nil, fmt.Errorf("update changelog endpoint is invalid")
	}

	client := config.Client
	if client == nil {
		factory := config.Egress
		if factory == nil {
			factory = egress.NewFactory(egress.Selector{})
		}
		client = factory.Client(egress.ClientOptions{Timeout: RequestTimeout})
	} else {
		cloned := *client
		if cloned.Transport == nil {
			factory := config.Egress
			if factory == nil {
				factory = egress.NewFactory(egress.Selector{})
			}
			cloned.Transport = factory.Client(egress.ClientOptions{}).Transport
		}
		client = &cloned
	}
	client.Timeout = RequestTimeout
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}

	now := config.Now
	if now == nil {
		now = time.Now
	}

	return &Checker{
		currentVersion:    displayVersion(config.CurrentVersion),
		endpoint:          endpoint,
		changelogEndpoint: changelogEndpoint,
		client:            client,
		now:               now,
	}, nil
}

// Check returns a safe status view. Network, response and release metadata
// failures are represented by Status, never returned verbatim.
func (checker *Checker) Check(ctx context.Context, force bool) Result {
	if checker == nil {
		return Result{Status: "check_failed"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := checker.now().UTC()
	if !force {
		checker.mu.Lock()
		cached, cachedAt, hasCached := checker.cached, checker.cachedAt, checker.hasCached
		checker.mu.Unlock()
		if hasCached && !now.Before(cachedAt) && now.Sub(cachedAt) < CacheTTL {
			return cached
		}
	}

	result := checker.fetch(ctx)
	cachedAt := checker.now().UTC()
	checker.mu.Lock()
	checker.cached = result
	checker.cachedAt = cachedAt
	checker.hasCached = true
	checker.mu.Unlock()
	return result
}

func (checker *Checker) fetch(ctx context.Context) Result {
	result := Result{Current: checker.currentVersion, ReleaseURL: DefaultReleaseURL}
	requestContext, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	type changelogResult struct {
		notes string
		err   error
	}
	changelogCh := make(chan changelogResult, 1)
	go func() {
		notes, err := checker.fetchChangelog(requestContext)
		changelogCh <- changelogResult{notes: notes, err: err}
	}()
	response, err := checker.fetchRelease(requestContext)
	changelog := <-changelogCh
	if err != nil {
		result.ReleaseNotes = boundedNotes(changelog.notes)
		return failed(result)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound && strings.EqualFold(result.Current, "dev") {
		result.Status = "development"
		result.ReleaseNotes = boundedNotes(changelog.notes)
		return result
	}
	if response.StatusCode != http.StatusOK || response.ContentLength > MaxResponseBytes {
		return failed(result)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil || len(body) > MaxResponseBytes || !utf8.Valid(body) {
		return failed(result)
	}
	var releases []releaseMetadata
	if err := json.Unmarshal(body, &releases); err != nil {
		return failed(result)
	}
	if len(releases) > maxReleaseEntries {
		return failed(result)
	}
	var selected releaseMetadata
	var latest string
	var latestVersion parsedVersion
	validRelease := false
	currentTag, currentVersion, currentValid := parseVersion(result.Current)
	var currentRelease releaseMetadata
	currentReleaseFound := false
	for _, release := range releases {
		if release.Draft {
			continue
		}
		candidate, candidateVersion, ok := parseVersion(release.TagName)
		if !ok {
			continue
		}
		if !validRelease || compareVersions(candidateVersion, latestVersion) > 0 {
			selected = release
			latest = candidate
			latestVersion = candidateVersion
			validRelease = true
		}
		if currentValid && compareVersions(candidateVersion, currentVersion) == 0 &&
			(!currentReleaseFound || candidate == currentTag) {
			currentRelease = release
			currentReleaseFound = true
		}
	}
	if !validRelease {
		if len(releases) == 0 || strings.EqualFold(result.Current, "dev") {
			result.Status = "development"
			result.ReleaseNotes = boundedNotes(changelog.notes)
			return result
		}
		result.Status = "invalid_release"
		return result
	}
	if currentValid && !currentReleaseFound {
		if exact, found := checker.fetchCurrentRelease(requestContext, currentTag, latest); found {
			if _, exactVersion, ok := parseVersion(exact.TagName); ok && compareVersions(exactVersion, currentVersion) == 0 {
				currentRelease = exact
				currentReleaseFound = true
			}
		}
	}
	if currentValid && currentReleaseFound && compareVersions(currentVersion, latestVersion) > 0 {
		if exactVersion, parsedExact, ok := parseVersion(currentRelease.TagName); ok && exactVersion == currentRelease.TagName &&
			compareVersions(parsedExact, latestVersion) > 0 && compareVersions(parsedExact, currentVersion) == 0 {
			selected = currentRelease
			latest = currentRelease.TagName
			latestVersion = parsedExact
		}
	}
	result.Latest = latest
	result.ReleaseURL = "https://github.com/yukkcat/media2api/releases/tag/" + url.PathEscape(latest)
	result.ReleaseNotes = boundedNotes(changelog.notes)
	if result.ReleaseNotes == "" {
		result.ReleaseNotes = boundedNotes(selected.Body)
	}
	if publishedAt, err := time.Parse(time.RFC3339, selected.PublishedAt); err == nil {
		result.PublishedAt = publishedAt.UTC().Format(time.RFC3339)
	}
	if currentReleaseFound {
		if publishedAt, err := time.Parse(time.RFC3339, currentRelease.PublishedAt); err == nil {
			result.CurrentPublishedAt = publishedAt.UTC().Format(time.RFC3339)
		}
	}

	if !currentValid {
		if strings.EqualFold(result.Current, "dev") {
			result.Status = "development"
		} else {
			result.Status = "invalid_current_version"
		}
		return result
	}
	if compareVersions(latestVersion, currentVersion) > 0 {
		result.Status = "update_available"
		result.UpdateAvailable = true
		return result
	}
	result.Status = "up_to_date"
	return result
}

// fetchCurrentRelease covers a GitHub Releases collection that omits the
// installed release. It is intentionally bounded to the installed version's
// exact tag (and one v-prefix variant), and only trusts a published Release
// whose tag resolves to the same semantic version.
func (checker *Checker) fetchCurrentRelease(ctx context.Context, currentTag, listedTag string) (releaseMetadata, bool) {
	endpoint, ok := exactReleaseEndpoint(checker.endpoint)
	if !ok {
		return releaseMetadata{}, false
	}

	variants := []string{currentTag}
	if strings.HasPrefix(listedTag, "v") {
		variants = []string{"v" + strings.TrimPrefix(currentTag, "v"), strings.TrimPrefix(currentTag, "v")}
	} else if strings.HasPrefix(currentTag, "v") {
		variants = []string{strings.TrimPrefix(currentTag, "v"), currentTag}
	}
	if len(variants) > maxExactReleaseLookups {
		variants = variants[:maxExactReleaseLookups]
	}

	for _, tag := range variants {
		requestURL := *endpoint
		requestURL.Path = strings.TrimSuffix(requestURL.Path, "/") + "/tags/" + tag
		requestURL.RawPath = ""
		requestURL.RawQuery = ""
		requestURL.ForceQuery = false
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
		if err != nil {
			return releaseMetadata{}, false
		}
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("Accept-Encoding", "identity")
		request.Header.Set("User-Agent", "media2api-update-check/1.0")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		response, err := checker.client.Do(request)
		if err != nil {
			return releaseMetadata{}, false
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
		_ = response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			continue
		}
		if response.StatusCode != http.StatusOK || response.ContentLength > MaxResponseBytes ||
			readErr != nil || len(body) > MaxResponseBytes || !utf8.Valid(body) {
			return releaseMetadata{}, false
		}
		var release releaseMetadata
		if json.Unmarshal(body, &release) != nil || release.Draft || release.TagName != tag {
			return releaseMetadata{}, false
		}
		if _, _, ok := parseVersion(release.TagName); !ok {
			return releaseMetadata{}, false
		}
		return release, true
	}
	return releaseMetadata{}, false
}

func exactReleaseEndpoint(value string) (*url.URL, bool) {
	parsed, err := url.Parse(value)
	if err != nil || !strings.HasSuffix(parsed.Path, "/releases") {
		return nil, false
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed, true
}

func (checker *Checker) fetchRelease(ctx context.Context) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, checker.endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", "media2api-update-check/1.0")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	return checker.client.Do(request)
}

func (checker *Checker) fetchChangelog(ctx context.Context) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, checker.changelogEndpoint, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github.raw+json")
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", "media2api-update-check/1.0")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	response, err := checker.client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK || response.ContentLength > MaxResponseBytes {
		return "", fmt.Errorf("changelog request returned status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil || len(body) > MaxResponseBytes || !utf8.Valid(body) {
		return "", fmt.Errorf("changelog response is invalid")
	}
	return string(body), nil
}

func validEndpoint(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Host != "" && parsed.User == nil && parsed.Fragment == "" &&
		(parsed.Scheme == "https" || parsed.Scheme == "http")
}

func failed(result Result) Result {
	result.Status = "check_failed"
	return result
}

func displayVersion(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	if len(value) > 128 {
		return "unknown"
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "unknown"
		}
	}
	return value
}

func boundedNotes(value string) string {
	value = strings.ToValidUTF8(value, "�")
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r >= 0x20 && r != 0x7f {
			return r
		}
		return -1
	}, value)
	if len(value) <= maxReleaseNotesBytes {
		return value
	}
	value = value[:maxReleaseNotesBytes]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + "…"
}

type parsedVersion struct {
	major, minor, patch uint64
	prerelease          []string
}

// IsNewerVersion accepts only semantic versions and prevents downgrade installs.
func IsNewerVersion(candidate, current string) bool {
	_, next, nextOK := parseVersion(candidate)
	_, previous, previousOK := parseVersion(current)
	return nextOK && previousOK && compareVersions(next, previous) > 0
}

func parseVersion(value string) (string, parsedVersion, bool) {
	value = strings.TrimSpace(value)
	match := semanticVersion.FindStringSubmatch(value)
	if match == nil {
		return "", parsedVersion{}, false
	}
	var version parsedVersion
	for index, target := range []*uint64{&version.major, &version.minor, &version.patch} {
		parsed, err := parseUint(match[index+1])
		if err != nil {
			return "", parsedVersion{}, false
		}
		*target = parsed
	}
	if match[4] != "" {
		version.prerelease = strings.Split(match[4], ".")
		for _, identifier := range version.prerelease {
			if len(identifier) > 1 && identifier[0] == '0' && allDigits(identifier) {
				return "", parsedVersion{}, false
			}
		}
	}
	return value, version, true
}

func parseUint(value string) (uint64, error) {
	var result uint64
	for _, digit := range value {
		if digit < '0' || digit > '9' || result > (^uint64(0)-uint64(digit-'0'))/10 {
			return 0, errors.New("invalid version number")
		}
		result = result*10 + uint64(digit-'0')
	}
	return result, nil
}

func allDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return value != ""
}

func compareVersions(left, right parsedVersion) int {
	for _, pair := range [][2]uint64{{left.major, right.major}, {left.minor, right.minor}, {left.patch, right.patch}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	if len(left.prerelease) == 0 || len(right.prerelease) == 0 {
		if len(left.prerelease) == len(right.prerelease) {
			return 0
		}
		if len(left.prerelease) == 0 {
			return 1
		}
		return -1
	}
	for index := 0; index < len(left.prerelease) && index < len(right.prerelease); index++ {
		leftPart, rightPart := left.prerelease[index], right.prerelease[index]
		leftNumeric, rightNumeric := allDigits(leftPart), allDigits(rightPart)
		switch {
		case leftNumeric && rightNumeric:
			leftNumber, _ := parseUint(leftPart)
			rightNumber, _ := parseUint(rightPart)
			if leftNumber < rightNumber {
				return -1
			}
			if leftNumber > rightNumber {
				return 1
			}
		case leftNumeric != rightNumeric:
			if leftNumeric {
				return -1
			}
			return 1
		default:
			if compared := strings.Compare(leftPart, rightPart); compared != 0 {
				return compared
			}
		}
	}
	if len(left.prerelease) < len(right.prerelease) {
		return -1
	}
	if len(left.prerelease) > len(right.prerelease) {
		return 1
	}
	return 0
}
