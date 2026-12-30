// Package apperror fournit un type d'erreur applicative uniforme (pattern
// LuVu, cf. conventions API §1.4) : chaque erreur porte un Kind
// (mappé vers un statut HTTP), un code machine-readable SCREAMING_SNAKE_CASE
// et un message destiné au client. L'erreur enveloppée (Err) n'est JAMAIS
// exposée au client — seulement journalisée côté serveur.
package apperror

import (
	"encoding/json"
	"errors"
	"net/http"
)

// Kind catégorise une erreur applicative et détermine son statut HTTP.
type Kind int

const (
	KindNotFound     Kind = iota // 404
	KindUnauthorized             // 401
	KindForbidden                // 403
	KindBadRequest               // 400
	KindConflict                 // 409
	KindRateLimited              // 429
	KindInternal                 // 500
)

// AppError est l'erreur applicative standard de fire.
type AppError struct {
	Kind    Kind
	Message string // Message destiné au client (pas de détail interne)
	Code    string // Code machine-readable, SCREAMING_SNAKE_CASE
	Err     error  // Erreur enveloppée, jamais exposée au client
}

func (e *AppError) Error() string { return e.Message }
func (e *AppError) Unwrap() error { return e.Err }

// HTTPStatus mappe le Kind vers le statut HTTP correspondant.
func (e *AppError) HTTPStatus() int {
	switch e.Kind {
	case KindNotFound:
		return http.StatusNotFound
	case KindUnauthorized:
		return http.StatusUnauthorized
	case KindForbidden:
		return http.StatusForbidden
	case KindBadRequest:
		return http.StatusBadRequest
	case KindConflict:
		return http.StatusConflict
	case KindRateLimited:
		return http.StatusTooManyRequests
	case KindInternal:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}

// New construit une AppError.
func New(kind Kind, code, message string, err error) *AppError {
	return &AppError{Kind: kind, Code: code, Message: message, Err: err}
}

// envelope est le format d'erreur JSON standard (conventions API §2.3).
type envelope struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	RequestID string `json:"request_id,omitempty"`
}

// Write sérialise err au format enveloppe standard sur w, avec le statut HTTP
// dérivé du Kind (500/INTERNAL_ERROR si err n'est pas une *AppError — jamais
// de fuite de détail interne dans ce cas). requestID peut être vide.
func Write(w http.ResponseWriter, err error, requestID string) {
	var appErr *AppError
	if !errors.As(err, &appErr) {
		appErr = &AppError{Kind: KindInternal, Code: "INTERNAL_ERROR", Message: "internal error", Err: err}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(appErr.HTTPStatus())
	_ = json.NewEncoder(w).Encode(envelope{
		Error:     appErr.Message,
		Code:      appErr.Code,
		RequestID: requestID,
	})
}
