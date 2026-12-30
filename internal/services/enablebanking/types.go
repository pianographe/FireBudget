package enablebanking

// Structures alignées sur l'OpenAPI officiel Enable Banking, vérifié par
// WebFetch le 2026-08-03 (https://enablebanking.com/docs/api/reference/ et
// enablebanking-api.yaml) — voir le rapport de livraison pour les écarts
// constatés avec la spec initiale (notamment : balances imbriquées sous
// "balance_amount", pas des champs amount/currency au premier niveau).

// Application est la réponse de GET /application (sert de test de credentials
// — un JWT valide + credentials.kid correct suffisent à obtenir un 200).
type Application struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Kid          string   `json:"kid"`
	Environment  string   `json:"environment"` // "SANDBOX" | "PRODUCTION"
	RedirectURLs []string `json:"redirect_urls"`
	Active       bool     `json:"active"`
	Countries    []string `json:"countries"`
	Services     []string `json:"services"`
}

// ASPSP identifie une banque ("Account Servicing Payment Service Provider").
//
// MaximumConsentValiditySeconds vérifié par WebFetch le 2026-08-03 sur
// https://enablebanking.com/docs/api/reference/ : champ
// "maximum_consent_validity" (entier, EN SECONDES) sur l'objet ASPSPData
// renvoyé par GET /aspsps — "Maximum consent validity which bank supports in
// seconds". Cité aussi côté schéma Access : "The provided value cannot
// exceed the date and time, calculated as 'now' + maximum_consent_validity
// (provided in seconds for each ASPSP in response to the GET /aspsps
// request)." Absent/zéro chez certains ASPSP (pas de plafond documenté) —
// jamais traiter 0 comme "valide 0 seconde", cf. resolveConsentValidity côté
// internal/handlers/banking.go.
// PSUTypes vérifié par WebFetch le 2026-08-03 sur
// https://enablebanking.com/docs/api/reference/ : champ "psu_types" (tableau
// de PSUType, "personal"|"business"), directement sur ASPSPData, marqué
// requis dans le schéma — "List of PSU types supported by ASPSP". Une banque
// business-only (ex. Swan) renvoie `["business"]` : PSUType fixe à
// "personal" dans StartAuthRequest échoue alors en 422 côté EB — cf.
// resolvePSUType, internal/handlers/banking.go.
type ASPSP struct {
	Name                          string   `json:"name"`
	Country                       string   `json:"country"`
	Logo                          string   `json:"logo,omitempty"`
	MaximumConsentValiditySeconds int64    `json:"maximum_consent_validity,omitempty"`
	PSUTypes                      []string `json:"psu_types,omitempty"`
}

type aspspsResponse struct {
	ASPSPs []ASPSP `json:"aspsps"`
}

// AccountIdentification identifie un compte par IBAN, ou par un identifiant
// générique alternatif (comptes hors zone SEPA — non exploité par fire V1,
// BoursoBank et les banques FR ciblées exposent toujours un IBAN).
type AccountIdentification struct {
	IBAN  string                 `json:"iban,omitempty"`
	Other *GenericIdentification `json:"other,omitempty"`
}

// GenericIdentification est l'identifiant alternatif à l'IBAN (non utilisé en
// V1, présent pour fidélité au schéma officiel).
type GenericIdentification struct {
	Identification string `json:"identification"`
	SchemeName     string `json:"scheme_name,omitempty"`
	Issuer         string `json:"issuer,omitempty"`
}

// Access décrit la portée d'un consentement (accordée à POST /auth, relue
// telle qu'accordée par la banque dans les réponses de session).
type Access struct {
	ValidUntil   string                  `json:"valid_until"`
	Accounts     []AccountIdentification `json:"accounts,omitempty"`
	Balances     bool                    `json:"balances"`
	Transactions bool                    `json:"transactions"`
}

// StartAuthRequest est le corps de POST /auth.
type StartAuthRequest struct {
	ASPSP       ASPSP  `json:"aspsp"`
	State       string `json:"state"`
	RedirectURL string `json:"redirect_url"`
	Access      Access `json:"access"`
	// PSUType est requis par l'API (enum "personal"|"business") — absent de la
	// spec de jalon initiale, confirmé obligatoire par l'OpenAPI officiel.
	// Résolu par resolvePSUType (internal/handlers/banking.go) à partir des
	// psu_types supportés par l'ASPSP : une banque business-only (Swan) DOIT
	// recevoir "business" sous peine de 422 — correctif du 2026-08-03.
	PSUType string `json:"psu_type"`
}

// StartAuthResponse est la réponse de POST /auth.
type StartAuthResponse struct {
	URL             string `json:"url"`
	AuthorizationID string `json:"authorization_id"`
	PsuIDHash       string `json:"psu_id_hash"`
}

// AccountResource est un compte tel que renvoyé par POST /sessions (données
// complètes, y compris l'IBAN) — c'est la seule source utilisée par le
// callback pour upserter les comptes (cf. rapport : pas besoin d'un second
// appel GET /sessions/{id}, dont les "accounts" ne sont que des UUID).
type AccountResource struct {
	AccountID          AccountIdentification `json:"account_id"`
	Name               string                `json:"name"`
	Details            string                `json:"details,omitempty"`
	Usage              string                `json:"usage,omitempty"`
	CashAccountType    string                `json:"cash_account_type,omitempty"`
	Product            string                `json:"product,omitempty"`
	Currency           string                `json:"currency"`
	UID                string                `json:"uid"` // identifiant à utiliser pour /accounts/{uid}/...
	IdentificationHash string                `json:"identification_hash,omitempty"`
}

// CreateSessionRequest est le corps de POST /sessions.
type CreateSessionRequest struct {
	Code string `json:"code"`
}

// Session est la réponse de POST /sessions.
type Session struct {
	SessionID string            `json:"session_id"`
	Accounts  []AccountResource `json:"accounts"`
	ASPSP     ASPSP             `json:"aspsp"`
	PSUType   string            `json:"psu_type"`
	Access    Access            `json:"access"`
}

// AccountData apparaît dans GET /sessions/{id} ("accounts_data") : identité
// réduite (pas d'IBAN) — non utilisée par le flow V1 (cf. AccountResource).
type AccountData struct {
	UID                string `json:"uid"`
	IdentificationHash string `json:"identification_hash"`
}

// SessionDetail est la réponse de GET /sessions/{id}.
type SessionDetail struct {
	Access       Access        `json:"access"`
	Accounts     []string      `json:"accounts"` // UUIDs, pas de détail (IBAN etc.)
	AccountsData []AccountData `json:"accounts_data"`
	ASPSP        ASPSP         `json:"aspsp"`
	Authorized   string        `json:"authorized"`
	Created      string        `json:"created"`
	PSUType      string        `json:"psu_type"`
	Status       string        `json:"status"`
}

type deleteSessionResponse struct {
	Message string `json:"message"`
}

// AmountType est un montant EB : chaîne décimale + devise ISO 4217, jamais un
// float (précision monétaire) — cf. NUMERIC(14,2) côté PostgreSQL.
type AmountType struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// Balance est un élément de GET /accounts/{id}/balances. La spec de jalon
// initiale décrivait des champs "amount/currency/balance_type" au premier
// niveau : l'API réelle imbrique amount/currency sous "balance_amount" (écart
// documenté dans le rapport de livraison).
type Balance struct {
	Name               string     `json:"name"`
	BalanceAmount      AmountType `json:"balance_amount"`
	BalanceType        string     `json:"balance_type"`
	LastChangeDateTime string     `json:"last_change_date_time,omitempty"`
	ReferenceDate      string     `json:"reference_date,omitempty"`
}

type balancesResponse struct {
	Balances []Balance `json:"balances"`
}

// Party est le nom d'une contrepartie (créditeur ou débiteur) sur une transaction.
type Party struct {
	Name string `json:"name"`
}

// Transaction est un élément de GET /accounts/{id}/transactions.
type Transaction struct {
	EntryReference          string      `json:"entry_reference,omitempty"`
	BookingDate             string      `json:"booking_date"`
	ValueDate               string      `json:"value_date,omitempty"`
	TransactionDate         string      `json:"transaction_date,omitempty"`
	TransactionAmount       AmountType  `json:"transaction_amount"`
	Creditor                *Party      `json:"creditor,omitempty"`
	Debtor                  *Party      `json:"debtor,omitempty"`
	RemittanceInformation   []string    `json:"remittance_information,omitempty"`
	Status                  string      `json:"status"`                 // "BOOK" | "PDNG" (booked/pending)
	CreditDebitIndicator    string      `json:"credit_debit_indicator"` // "CRDT" | "DBIT"
	BalanceAfterTransaction *AmountType `json:"balance_after_transaction,omitempty"`
	MerchantCategoryCode    string      `json:"merchant_category_code,omitempty"`
}

// TransactionsPage est une page de GET /accounts/{id}/transactions.
type TransactionsPage struct {
	Transactions    []Transaction `json:"transactions"`
	ContinuationKey string        `json:"continuation_key,omitempty"`
}

// CounterpartyName renvoie le nom de la contrepartie pertinente selon le sens
// du mouvement : le créditeur pour un débit (à qui on a payé), le débiteur
// pour un crédit (de qui on a reçu) — l'autre partie est toujours soi-même.
func (t Transaction) CounterpartyName() string {
	if t.IsDebit() {
		if t.Creditor != nil {
			return t.Creditor.Name
		}
		return ""
	}
	if t.Debtor != nil {
		return t.Debtor.Name
	}
	return ""
}

// IsDebit indique si la transaction est un débit (CreditDebitIndicator == "DBIT").
func (t Transaction) IsDebit() bool {
	return t.CreditDebitIndicator == "DBIT"
}

// IsBooked indique si la transaction est confirmée (par opposition à "pending").
func (t Transaction) IsBooked() bool {
	return t.Status == "BOOK"
}

// RemittanceText concatène remittance_information (souvent un tableau de
// lignes) en une seule chaîne, séparée par des espaces, pour la colonne
// transactions.description.
func (t Transaction) RemittanceText() string {
	out := ""
	for i, line := range t.RemittanceInformation {
		if i > 0 {
			out += " "
		}
		out += line
	}
	return out
}
