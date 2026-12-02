package updatecheck

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/egress"
)

func testChangelog(writer http.ResponseWriter, request *http.Request) bool {
	if request.URL.Path != "/changelog" {
		return false
	}
	if request.Header.Get("Accept") != "application/vnd.github.raw+json" {
		writer.WriteHeader(http.StatusBadRequest)
		return true
	}
	_, _ = fmt.Fprint(writer, "# 更新日志\n\n## 未发布\n\n- [测试] 远端更新日志可读取。\n")
	return true
}

func testConfig(server *httptest.Server, current, endpoint string) Config {
	return Config{
		CurrentVersion:    current,
		APIEndpoint:       endpoint,
		ChangelogEndpoint: server.URL + "/changelog",
		Client:            server.Client(),
	}
}

func TestCheckerUsesSafeReleaseFieldsAndBuildsURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		if request.Header.Get("Accept") == "" {
			t.Fatalf("request = %s %s, accept=%q", request.Method, request.URL.Path, request.Header.Get("Accept"))
		}
		switch request.URL.Path {
		case "/releases":
			_, _ = fmt.Fprint(writer, `[{"tag_name":"v1.2.0","html_url":"https://evil.example/release","body":"# Notes\n- Fix","published_at":"2026-11-13T08:30:00Z","token":"do not expose"}]`)
		case "/releases/tags/v1.1.0":
			_, _ = fmt.Fprint(writer, `{"tag_name":"v1.1.0","published_at":"2026-11-12T08:30:00Z"}`)
		default:
			t.Fatalf("unexpected request = %s %s", request.Method, request.URL.Path)
		}
	}))
	defer server.Close()

	checker, err := New(testConfig(server, "v1.1.0", server.URL+"/releases"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), false)
	if result.Status != "update_available" || !result.UpdateAvailable || result.Latest != "v1.2.0" {
		t.Fatalf("result = %+v", result)
	}
	if result.ReleaseURL != "https://github.com/yukkcat/media2api/releases/tag/v1.2.0" {
		t.Fatalf("release URL = %q", result.ReleaseURL)
	}
	if strings.Contains(result.ReleaseURL, "evil.example") || strings.Contains(result.ReleaseNotes, "token") || result.PublishedAt != "2026-11-13T08:30:00Z" || result.CurrentPublishedAt != "2026-11-12T08:30:00Z" {
		t.Fatalf("unsafe or unnormalized fields = %+v", result)
	}
}

func TestCheckerReadsRemoteChangelog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		writer.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	checker, err := New(testConfig(server, "dev", server.URL+"/latest"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), false)
	if result.Status != "development" || result.Latest != "" || result.ReleaseURL != DefaultReleaseURL || !strings.Contains(result.ReleaseNotes, "远端更新日志可读取") {
		t.Fatalf("remote changelog result = %+v", result)
	}
}

func TestCheckerUsesOnlyRemoteNotesWhenChangelogIsUnavailable(t *testing.T) {
	for _, test := range []struct {
		name        string
		releaseCode int
		wantNotes   string
	}{
		{name: "release body fallback", releaseCode: http.StatusOK, wantNotes: "Release notes from GitHub"},
		{name: "no release or changelog", releaseCode: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/changelog" {
					writer.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				writer.WriteHeader(test.releaseCode)
				_, _ = fmt.Fprint(writer, `[{"tag_name":"v1.1.0","body":"Release notes from GitHub"}]`)
			}))
			defer server.Close()
			checker, err := New(testConfig(server, "dev", server.URL+"/releases"))
			if err != nil {
				t.Fatal(err)
			}
			result := checker.Check(context.Background(), false)
			if result.ReleaseNotes != test.wantNotes || result.Status != "development" {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestNewUsesOutboundProxySelectorTransport(t *testing.T) {
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		proxyCalls.Add(1)
		if request.URL.Scheme != "http" || request.URL.Host != "release.example" {
			t.Errorf("proxy request target = %s, want http://release.example", request.URL)
		}
		_, _ = fmt.Fprint(writer, `[{"tag_name":"v1.1.0"}]`)
	}))
	defer proxy.Close()
	checker, err := New(Config{
		CurrentVersion:    "v1.0.0",
		APIEndpoint:       "http://release.example/latest",
		ChangelogEndpoint: "http://release.example/changelog",
		Egress:            egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) { return proxy.URL, nil }}),
	})
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), true)
	if result.Latest != "v1.1.0" || proxyCalls.Load() != 1 {
		t.Fatalf("result=%+v proxy calls=%d", result, proxyCalls.Load())
	}
}

func TestCheckerCachesAndForceRefreshes(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		calls.Add(1)
		_, _ = fmt.Fprint(writer, `[{"tag_name":"v1.1.0"}]`)
	}))
	defer server.Close()

	current := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	config := testConfig(server, "v1.0.0", server.URL)
	config.Now = func() time.Time { return current }
	checker, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	checker.Check(context.Background(), false)
	checker.Check(context.Background(), false)
	if calls.Load() != 1 {
		t.Fatalf("cached calls = %d, want 1", calls.Load())
	}
	checker.Check(context.Background(), true)
	if calls.Load() != 2 {
		t.Fatalf("forced calls = %d, want 2", calls.Load())
	}
	current = current.Add(CacheTTL)
	checker.Check(context.Background(), false)
	if calls.Load() != 3 {
		t.Fatalf("expired calls = %d, want 3", calls.Load())
	}
}

func TestCheckerHandlesDevelopmentAndInvalidCurrentVersions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		_, _ = fmt.Fprint(writer, `[{"tag_name":"v1.1.0"}]`)
	}))
	defer server.Close()
	for _, test := range []struct {
		name    string
		current string
		status  string
	}{
		{name: "development", current: "dev", status: "development"},
		{name: "invalid", current: "release-branch", status: "invalid_current_version"},
	} {
		t.Run(test.name, func(t *testing.T) {
			checker, err := New(testConfig(server, test.current, server.URL))
			if err != nil {
				t.Fatal(err)
			}
			result := checker.Check(context.Background(), false)
			if result.Status != test.status || result.UpdateAvailable {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestCheckerReportsDevelopmentWhenNoReleaseExists(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		writer.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(writer, `{"message":"Not Found"}`)
	}))
	defer server.Close()

	checker, err := New(testConfig(server, "dev", server.URL))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), false)
	if result.Status != "development" || result.Latest != "" || result.UpdateAvailable {
		t.Fatalf("result = %+v", result)
	}
}

func TestCheckerSelectsHighestNonDraftPrerelease(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		_, _ = fmt.Fprint(writer, `[
			{"tag_name":"v1.0.0","published_at":"2026-11-10T08:30:00Z"},
			{"tag_name":"v1.1.0-rc.1","published_at":"2026-11-13T08:30:00Z","body":"RC notes"},
			{"tag_name":"v9.0.0-rc.1","draft":true},
			{"tag_name":"latest"}
		]`)
	}))
	defer server.Close()
	checker, err := New(testConfig(server, "v1.0.0", server.URL+"/releases"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), true)
	if result.Status != "update_available" || result.Latest != "v1.1.0-rc.1" || !result.UpdateAvailable || result.CurrentPublishedAt != "2026-11-10T08:30:00Z" {
		t.Fatalf("result = %+v", result)
	}
}

func TestCheckerConfirmsInstalledReleaseWhenReleaseListOmitsIt(t *testing.T) {
	var exactCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		switch request.URL.Path {
		case "/repos/yukkcat/media2api/releases":
			if request.URL.Query().Get("per_page") != "30" {
				t.Errorf("release list query = %q", request.URL.RawQuery)
			}
			_, _ = fmt.Fprint(writer, `[{"tag_name":"v0.1.0-rc.2","body":"older listed release","published_at":"2026-12-01T10:00:00Z"}]`)
		case "/repos/yukkcat/media2api/releases/tags/v0.1.0-rc.3":
			exactCalls.Add(1)
			_, _ = fmt.Fprint(writer, `{"tag_name":"v0.1.0-rc.3","body":"installed release","published_at":"2026-12-02T10:00:00Z","draft":false}`)
		default:
			t.Errorf("unexpected request path %q", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	checker, err := New(testConfig(server, "v0.1.0-rc.3", server.URL+"/repos/yukkcat/media2api/releases?per_page=30"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), true)
	if result.Status != "up_to_date" || result.UpdateAvailable || result.Latest != "v0.1.0-rc.3" || result.PublishedAt != "2026-12-02T10:00:00Z" || result.CurrentPublishedAt != "2026-12-02T10:00:00Z" {
		t.Fatalf("result = %+v", result)
	}
	if exactCalls.Load() != 1 {
		t.Fatalf("exact release lookups = %d, want 1", exactCalls.Load())
	}
}

func TestCheckerLooksUpCurrentReleaseWhenItIsMissingFromList(t *testing.T) {
	var exactCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		switch request.URL.Path {
		case "/releases":
			_, _ = fmt.Fprint(writer, `[
				{"tag_name":"v1.3.0","published_at":"2026-11-20T10:00:00Z"},
				{"tag_name":"v1.2.0","published_at":"2026-11-19T10:00:00Z"}
			]`)
		case "/releases/tags/v1.0.0":
			exactCalls.Add(1)
			_, _ = fmt.Fprint(writer, `{"tag_name":"v1.0.0","published_at":"2026-10-01T10:00:00Z"}`)
		default:
			t.Errorf("unexpected request path %q", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	checker, err := New(testConfig(server, "v1.0.0", server.URL+"/releases"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), true)
	if result.Status != "update_available" || result.Latest != "v1.3.0" || result.CurrentPublishedAt != "2026-10-01T10:00:00Z" {
		t.Fatalf("result = %+v", result)
	}
	if exactCalls.Load() != 1 {
		t.Fatalf("exact release lookups = %d, want 1", exactCalls.Load())
	}
}

func TestCheckerIgnoresMissingExactRelease(t *testing.T) {
	var exactCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		if request.URL.Path == "/releases" {
			_, _ = fmt.Fprint(writer, `[{"tag_name":"v0.1.0-rc.2"}]`)
			return
		}
		if strings.HasPrefix(request.URL.Path, "/releases/tags/") {
			exactCalls.Add(1)
			http.NotFound(writer, request)
			return
		}
		t.Errorf("unexpected request path %q", request.URL.Path)
		http.NotFound(writer, request)
	}))
	defer server.Close()

	checker, err := New(testConfig(server, "0.1.0-rc.3", server.URL+"/releases"))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), true)
	if result.Status != "up_to_date" || result.UpdateAvailable || result.Latest != "v0.1.0-rc.2" {
		t.Fatalf("result = %+v", result)
	}
	if exactCalls.Load() != maxExactReleaseLookups {
		t.Fatalf("exact release lookups = %d, want at most %d", exactCalls.Load(), maxExactReleaseLookups)
	}
}

func TestCheckerRejectsInvalidReleaseAndHidesFailures(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		body     string
		wantCode string
	}{
		{name: "invalid tag", status: http.StatusOK, body: `[{"tag_name":"latest","html_url":"https://evil.example"}]`, wantCode: "invalid_release"},
		{name: "server failure", status: http.StatusBadGateway, body: `{"error":"secret upstream token"}`, wantCode: "check_failed"},
		{name: "release not found", status: http.StatusNotFound, body: `{"message":"Not Found"}`, wantCode: "check_failed"},
		{name: "request forbidden", status: http.StatusForbidden, body: `{"message":"Resource not accessible"}`, wantCode: "check_failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if testChangelog(writer, request) {
					return
				}
				writer.WriteHeader(test.status)
				_, _ = fmt.Fprint(writer, test.body)
			}))
			defer server.Close()
			checker, err := New(testConfig(server, "v1.0.0", server.URL))
			if err != nil {
				t.Fatal(err)
			}
			result := checker.Check(context.Background(), false)
			if result.Status != test.wantCode || result.UpdateAvailable || strings.Contains(fmt.Sprint(result), "secret") {
				t.Fatalf("result = %+v", result)
			}
			if test.wantCode == "invalid_release" && result.ReleaseURL != DefaultReleaseURL {
				t.Fatalf("invalid release URL = %q", result.ReleaseURL)
			}
		})
	}
}

func TestCheckerBoundsResponseSize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if testChangelog(writer, request) {
			return
		}
		_, _ = fmt.Fprint(writer, strings.Repeat("x", MaxResponseBytes+1))
	}))
	defer server.Close()
	checker, err := New(testConfig(server, "v1.0.0", server.URL))
	if err != nil {
		t.Fatal(err)
	}
	result := checker.Check(context.Background(), false)
	if result.Status != "check_failed" {
		t.Fatalf("result = %+v", result)
	}
}

func TestVersionsFollowSemanticVersionOrdering(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        int
	}{
		{left: "v1.0.0", right: "1.0.0", want: 0},
		{left: "1.0.0", right: "1.0.1", want: -1},
		{left: "1.0.0-rc.2", right: "1.0.0-rc.10", want: -1},
		{left: "1.0.0", right: "1.0.0-rc.1", want: 1},
	} {
		left, parsedLeft, ok := parseVersion(test.left)
		if !ok {
			t.Fatalf("parse left %q", test.left)
		}
		right, parsedRight, ok := parseVersion(test.right)
		if !ok {
			t.Fatalf("parse right %q", test.right)
		}
		if compareVersions(parsedLeft, parsedRight) != test.want || left == "" || right == "" {
			t.Fatalf("compare %q and %q = %d, want %d", test.left, test.right, compareVersions(parsedLeft, parsedRight), test.want)
		}
	}
}
