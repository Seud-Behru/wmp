package helpers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// ProblemDetail implements the SRS 8.1 error envelope: {"code","status","title"}.
type ProblemDetail struct {
	Code        string            `json:"code"`
	Status      int               `json:"status"`
	Title       string            `json:"title"`
	FieldErrors map[string]string `json:"fieldErrors,omitempty"`
}

// WriteProblemWithFields writes an SRS problem response with field-level validation details.
func WriteProblemWithFields(w http.ResponseWriter, status int, code, title string, fields map[string]string) {
	_ = WriteJSON(w, status, ProblemDetail{
		Code:        code,
		Status:      status,
		Title:       title,
		FieldErrors: fields,
	})
}

// WriteJSON sets Content-Type before WriteHeader so error status codes still carry JSON headers.
func WriteJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return nil
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return fmt.Errorf("encode json response: %w", err)
	}
	return nil
}

// WriteProblem writes an SRS 8.1 problem response.
func WriteProblem(w http.ResponseWriter, status int, code, title string) {
	_ = WriteJSON(w, status, ProblemDetail{
		Code:   code,
		Status: status,
		Title:  title,
	})
}

// DecodeJSON enforces a 1 MiB body limit and rejects unknown fields or trailing JSON values.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	const maxBodyBytes = 1 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var syntaxErr *json.SyntaxError
		var unmarshalErr *json.UnmarshalTypeError
		var maxBytesErr *http.MaxBytesError

		switch {
		case errors.As(err, &syntaxErr):
			return fmt.Errorf("malformed JSON at offset %d", syntaxErr.Offset)
		case errors.Is(err, io.EOF):
			return fmt.Errorf("request body must not be empty")
		case errors.As(err, &unmarshalErr):
			return fmt.Errorf("invalid type for field %q", unmarshalErr.Field)
		case errors.As(err, &maxBytesErr):
			return fmt.Errorf("request body exceeds %d bytes", maxBytesErr.Limit)
		default:
			if strings.HasPrefix(err.Error(), "json: unknown field ") {
				return err
			}
			return fmt.Errorf("invalid JSON request body")
		}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("request body must contain a single JSON object")
	}
	return nil
}

// IsValidUUID checks standard 8-4-4-4-12 UUID formatting before issuing PostgreSQL uuid casts.
func IsValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ClientIP returns a normalized client IP string suitable for PostgreSQL inet columns.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
			return ip.String()
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		if ip := net.ParseIP(xrip); ip != nil {
			return ip.String()
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip.String()
		}
	}
	if ip := net.ParseIP(strings.TrimSpace(r.RemoteAddr)); ip != nil {
		return ip.String()
	}
	return ""
}
