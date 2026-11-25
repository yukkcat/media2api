package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type Server struct {
	httpServer      *http.Server
	shutdownTimeout time.Duration
	logger          *slog.Logger
}

type Readiness func(context.Context) error

// Routes describes the handlers served by one Media2API process. Operator is
// mounted under /operator/v1 while API keeps the public protocol routes.
type Routes struct {
	API      http.Handler
	Operator http.Handler
	Web      http.Handler
}

func New(address string, shutdownTimeout time.Duration, logger *slog.Logger, version string, apiHandler http.Handler, readiness ...Readiness) *Server {
	handler := NewHandler(version, apiHandler, readiness...)
	return &Server{
		httpServer: &http.Server{
			Addr:              address,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       60 * time.Second,
			IdleTimeout:       60 * time.Second,
		},
		shutdownTimeout: shutdownTimeout,
		logger:          logger,
	}
}

// NewApplication is the single-process production entry point. It keeps the
// privileged Operator surface on its explicit prefix and serves the console
// only after API and Operator routes have had a chance to match.
func NewApplication(address string, shutdownTimeout time.Duration, logger *slog.Logger, version string, routes Routes, readiness ...Readiness) *Server {
	handler := NewApplicationHandler(version, routes, readiness...)
	return &Server{
		httpServer: &http.Server{
			Addr:              address,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       60 * time.Second,
			IdleTimeout:       60 * time.Second,
		},
		shutdownTimeout: shutdownTimeout,
		logger:          logger,
	}
}

func NewHandler(version string, apiHandler http.Handler, readiness ...Readiness) http.Handler {
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(middleware.Recoverer)
	router.Use(boundResponseWrites(responseWriteTimeout))

	router.Get("/health/live", jsonHandler(http.StatusOK, map[string]string{
		"status": "up",
	}))
	ready := Readiness(nil)
	if len(readiness) != 0 {
		ready = readiness[0]
	}
	router.Get("/health/ready", readinessHandler(ready))
	router.Get("/version", jsonHandler(http.StatusOK, map[string]string{
		"version": version,
	}))
	if apiHandler != nil {
		router.Mount("/", apiHandler)
	}

	return router
}

func NewApplicationHandler(version string, routes Routes, readiness ...Readiness) http.Handler {
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(middleware.Recoverer)
	router.Use(boundResponseWrites(responseWriteTimeout))
	router.Get("/health/live", jsonHandler(http.StatusOK, map[string]string{"status": "up"}))
	ready := Readiness(nil)
	if len(readiness) != 0 {
		ready = readiness[0]
	}
	router.Get("/health/ready", readinessHandler(ready))
	router.Get("/version", jsonHandler(http.StatusOK, map[string]string{"version": version}))

	// The public API deliberately owns only protocol prefixes. Keeping the
	// single-page app on the ServeMux root leaves the Go process as the only
	// production entry point without allowing a client route to swallow page
	// navigations.
	application := http.NewServeMux()
	operatorRoute := routes.Operator
	if operatorRoute == nil {
		operatorRoute = http.NotFoundHandler()
	}
	application.Handle("/operator/v1", operatorRoute)
	application.Handle("/operator/v1/", operatorRoute)
	apiRoute := routes.API
	if apiRoute == nil {
		apiRoute = http.NotFoundHandler()
	}
	for _, prefix := range []string{"/v1", "/v1/", "/v1beta", "/v1beta/", "/protocols", "/protocols/"} {
		application.Handle(prefix, apiRoute)
	}
	if routes.Web != nil {
		application.Handle("/", routes.Web)
	}
	router.Mount("/", application)
	return router
}

func readinessHandler(readiness Readiness) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if readiness != nil {
			if err := readiness(request.Context()); err != nil {
				jsonHandler(http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})(response, request)
				return
			}
		}
		jsonHandler(http.StatusOK, map[string]string{"status": "ready"})(response, request)
	}
}

func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("HTTP server listening", "address", s.httpServer.Addr)
		errCh <- s.httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			return err
		}
		err := <-errCh
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func jsonHandler(status int, body any) http.HandlerFunc {
	return func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(status)
		_ = json.NewEncoder(response).Encode(body)
	}
}
