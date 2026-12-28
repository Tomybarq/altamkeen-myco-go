// Package httpx contains HTTP response conventions shared by every handler:
// the JSON envelope {data, meta, errors}, context keys, request decoding and
// the generic controller action adapter.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/altamkeen/myco/internal/framework/apperr"
)

type ctxKey int

const requestIDKey ctxKey = iota

// WithRequestID stores the request ID in ctx.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID returns the request ID from ctx, or "" if absent.
func RequestID(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

// Envelope is the single response shape for every /api/v1 endpoint.
type Envelope struct {
	Data   any       `json:"data"`
	Meta   *Meta     `json:"meta,omitempty"`
	Errors *ErrorBag `json:"errors,omitempty"`
}

type Meta struct {
	RequestID  string      `json:"request_id,omitempty"`
	Pagination *Pagination `json:"pagination,omitempty"`
}

type Pagination struct {
	Page     int   `json:"page"`
	PerPage  int   `json:"per_page"`
	Total    int64 `json:"total"`
	LastPage int   `json:"last_page"`
}

// ErrorBag is the machine-readable error payload. For validation failures
// Fields holds the per-field error bag; otherwise Code/Message describe it.
type ErrorBag struct {
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Fields  map[string][]string `json:"fields,omitempty"`
}

// Write serialises env with the given status code.
func Write(w http.ResponseWriter, r *http.Request, status int, env Envelope) {
	if env.Meta == nil {
		env.Meta = &Meta{}
	}
	if env.Meta.RequestID == "" {
		env.Meta.RequestID = RequestID(r.Context())
	}
	if env.Meta.RequestID == "" && env.Meta.Pagination == nil {
		env.Meta = nil
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(env)
}

// OK writes 200 with data.
func OK(w http.ResponseWriter, r *http.Request, data any) {
	Write(w, r, http.StatusOK, Envelope{Data: data})
}

// OKPaged writes 200 with data and pagination metadata.
func OKPaged(w http.ResponseWriter, r *http.Request, data any, pg Pagination) {
	Write(w, r, http.StatusOK, Envelope{Data: data, Meta: &Meta{Pagination: &pg}})
}

// Created writes 201 with data.
func Created(w http.ResponseWriter, r *http.Request, data any) {
	Write(w, r, http.StatusCreated, Envelope{Data: data})
}

// NoContent writes 204 with no body.
func NoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

// Error writes the typed error envelope. Unknown errors become a generic 500
// without leaking internal details.
func Error(w http.ResponseWriter, r *http.Request, err error) {
	e, ok := apperr.As(err)
	if !ok {
		e = apperr.Internal(err)
	}
	bag := &ErrorBag{Code: string(e.Kind), Message: e.Message}
	if e.Kind == apperr.KindValidation {
		bag.Fields = e.Fields
	}
	if e.Kind == apperr.KindInternal {
		bag.Message = "An unexpected error occurred."
	}
	Write(w, r, apperr.Status(e), Envelope{Data: nil, Errors: bag})
}

// MaxBodyBytes caps JSON request bodies.
const MaxBodyBytes = 1 << 20

// errorWriter is the transport used by Action for handler errors. It defaults
// to the JSON envelope; bootstrap swaps in a content-negotiating writer (JSON
// for API/Accept-JSON, HTML for browsers) via SetErrorWriter.
var errorWriter = Error

// SetErrorWriter replaces the error transport used by Action. Passing nil
// restores the default JSON envelope writer.
func SetErrorWriter(fn func(http.ResponseWriter, *http.Request, error)) {
	if fn == nil {
		errorWriter = Error
		return
	}
	errorWriter = fn
}

// DecodeJSON decodes a JSON request body into dst. Malformed JSON yields a
// validation error on the "body" field.
func DecodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return apperr.Validation(map[string][]string{"body": {"A request body is required."}})
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, MaxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return apperr.Validation(map[string][]string{"body": {"Request body is too large."}})
		}
		return apperr.Validation(map[string][]string{"body": {"Malformed JSON body."}})
	}
	return nil
}
