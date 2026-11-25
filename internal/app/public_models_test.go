package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

type publicModelListerFunc func(context.Context, intake.AuthenticatedClient) ([]string, error)

func (f publicModelListerFunc) ListAuthorizedModels(ctx context.Context, client intake.AuthenticatedClient) ([]string, error) {
	return f(ctx, client)
}

func TestPublicModelsListsOnlyAuthenticatedAuthorizedModels(t *testing.T) {
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "valid" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return intake.AuthenticatedClient{TenantID: "ten_01ARZ3NDEKTSV4RRFFQ69G5FB1", ClientKeyID: "ck_01ARZ3NDEKTSV4RRFFQ69G5FB1", ProtocolMode: "ALL"}, nil
	})
	var got intake.AuthenticatedClient
	handler := newPublicModelsHandler(authenticator, publicModelListerFunc(func(_ context.Context, client intake.AuthenticatedClient) ([]string, error) {
		got = client
		return []string{"image-pro", "image-pro:fast"}, nil
	}), nil)
	request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	request.Header.Set("Authorization", "Bearer valid")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || got.ClientKeyID == "" {
		t.Fatalf("status=%d body=%s client=%+v", response.Code, response.Body.String(), got)
	}
	var body publicModelListResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Object != "list" || len(body.Data) != 2 || body.Data[0].Object != "model" || body.Data[0].OwnedBy != "media2api" {
		t.Fatalf("body=%+v", body)
	}
}

func TestPublicModelsRejectsMissingKeyAndWrongMethod(t *testing.T) {
	handler := newPublicModelsHandler(clienthttp.AuthenticatorFunc(func(context.Context, string) (intake.AuthenticatedClient, error) {
		return intake.AuthenticatedClient{}, nil
	}), publicModelListerFunc(func(context.Context, intake.AuthenticatedClient) ([]string, error) { return nil, nil }), nil)
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if missing.Code != http.StatusUnauthorized || !contains(missing.Body.String(), "invalid_client_key") {
		t.Fatalf("missing key: %d %s", missing.Code, missing.Body.String())
	}
	wrongMethod := httptest.NewRecorder()
	handler.ServeHTTP(wrongMethod, httptest.NewRequest(http.MethodPost, "/v1/models", nil))
	if wrongMethod.Code != http.StatusMethodNotAllowed || wrongMethod.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("wrong method: %d %s", wrongMethod.Code, wrongMethod.Body.String())
	}
}

func TestMountPublicModelRouteDoesNotShadowGeminiModelRoutes(t *testing.T) {
	models := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	base := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	handler := mountPublicModelRoute(base, models)
	list := httptest.NewRecorder()
	handler.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d", list.Code)
	}
	gemini := httptest.NewRecorder()
	handler.ServeHTTP(gemini, httptest.NewRequest(http.MethodPost, "/v1/models/image-pro:generateContent", nil))
	if gemini.Code != http.StatusAccepted {
		t.Fatalf("gemini status=%d", gemini.Code)
	}
}

func contains(value, part string) bool {
	return len(value) >= len(part) && strings.Contains(value, part)
}
