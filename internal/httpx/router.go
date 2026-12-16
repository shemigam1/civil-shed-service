package httpx

import "net/http"

// Router is an http.ServeMux whose "no route" and "wrong method" responses
// use the API's JSON error format instead of ServeMux's plain text.
//
// Register routes exactly as on a ServeMux:
//
//	rt.Handle("GET /today", httpx.HandlerFunc(h.today))
//
// Don't register a catch-all "/" pattern: it matches every method, so a
// request with the wrong method would get a 404 instead of a 405.
type Router struct {
	*http.ServeMux
}

func NewRouter() *Router {
	return &Router{ServeMux: http.NewServeMux()}
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, pattern := rt.Handler(r); pattern != "" {
		// Dispatch through the mux itself so r.PathValue is populated.
		rt.ServeMux.ServeHTTP(w, r)
		return
	}

	// No pattern matched: ServeMux would answer with a plain-text 404 or 405,
	// or a redirect (e.g. to add a trailing slash). Capture what it would do.
	h, _ := rt.Handler(r)
	rec := &statusRecorder{header: http.Header{}}
	h.ServeHTTP(rec, r)

	switch rec.status {
	case http.StatusNotFound:
		WriteError(w, r, NotFound())
	case http.StatusMethodNotAllowed:
		WriteError(w, r, MethodNotAllowed(r.Method, rec.header.Get("Allow")))
	default:
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.status)
	}
}

// statusRecorder captures the status and headers ServeMux's built-in
// handlers write, discarding the body.
type statusRecorder struct {
	header http.Header
	status int
}

func (s *statusRecorder) Header() http.Header { return s.header }

func (s *statusRecorder) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.WriteHeader(http.StatusOK)
	return len(b), nil
}
