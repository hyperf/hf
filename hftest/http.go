package hftest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"github.com/hyperf/hf/codec/json"
)

// Do serves a single incoming request, such as one from httptest.NewRequest,
// and closes its original body. Use a new request for each call.
func (c *Client) Do(r *http.Request) *httptest.ResponseRecorder {
	if r.Body != nil {
		defer r.Body.Close()
	}
	rec := httptest.NewRecorder()
	c.app.HTTP.ServeHTTP(rec, r)
	return rec
}

// JSON sends an application/json request to a local /path or /path?query.
// A nil body encodes as null. Only encoding and request construction return
// errors. HTTP errors remain ordinary recorded responses.
func (c *Client) JSON(ctx context.Context, method, target string, body any) (*httptest.ResponseRecorder, error) {
	if ctx == nil || method == "" || !strings.HasPrefix(target, "/") ||
		strings.HasPrefix(target, "//") || strings.ContainsAny(target, " #\\") {
		return nil, errors.New("hftest: invalid JSON request")
	}
	data, err := json.Encode(body)
	if err != nil {
		return nil, errors.New("hftest: JSON encoding failed")
	}
	// httptest.NewRequest panics on malformed inputs. Use net/http's checked
	// constructor, then supply the incoming request fields a handler sees.
	r, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("hftest: invalid JSON request")
	}
	if _, err := url.QueryUnescape(r.URL.RawQuery); err != nil {
		return nil, errors.New("hftest: invalid query escape")
	}
	r.RequestURI = target
	r.Host = "example.com"
	r.RemoteAddr = "192.0.2.1:1234"
	r.GetBody = nil
	r.Header.Set("Content-Type", "application/json")
	return c.Do(r), nil
}
