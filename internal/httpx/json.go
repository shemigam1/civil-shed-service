// Package httpx holds the HTTP plumbing shared by every module: JSON
// responses, the error format, the router and the middleware.
package httpx

import (
	"encoding/json/v2"
	"net/http"
)

// JSON writes data as a compact JSON response with the given status.
//
// Response structs must carry json tags: encoding/json/v2 matches names
// case-sensitively and otherwise uses the Go field name as the key.
func JSON(w http.ResponseWriter, status int, data any) error {
	return JSONWithHeaders(w, status, data, nil)
}

// JSONWithHeaders is JSON plus extra response headers.
func JSONWithHeaders(w http.ResponseWriter, status int, data any, headers http.Header) error {
	js, err := json.Marshal(data, json.Deterministic(true))
	if err != nil {
		return err
	}

	js = append(js, '\n')

	for key, values := range headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err = w.Write(js)
	return err
}
