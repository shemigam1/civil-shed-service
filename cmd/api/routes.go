package main

import (
	"net/http"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/httpx"
)

// routes builds the whole handler tree. The API lives under /api on the same
// origin as the app, so the session cookie needs no CORS.
//
// Each module registers its own routes on the api router.
func (app *application) routes() (http.Handler, error) {
	api := httpx.NewRouter()
	api.Handle("GET /status", httpx.HandlerFunc(app.status))
	app.identityHTTP.Routes(api)

	root := http.NewServeMux()
	root.Handle("/api/", http.StripPrefix("/api", api))
	// Everything outside /api is served by the proxy/static host, not us.
	root.Handle("/", httpx.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return httpx.NotFound()
	}))

	crossOrigin, err := httpx.CrossOrigin(app.config.trustedOrigins...)
	if err != nil {
		return nil, err
	}

	// Outermost first.
	return httpx.Chain(root,
		httpx.AssignRequestID,
		httpx.LogRequests(app.logger, app.config.trustedProxies),
		httpx.RecoverPanic,
		crossOrigin,
		auth.Middleware(app.identity, app.cookie),
	), nil
}
