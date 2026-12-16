package mail

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

func fakeResend(t *testing.T, status int, respBody string, got *http.Request, gotBody *resendEmail) *Resend {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = *r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, gotBody)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(srv.Close)

	m := NewResend("re_test_key", "Civil Shed <codes@example.com>")
	m.baseURL = srv.URL
	return m
}

func TestResendSendsTheRightRequest(t *testing.T) {
	var req http.Request
	var body resendEmail
	m := fakeResend(t, 200, `{"id":"abc"}`, &req, &body)

	err := m.Send(context.Background(), Message{
		To: "ada@example.com", Subject: "123456 is your code", Text: "Use 123456", IdempotencyKey: "river-job-7",
	})
	if err != nil {
		t.Fatal(err)
	}

	if req.Method != "POST" || req.URL.Path != "/emails" {
		t.Fatalf("%s %s", req.Method, req.URL.Path)
	}
	if req.Header.Get("Authorization") != "Bearer re_test_key" {
		t.Fatalf("Authorization = %q", req.Header.Get("Authorization"))
	}
	if req.Header.Get("Idempotency-Key") != "river-job-7" {
		t.Fatalf("Idempotency-Key = %q", req.Header.Get("Idempotency-Key"))
	}
	want := resendEmail{From: "Civil Shed <codes@example.com>", To: []string{"ada@example.com"}, Subject: "123456 is your code", Text: "Use 123456"}
	if body.From != want.From || len(body.To) != 1 || body.To[0] != want.To[0] || body.Subject != want.Subject || body.Text != want.Text {
		t.Fatalf("body = %+v", body)
	}
}

func TestResendErrors(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		permanent bool
	}{
		{422, `{"name":"validation_error","message":"Invalid to field"}`, true},
		{403, `{"name":"validation_error","message":"You can only send testing emails to your own email address"}`, true},
		{401, `{"name":"missing_api_key","message":"Missing API key"}`, true},
		{429, `{"name":"rate_limit_exceeded","message":"Too many requests"}`, false},
		{500, `oops`, false},
	}
	for _, tc := range cases {
		var req http.Request
		var body resendEmail
		m := fakeResend(t, tc.status, tc.body, &req, &body)

		err := m.Send(context.Background(), Message{To: "a@b.com"})
		var se *SendError
		if !errors.As(err, &se) {
			t.Fatalf("%d: want *SendError, got %v", tc.status, err)
		}
		if se.Status != tc.status || se.Permanent() != tc.permanent || se.Message == "" {
			t.Errorf("%d: got %+v (permanent %v)", tc.status, se, se.Permanent())
		}
	}
}

type fakeMailer struct {
	err error
	got Message
}

func (f *fakeMailer) Send(_ context.Context, msg Message) error {
	f.got = msg
	return f.err
}

func TestSendWorker(t *testing.T) {
	job := &river.Job[SendArgs]{JobRow: &rivertype.JobRow{ID: 42}, Args: SendArgs{Message: Message{To: "a@b.com"}}}

	t.Run("success sets a stable idempotency key", func(t *testing.T) {
		m := &fakeMailer{}
		if err := (&SendWorker{Mailer: m}).Work(context.Background(), job); err != nil {
			t.Fatal(err)
		}
		if m.got.IdempotencyKey != "river-job-42" {
			t.Fatalf("key = %q", m.got.IdempotencyKey)
		}
	})

	t.Run("permanent failure cancels the job", func(t *testing.T) {
		m := &fakeMailer{err: &SendError{Status: 422, Message: "bad address"}}
		err := (&SendWorker{Mailer: m}).Work(context.Background(), job)
		var cancel *river.JobCancelError
		if !errors.As(err, &cancel) {
			t.Fatalf("want JobCancel, got %v", err)
		}
	})

	t.Run("temporary failure is retried", func(t *testing.T) {
		m := &fakeMailer{err: &SendError{Status: 503, Message: "down"}}
		err := (&SendWorker{Mailer: m}).Work(context.Background(), job)
		var cancel *river.JobCancelError
		if err == nil || errors.As(err, &cancel) {
			t.Fatalf("want a plain (retryable) error, got %v", err)
		}
	})
}
