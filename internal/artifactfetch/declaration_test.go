package artifactfetch

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"

	"github.com/yukkcat/media2api/internal/egress"
)

func TestDeclarationFetchBlocksRedirectBeforeNextRequest(t *testing.T) {
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Accept") != "application/json, text/plain" {
			t.Error("wrong Accept header")
		}
		w.Header().Set("Location", "/redirected.json")
		w.WriteHeader(302)
	}))
	defer server.Close()
	address, _ := url.Parse(server.URL)
	fetcher, err := New(FetchPolicy{Accept: "application/json, text/plain", DisallowRedirects: true, AllowedPorts: map[int]struct{}{portOf(t, address): {}}, AllowAddress: func(a netip.Addr) bool { return a.IsLoopback() }, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, Egress: egress.NewFactory(egress.Selector{Direct: true})}) // test server only
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fetcher.Open(context.Background(), server.URL); !errors.Is(err, ErrTooManyRedirects) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if _, err = New(FetchPolicy{Accept: "application/json\r\nX-Secret: value"}); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatal("header injection accepted")
	}
}
