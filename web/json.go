package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/hyperf/hf/codec/json"
	"github.com/hyperf/hf/validation"
)

// ExceptionChain can be provided as *web.ExceptionChain in a generated
// application. The kernel snapshots it at startup. First match wins.
type ExceptionChain []ExceptionHandler

// Problem is the JSON error contract. Errors contains rule codes, never input.
type Problem struct {
	Status  int                 `json:"status"`
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors,omitempty"`
}

// JSON buffers the whole response before returning. Encoding failures propagate
// through the normal exception chain without emitting partial results.
func JSON(status int, value any) (Response, error) {
	if status < 200 || status > 599 || status == 204 || status == 205 || status == 304 {
		return Response{}, errors.New("web: status cannot carry JSON")
	}
	data, err := json.Encode(value)
	if err != nil {
		return Response{}, err
	}
	return Response{Status: status, Headers: http.Header{"Content-Type": {"application/json"}}, Body: data}, nil
}

// BindJSON uses only the request body. Query parameters cannot replace fields.
// NewServer's global size limit still applies before the endpoint limit.
func BindJSON[T any](r *http.Request, limit int64, form validation.FormRequest[T]) (T, error) {
	var zero T
	if limit <= 0 {
		return zero, errors.New("web: missing endpoint limit")
	}
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		return zero, &HTTPError{415, "expected application/json"}
	}
	if r.Body == nil {
		return zero, &HTTPError{400, "missing JSON body"}
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	if err != nil {
		if cause := r.Context().Err(); cause != nil {
			return zero, cause
		}
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return zero, &HTTPError{413, "JSON body too large"}
		}
		return zero, &HTTPError{400, "cannot read JSON body"}
	}
	value, err := json.Decode[T](body)
	if err != nil {
		return zero, &HTTPError{400, "invalid JSON body"}
	}
	if err = form.Validate(r.Context(), value); err != nil {
		return zero, err
	}
	return value, nil
}

// JSONExceptions is a terminal exception handler. Install specific mappings
// before it. Neither the raw error, URL, query, nor request body goes to logs.
func JSONExceptions(log *slog.Logger) ExceptionHandler {
	return func(r *http.Request, err error) (Response, bool) {
		var fields *validation.Errors
		var failure *HTTPError
		p := Problem{Status: 500}
		switch {
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			p.Status = 408
		case errors.Is(err, validation.ErrUnauthorized):
			p.Status = 403
		case errors.As(err, &fields) && fields != nil:
			p.Status, p.Errors = 422, fields.Fields
		case errors.As(err, &failure) && failure != nil && failure.Status >= 400 && failure.Status <= 599 && http.StatusText(failure.Status) != "":
			p.Status = failure.Status
		}
		p.Message = http.StatusText(p.Status)
		if log != nil && p.Status >= 500 {
			log.ErrorContext(r.Context(), "request failed", "route", r.Pattern, "status", p.Status)
		}
		res, _ := JSON(p.Status, p)
		applyErrorHeaders(&res, err)
		return res, true
	}
}
