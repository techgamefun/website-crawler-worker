package api

import (
	"encoding/json"
	"errors"
	"net/http"
)

type apiError struct {
	Detail string `json:"detail"`
	Code   string `json:"code,omitempty"`
}

type statusError interface {
	error
	HTTPStatus() int
}

type codedError interface {
	FailureCode() string
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	detail := "The crawler encountered an internal error."
	code := ""
	var classified statusError
	if errors.As(err, &classified) {
		status = classified.HTTPStatus()
		detail = err.Error()
	}
	var coded codedError
	if errors.As(err, &coded) {
		code = coded.FailureCode()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiError{Detail: detail, Code: code})
}

func writeJSON(w http.ResponseWriter, status int, value any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(value)
}
