package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// writeJSON sends v as a JSON response with the given status. v is encoded
// before anything is written, so an encoding failure still yields a clean
// 500.
func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		s.log.Error("encode response", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "the response could not be encoded")
		return
	}
	writeBody(w, status, body)
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeError sends the API's error shape: {"error": {"code", "message"}}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	body, _ := json.Marshal(struct {
		Error apiError `json:"error"`
	}{apiError{Code: code, Message: message}})
	writeBody(w, status, body)
}

func writeBody(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(append(body, '\n'))
}

// internalError logs err and answers a generic 500.
func (s *Server) internalError(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal server error")
}

var errTrailingData = errors.New("trailing data")

// decodeBody decodes a JSON request body of at most limit bytes into v. It
// rejects unknown fields and anything after the first JSON value. On failure
// it writes the error response and returns false.
func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, tokErr := dec.Token(); tokErr != io.EOF {
			err = errTrailingData
			var tooBig *http.MaxBytesError
			if errors.As(tokErr, &tooBig) {
				err = tokErr
			}
		}
	}
	if err == nil {
		return true
	}

	var tooBig *http.MaxBytesError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	code, msg := "invalid_request", ""
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large",
			"the request body is larger than "+formatSize(tooBig.Limit))
		return false
	case errors.Is(err, io.EOF):
		code, msg = "invalid_json", "the request body is empty"
	case errors.As(err, &syntax), errors.Is(err, io.ErrUnexpectedEOF):
		code, msg = "invalid_json", "the request body is not valid JSON"
	case errors.Is(err, errTrailingData):
		code, msg = "invalid_json", "the request body must hold a single JSON object"
	case errors.As(err, &typeErr) && typeErr.Field == "":
		msg = "the request body must be a JSON object"
	case errors.As(err, &typeErr):
		msg = fmt.Sprintf("field %q must not be a JSON %s", typeErr.Field, typeErr.Value)
	default:
		// For example `json: unknown field "titel"`.
		msg = strings.TrimPrefix(err.Error(), "json: ")
	}
	writeError(w, http.StatusBadRequest, code, msg)
	return false
}

func formatSize(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	if n >= 1<<10 && n%(1<<10) == 0 {
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
