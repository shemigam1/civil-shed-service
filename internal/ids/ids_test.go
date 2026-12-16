package ids

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/shemigami/civil-shed-service/internal/request"
)

func TestNewIsV7AndOrdered(t *testing.T) {
	a, b := New(), New()
	if a.Version() != 7 || b.Version() != 7 {
		t.Fatalf("want version 7, got %d and %d", a.Version(), b.Version())
	}
	if a.String() >= b.String() {
		t.Fatalf("IDs should sort by creation time: %s then %s", a, b)
	}
}

func TestCheckClient(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour

	v7At := func(ts time.Time) uuid.UUID {
		// Build a v7 UUID for a specific time by patching the 48-bit
		// millisecond timestamp of a fresh one.
		id := New()
		ms := uint64(ts.UnixMilli())
		for i := range 6 {
			id[i] = byte(ms >> (40 - 8*i))
		}
		return id
	}

	tests := []struct {
		name string
		in   uuid.UUID
		want error
	}{
		{"fresh", v7At(now), nil},
		{"held offline for a day", v7At(now.Add(-day)), nil},
		{"slightly fast phone clock", v7At(now.Add(2 * time.Minute)), nil},
		{"too far in the future", v7At(now.Add(time.Hour)), ErrFromFuture},
		{"older than max age", v7At(now.Add(-8 * day)), ErrTooOld},
		{"v4", uuid.New(), ErrNotV7},
		{"missing (zero value)", uuid.Nil, ErrNotV7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckClient(tt.in, now, 7*day)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

// Malformed IDs never reach CheckClient: declaring the field as uuid.UUID
// makes the request decoder reject them as a bad request.
func TestDecoderRejectsMalformedClientID(t *testing.T) {
	var in struct {
		ClientID uuid.UUID `json:"client_id"`
	}

	decode := func(body string) error {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		return request.DecodeJSONObject(httptest.NewRecorder(), r, &in)
	}

	var badReq *request.BadRequestError
	if err := decode(`{"client_id":"not-a-uuid"}`); !errors.As(err, &badReq) {
		t.Fatalf("malformed id: want BadRequestError, got %v", err)
	}

	want := New()
	if err := decode(`{"client_id":"` + want.String() + `"}`); err != nil {
		t.Fatalf("valid id: %v", err)
	}
	if in.ClientID != want {
		t.Fatalf("decoded %s, want %s", in.ClientID, want)
	}
}
