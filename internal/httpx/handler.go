package httpx

import "net/http"

// HandlerFunc is an HTTP handler that returns its error instead of writing it.
//
//	func (h *Handler) getPaper(w http.ResponseWriter, r *http.Request) error {
//		paper, err := h.svc.Paper(r.Context(), id)
//		if errors.Is(err, papers.ErrNotFound) {
//			return httpx.NotFound()
//		}
//		if err != nil {
//			return err // logged, sent as a generic 500
//		}
//		return httpx.JSON(w, http.StatusOK, toPaperResponse(paper))
//	}
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP lets a HandlerFunc be registered directly:
// mux.Handle("GET /papers/{id}", httpx.HandlerFunc(h.getPaper)).
func (fn HandlerFunc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := fn(w, r); err != nil {
		WriteError(w, r, err)
	}
}
