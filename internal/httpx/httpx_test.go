package httpx

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shemigami/civil-shed-service/internal/request"
	"github.com/shemigami/civil-shed-service/internal/validator"
)

type errResp struct {
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Fields  map[string]string `json:"fields"`
	} `json:"error"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) errResp {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json (body %q)", ct, rec.Body.String())
	}
	var e errResp
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return e
}

func serve(h http.Handler, method, target string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	for _, m := range mod {
		m(r)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestRouter(t *testing.T) {
	rt := NewRouter()
	rt.Handle("GET /papers/{id}", HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return JSON(w, http.StatusOK, map[string]string{"id": r.PathValue("id")})
	}))
	rt.Handle("POST /papers/{id}", HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return nil
	}))
	rt.Handle("GET /dir/", HandlerFunc(func(w http.ResponseWriter, r *http.Request) error { return nil }))

	t.Run("match populates path values", func(t *testing.T) {
		rec := serve(rt, "GET", "/papers/abc")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"abc"`) {
			t.Fatalf("got %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown path is a JSON 404", func(t *testing.T) {
		rec := serve(rt, "GET", "/nope")
		if rec.Code != 404 || decodeErr(t, rec).Error.Code != CodeNotFound {
			t.Fatalf("got %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("wrong method is a JSON 405 with Allow", func(t *testing.T) {
		rec := serve(rt, "DELETE", "/papers/abc")
		if rec.Code != 405 || decodeErr(t, rec).Error.Code != CodeMethodNotAllowed {
			t.Fatalf("got %d %q", rec.Code, rec.Body.String())
		}
		if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") || !strings.Contains(allow, "POST") {
			t.Fatalf("Allow = %q", allow)
		}
	})

	t.Run("redirects pass through", func(t *testing.T) {
		rec := serve(rt, "GET", "/dir")
		if rec.Code < 300 || rec.Code > 399 || rec.Header().Get("Location") != "/dir/" {
			t.Fatalf("got %d, Location %q", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestWriteError(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		check      func(t *testing.T, e errResp)
	}{
		{
			name:       "api error is sent as is",
			err:        NewError(http.StatusForbidden, "not_verified", "Verify your school email first."),
			wantStatus: 403,
			wantCode:   "not_verified",
		},
		{
			name: "validation carries fields",
			err: func() error {
				var v validator.Validator
				v.AddFieldError("email", "Enter a valid email.")
				return Validation(v)
			}(),
			wantStatus: 422,
			wantCode:   CodeValidationFailed,
			check: func(t *testing.T, e errResp) {
				if e.Error.Fields["email"] != "Enter a valid email." {
					t.Fatalf("fields = %v", e.Error.Fields)
				}
			},
		},
		{
			name:       "decode error becomes 400",
			err:        &request.BadRequestError{Message: "request body must not be empty"},
			wantStatus: 400,
			wantCode:   CodeBadRequest,
		},
		{
			name:       "wrapped api error is found",
			err:        errors.Join(errors.New("context"), NotFound()),
			wantStatus: 404,
			wantCode:   CodeNotFound,
		},
		{
			name:       "unknown error hides details",
			err:        errors.New("pq: password authentication failed for user secret"),
			wantStatus: 500,
			wantCode:   CodeInternal,
			check: func(t *testing.T, e errResp) {
				if strings.Contains(e.Error.Message, "secret") {
					t.Fatalf("internal detail leaked: %q", e.Error.Message)
				}
			},
		},
		{
			name:       "empty message doesn't panic",
			err:        NewError(http.StatusBadRequest, CodeBadRequest, ""),
			wantStatus: 400,
			wantCode:   CodeBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := HandlerFunc(func(w http.ResponseWriter, r *http.Request) error { return tc.err })
			rec := serve(h, "GET", "/")
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			e := decodeErr(t, rec)
			if e.Error.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", e.Error.Code, tc.wantCode)
			}
			if tc.check != nil {
				tc.check(t, e)
			}
		})
	}
}

func TestJSONIsCompact(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := JSON(rec, 200, map[string]any{"a": 1, "b": []int{1, 2}}); err != nil {
		t.Fatal(err)
	}
	if got := rec.Body.String(); got != "{\"a\":1,\"b\":[1,2]}\n" {
		t.Fatalf("body = %q", got)
	}
}

func TestRecoverPanic(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}), RecoverPanic)

	rec := serve(h, "GET", "/")
	if rec.Code != 500 || decodeErr(t, rec).Error.Code != CodeInternal {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Connection") != "close" {
		t.Fatal("expected Connection: close after a panic")
	}
}

func TestCrossOrigin(t *testing.T) {
	mw, err := CrossOrigin()
	if err != nil {
		t.Fatal(err)
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := mw(ok)

	crossSite := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
	sameOrigin := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") }

	if rec := serve(h, "POST", "/", crossSite); rec.Code != 403 || decodeErr(t, rec).Error.Code != CodeCrossOrigin {
		t.Fatalf("cross-site POST: got %d %q", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "POST", "/", sameOrigin); rec.Code != 204 {
		t.Fatalf("same-origin POST: got %d", rec.Code)
	}
	if rec := serve(h, "GET", "/", crossSite); rec.Code != 204 {
		t.Fatalf("cross-site GET should be allowed: got %d", rec.Code)
	}
	if rec := serve(h, "POST", "/"); rec.Code != 204 {
		t.Fatalf("non-browser POST (no headers) should be allowed: got %d", rec.Code)
	}

	if _, err := CrossOrigin("not a url"); err == nil {
		t.Fatal("expected an error for an invalid trusted origin")
	}
}

func TestRequestIDReachesLoggerAndHeader(t *testing.T) {
	var seen string
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestID(r.Context())
	}), AssignRequestID)

	rec := serve(h, "GET", "/")
	if seen == "" || rec.Header().Get("X-Request-ID") != seen {
		t.Fatalf("context id %q, header %q", seen, rec.Header().Get("X-Request-ID"))
	}
}
