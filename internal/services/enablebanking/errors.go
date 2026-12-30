package enablebanking

import (
	"errors"
	"fmt"
)

// ErrUnauthorized signale un 401/403 renvoyé par l'API Enable Banking : dans
// ce contexte (appel authentifié par JWT applicatif valide), ça signifie
// presque toujours que la session utilisateur (consentement) référencée par
// l'appel est expirée ou révoquée côté banque — le service sync s'en sert
// pour distinguer "session à ré-autoriser" (eb_connections.status="expired")
// d'une simple erreur technique.
var ErrUnauthorized = errors.New("enablebanking: session invalide ou expirée (401/403)")

// APIError enveloppe une réponse d'erreur HTTP de l'API Enable Banking. Le
// corps de réponse n'est JAMAIS conservé ni exposé (peut contenir des
// détails de session/compte) — seul le statut HTTP est porté.
type APIError struct {
	StatusCode int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("enablebanking: statut HTTP %d", e.StatusCode)
}

// Is permet errors.Is(err, ErrUnauthorized) de reconnaître un APIError 401/403.
func (e *APIError) Is(target error) bool {
	return target == ErrUnauthorized && (e.StatusCode == 401 || e.StatusCode == 403)
}

func newAPIError(status int) *APIError {
	return &APIError{StatusCode: status}
}

// ErrConsentRequired indique que la banque refuse aussi la fenêtre réduite.
var ErrConsentRequired = errors.New("nouveau consentement nécessaire : la banque refuse l'historique demandé (422)")
