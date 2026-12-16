package identity

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/httpx"
	"github.com/shemigami/civil-shed-service/internal/ratelimit"
	"github.com/shemigami/civil-shed-service/internal/request"
	"github.com/shemigami/civil-shed-service/internal/validator"
)

// Error codes this module adds to the API contract.
const (
	CodeCodeInvalid     = "code_invalid"
	CodeCodeExpired     = "code_expired"
	CodeNotStudentEmail = "not_student_email"
	CodeEmailTaken      = "email_taken"
	CodeAlreadyStudent  = "already_student"
	CodeBanned          = "banned"
)

// Handler is the HTTP side of identity.
type Handler struct {
	svc            *Service
	cookie         auth.Cookie
	trustedProxies []netip.Prefix

	// Sending codes costs us an email and can be used to spam someone, so
	// it's limited per address and per IP. Verifying is limited too, on top
	// of the 5 attempts per code.
	sendPerEmail   *ratelimit.Limiter
	sendPerIP      *ratelimit.Limiter
	verifyPerEmail *ratelimit.Limiter
	verifyPerIP    *ratelimit.Limiter
}

func NewHandler(svc *Service, cookie auth.Cookie, trustedProxies []netip.Prefix) *Handler {
	return &Handler{
		svc:            svc,
		cookie:         cookie,
		trustedProxies: trustedProxies,
		sendPerEmail:   ratelimit.New(2*time.Minute, 3),   // 3 at once, then 1 every 2 min
		sendPerIP:      ratelimit.New(30*time.Second, 10), // a hostel shares one IP
		verifyPerEmail: ratelimit.New(time.Minute, 10),
		verifyPerIP:    ratelimit.New(10*time.Second, 30),
	}
}

// Routes registers the module's endpoints (served under /api).
func (h *Handler) Routes(rt *httpx.Router) {
	rt.Handle("POST /auth/code", httpx.HandlerFunc(h.requestCode))
	rt.Handle("POST /auth/verify", httpx.HandlerFunc(h.verifyCode))
	rt.Handle("POST /auth/logout", auth.RequireAuth(httpx.HandlerFunc(h.logout)))
	rt.Handle("POST /auth/logout-all", auth.RequireAuth(httpx.HandlerFunc(h.logoutAll)))

	rt.Handle("GET /me", auth.RequireAuth(httpx.HandlerFunc(h.me)))
	rt.Handle("POST /me/student-email", auth.RequireAuth(httpx.HandlerFunc(h.requestStudentCode)))
	rt.Handle("POST /me/student-email/verify", auth.RequireAuth(httpx.HandlerFunc(h.verifyStudentCode)))
}

// SweepLimits forgets idle rate-limit keys until ctx is done.
func (h *Handler) SweepLimits(ctx context.Context) {
	for _, l := range []*ratelimit.Limiter{h.sendPerEmail, h.sendPerIP, h.verifyPerEmail, h.verifyPerIP} {
		go l.Run(10*time.Minute, ctx.Done())
	}
}

// Requests and responses. Every field has a json tag (encoding/json/v2 is
// case-sensitive) and responses are separate from store types.

type emailRequest struct {
	Email string `json:"email"`
}

type verifyRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type codeSentResponse struct {
	ExpiresInSeconds int `json:"expires_in_seconds"`
}

type userResponse struct {
	ID          uuid.UUID       `json:"id"`
	DisplayName string          `json:"display_name"`
	Verified    bool            `json:"verified"`
	Emails      []emailResponse `json:"emails"`
}

type emailResponse struct {
	Email string `json:"email"`
	Kind  string `json:"kind"`
}

func toUserResponse(u User) userResponse {
	out := userResponse{
		ID:          u.ID,
		DisplayName: u.DisplayName,
		Verified:    u.Verified,
		Emails:      make([]emailResponse, 0, len(u.Emails)),
	}
	for _, e := range u.Emails {
		out.Emails = append(out.Emails, emailResponse{Email: e.Address, Kind: e.Kind})
	}
	return out
}

// Handlers: decode → validate → rate-limit → call the service → respond.

func (h *Handler) requestCode(w http.ResponseWriter, r *http.Request) error {
	var in emailRequest
	if err := request.DecodeJSONObject(w, r, &in); err != nil {
		return err
	}
	email, err := validEmail(in.Email)
	if err != nil {
		return err
	}
	if err := h.limit(r, h.sendPerEmail, email, h.sendPerIP); err != nil {
		return err
	}

	if err := h.svc.RequestLoginCode(r.Context(), email); err != nil {
		return toHTTPError(err)
	}
	return httpx.JSON(w, http.StatusAccepted, codeSentResponse{ExpiresInSeconds: int(codeTTL.Seconds())})
}

func (h *Handler) verifyCode(w http.ResponseWriter, r *http.Request) error {
	var in verifyRequest
	if err := request.DecodeJSONObject(w, r, &in); err != nil {
		return err
	}
	email, err := validEmail(in.Email)
	if err != nil {
		return err
	}
	if err := h.limit(r, h.verifyPerEmail, email, h.verifyPerIP); err != nil {
		return err
	}

	sess, err := h.svc.VerifyLoginCode(r.Context(), email, in.Code, deviceLabel(r))
	if err != nil {
		return toHTTPError(err)
	}
	h.cookie.Set(w, sess.Token, sess.ExpiresAt)
	return httpx.JSON(w, http.StatusOK, toUserResponse(sess.User))
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	if err := h.svc.Logout(r.Context(), auth.FromContext(r.Context()).SessionID); err != nil {
		return err
	}
	h.cookie.Clear(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) logoutAll(w http.ResponseWriter, r *http.Request) error {
	if err := h.svc.LogoutAll(r.Context(), auth.FromContext(r.Context()).UserID); err != nil {
		return err
	}
	h.cookie.Clear(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	u, err := h.svc.User(r.Context(), auth.FromContext(r.Context()).UserID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusOK, toUserResponse(u))
}

func (h *Handler) requestStudentCode(w http.ResponseWriter, r *http.Request) error {
	var in emailRequest
	if err := request.DecodeJSONObject(w, r, &in); err != nil {
		return err
	}
	email, err := validEmail(in.Email)
	if err != nil {
		return err
	}
	if err := h.limit(r, h.sendPerEmail, email, h.sendPerIP); err != nil {
		return err
	}

	userID := auth.FromContext(r.Context()).UserID
	if err := h.svc.RequestStudentCode(r.Context(), userID, email); err != nil {
		return toHTTPError(err)
	}
	return httpx.JSON(w, http.StatusAccepted, codeSentResponse{ExpiresInSeconds: int(codeTTL.Seconds())})
}

func (h *Handler) verifyStudentCode(w http.ResponseWriter, r *http.Request) error {
	var in verifyRequest
	if err := request.DecodeJSONObject(w, r, &in); err != nil {
		return err
	}
	email, err := validEmail(in.Email)
	if err != nil {
		return err
	}
	if err := h.limit(r, h.verifyPerEmail, email, h.verifyPerIP); err != nil {
		return err
	}

	userID := auth.FromContext(r.Context()).UserID
	u, err := h.svc.VerifyStudentCode(r.Context(), userID, email, in.Code)
	if err != nil {
		return toHTTPError(err)
	}
	return httpx.JSON(w, http.StatusOK, toUserResponse(u))
}

// Helpers

// validEmail normalises the address or returns a 422 with a field error.
func validEmail(raw string) (string, error) {
	email, ok := normaliseEmail(raw)
	if !ok {
		var v validator.Validator
		v.AddFieldError("email", "Enter a valid email address.")
		return "", httpx.Validation(v)
	}
	return email, nil
}

// limit checks the per-address limit, then the per-IP one.
func (h *Handler) limit(r *http.Request, perEmail *ratelimit.Limiter, email string, perIP *ratelimit.Limiter) error {
	if ok, retry := perEmail.Allow(email); !ok {
		return httpx.RateLimited(retry)
	}
	if ok, retry := perIP.Allow(request.ClientIP(r, h.trustedProxies)); !ok {
		return httpx.RateLimited(retry)
	}
	return nil
}

// deviceLabel names the session in a future "your devices" list.
func deviceLabel(r *http.Request) string {
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	return ua
}

// toHTTPError maps domain errors to API errors; anything else becomes a 500.
func toHTTPError(err error) error {
	switch {
	case errors.Is(err, ErrInvalidEmail):
		_, verr := validEmail("")
		return verr
	case errors.Is(err, ErrInvalidCode):
		return httpx.NewError(http.StatusUnprocessableEntity, CodeCodeInvalid,
			"That code isn't right. Check it and try again.")
	case errors.Is(err, ErrCodeExpired):
		return httpx.NewError(http.StatusUnprocessableEntity, CodeCodeExpired,
			"That code has expired or can't be used any more. Request a new one.")
	case errors.Is(err, ErrNotStudentDomain):
		return httpx.NewError(http.StatusUnprocessableEntity, CodeNotStudentEmail,
			"Use your school email address.")
	case errors.Is(err, ErrEmailTaken):
		return httpx.NewError(http.StatusConflict, CodeEmailTaken,
			"That email address is already linked to another account.")
	case errors.Is(err, ErrAlreadyStudent):
		return httpx.NewError(http.StatusConflict, CodeAlreadyStudent,
			"Your account already has a verified student email.")
	case errors.Is(err, ErrBanned):
		return httpx.NewError(http.StatusForbidden, CodeBanned,
			"This account has been suspended.")
	default:
		return err
	}
}
