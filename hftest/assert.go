package hftest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/hyperf/hf/codec/json"
	"github.com/hyperf/hf/web"
)

// AssertStatus fails the test if r did not record the expected HTTP status.
func AssertStatus(t testing.TB, r *httptest.ResponseRecorder, want int) {
	t.Helper()
	if r == nil {
		t.Fatal("hftest: missing response recorder")
	}
	if r.Code != want {
		t.Fatalf("hftest: HTTP status %d, want %d", r.Code, want)
	}
}

// AssertFieldError requires an HTTP 422 response with a matching field path
// and rule code in a 422 web.Problem. Diagnostics omit the response body.
func AssertFieldError(t testing.TB, r *httptest.ResponseRecorder, field, code string) {
	t.Helper()
	AssertStatus(t, r, http.StatusUnprocessableEntity)
	p, err := DecodeJSON[web.Problem](r)
	if err != nil {
		t.Fatal("hftest: expected a JSON validation problem")
	}
	if p.Status != http.StatusUnprocessableEntity {
		t.Fatalf("hftest: problem status %d, want 422", p.Status)
	}
	if !slices.Contains(p.Errors[field], code) {
		t.Fatalf("hftest: field %q missing rule code %q", field, code)
	}
}

// DecodeJSON decodes one document using [json.Decode] without consuming r.
func DecodeJSON[T any](r *httptest.ResponseRecorder) (T, error) {
	if r == nil || r.Body == nil {
		var zero T
		return zero, errors.New("hftest: missing response body")
	}
	return json.Decode[T](r.Body.Bytes())
}
