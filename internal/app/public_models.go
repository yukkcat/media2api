package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

type publicModelLister interface {
	ListAuthorizedModels(context.Context, intake.AuthenticatedClient) ([]string, error)
}

type postgresPublicModelLister struct{ pool *pgxpool.Pool }

func (lister postgresPublicModelLister) ListAuthorizedModels(ctx context.Context, client intake.AuthenticatedClient) ([]string, error) {
	if lister.pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	tenantID, err := controlplane.DecodeID(client.TenantID, controlplane.IDTenant)
	if err != nil {
		return nil, err
	}
	clientKeyID, err := controlplane.DecodeID(client.ClientKeyID, controlplane.IDClientKey)
	if err != nil {
		return nil, err
	}
	rows, err := lister.pool.Query(ctx, `
		SELECT pm.public_id
		FROM public_models AS pm
		JOIN model_revisions AS mr
		  ON mr.tenant_id = pm.tenant_id
		 AND mr.public_model_id = pm.id
		 AND mr.id = pm.active_revision_id
		JOIN client_key_model_grants AS grant_row
		  ON grant_row.tenant_id = pm.tenant_id
		 AND grant_row.public_model_id = pm.id
		WHERE pm.tenant_id = $1
		  AND grant_row.client_key_id = $2
		  AND pm.status = 'ACTIVE'
		  AND pm.deleted_at IS NULL
		  AND mr.status = 'PUBLISHED'
		ORDER BY pm.public_id
		LIMIT 1000`, tenantID, clientKeyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	models := make([]string, 0)
	for rows.Next() {
		var modelID string
		if err := rows.Scan(&modelID); err != nil {
			return nil, err
		}
		models = append(models, modelID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return models, nil
}

type publicModelResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type publicModelListResponse struct {
	Object string                `json:"object"`
	Data   []publicModelResponse `json:"data"`
}

type publicModelErrorResponse struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Param   string `json:"param"`
		Code    string `json:"code"`
	} `json:"error"`
}

func newPublicModelsHandler(authenticator clienthttp.Authenticator, lister publicModelLister, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			writer.Header().Set("Allow", http.MethodGet)
			writePublicModelError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET to list models", "invalid_request_error")
			return
		}
		token, ok := bearerToken(request)
		if !ok || authenticator == nil {
			writePublicModelError(writer, http.StatusUnauthorized, "invalid_client_key", "Missing, invalid, or disabled Client Key", "authentication_error")
			return
		}
		principal, err := authenticator.Authenticate(request.Context(), token)
		if err != nil {
			if !errors.Is(err, clienthttp.ErrInvalidClientKey) {
				logger.Error("Client Key authentication failed while listing models", "error", err)
				writePublicModelError(writer, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error")
				return
			}
			writePublicModelError(writer, http.StatusUnauthorized, "invalid_client_key", "Missing, invalid, or disabled Client Key", "authentication_error")
			return
		}
		if err := principal.Validate(); err != nil {
			logger.Error("Client Key authenticator returned invalid principal while listing models", "error", err)
			writePublicModelError(writer, http.StatusInternalServerError, "internal_error", "An unexpected server failure occurred", "server_error")
			return
		}
		models, err := lister.ListAuthorizedModels(request.Context(), principal)
		if err != nil {
			logger.Error("authorized model catalog failed", "error", err)
			writePublicModelError(writer, http.StatusInternalServerError, "internal_error", "The model catalog is temporarily unavailable", "server_error")
			return
		}
		data := make([]publicModelResponse, 0, len(models))
		for _, modelID := range models {
			data = append(data, publicModelResponse{ID: modelID, Object: "model", OwnedBy: "media2api"})
		}
		writePublicModelJSON(writer, http.StatusOK, publicModelListResponse{Object: "list", Data: data})
	})
}

func writePublicModelJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body)
}

func writePublicModelError(writer http.ResponseWriter, status int, code, message, errorType string) {
	body := publicModelErrorResponse{}
	body.Error.Code, body.Error.Message, body.Error.Type = code, message, errorType
	writePublicModelJSON(writer, status, body)
}

// mountPublicModelRoute keeps Gemini's /v1/models/{model}:generateContent
// route intact while adding the exact OpenAI-compatible model-list endpoint.
func mountPublicModelRoute(base, models http.Handler) http.Handler {
	if base == nil || models == nil {
		return base
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if (request.URL.Path == "/v1/models" || request.URL.Path == "/v1/models/") && request.Method == http.MethodGet {
			models.ServeHTTP(writer, request)
			return
		}
		base.ServeHTTP(writer, request)
	})
}

var _ publicModelLister = postgresPublicModelLister{}
