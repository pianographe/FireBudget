package sync

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

// dateLayout est le format ISO utilisé par l'API Enable Banking pour les
// champs "date" (booking_date, value_date, date_from de requête).
const dateLayout = "2006-01-02"

// signedAmount convertit le montant Enable Banking en décimal SIGNÉ (débit
// négatif), à partir de credit_debit_indicator ("DBIT"/"CRDT" — valeurs ISO
// 20022 standard, confirmées par l'OpenAPI officiel). Si l'indicateur est
// absent/inconnu, le signe déjà présent dans amount est conservé tel quel
// (comportement observé chez certains ASPSP qui renvoient déjà un montant
// signé) plutôt que de risquer un mauvais retournement de signe.
func signedAmount(amount, creditDebitIndicator string) (string, error) {
	if amount == "" {
		return "", fmt.Errorf("sync: montant vide")
	}
	neg := strings.HasPrefix(amount, "-")
	switch creditDebitIndicator {
	case "DBIT":
		if neg {
			return amount, nil
		}
		return "-" + amount, nil
	case "CRDT":
		return strings.TrimPrefix(amount, "-"), nil
	default:
		return amount, nil
	}
}

// splitByStatus sépare un lot de transactions Enable Banking en booked/pending
// (spec : "BOOK" = booked, tout le reste — dont "PDNG" — traité comme pending,
// défensif si l'ASPSP renvoie un statut non documenté).
func splitByStatus(txs []enablebanking.Transaction) (booked, pending []enablebanking.Transaction) {
	for _, tx := range txs {
		if tx.IsBooked() {
			booked = append(booked, tx)
		} else {
			pending = append(pending, tx)
		}
	}
	return booked, pending
}

// effectiveBookingDateStr résout la date ISO à retenir pour le HASH de dédup
// d'une transaction (booked ou pending) sans booking_date natif : repli sur
// value_date, à défaut chaîne vide. Amendement 2026-08-03 (bug prod PayPal —
// TOUTES ses transactions booked arrivent sans booking_date) : ce même repli
// sert aussi de date de STOCKAGE pour une booked (cf. mapTransactions), avec
// cette justification de stabilité — PayPal renvoie la même value_date pour
// une transaction donnée d'une synchronisation à l'autre, donc un hash basé
// sur cette date de repli reste identique entre deux syncs (idempotence
// ON CONFLICT préservée). Pour une PENDING en revanche, ce repli ne sert QUE
// le hash : la valeur de STOCKAGE reste NULL quand booking_date est vide
// (cf. mapTransactions, comportement inchangé par cet amendement).
func effectiveBookingDateStr(tx enablebanking.Transaction) string {
	if tx.BookingDate != "" {
		return tx.BookingDate
	}
	return tx.ValueDate // peut aussi être vide -> dernier repli, chaîne vide
}

// toDedupInput projette une transaction Enable Banking vers l'entrée pure de
// dedup.go (signedAmount déjà calculé, jamais le montant brut).
func toDedupInput(tx enablebanking.Transaction, signed string) dedupInput {
	return dedupInput{
		EntryReference: tx.EntryReference,
		BookingDate:    effectiveBookingDateStr(tx),
		Amount:         signed,
		Currency:       tx.TransactionAmount.Currency,
		Description:    tx.RemittanceText(),
	}
}

// mapTransactions convertit un lot de transactions Enable Banking (même
// statut : soit toutes booked, soit toutes pending — cf. splitByStatus) en
// lignes repository.TransactionRow prêtes à insérer, dedup_hash déjà assigné
// (spec : suffixage déterministe des doublons du même lot).
//
// booking_date vide/absent — deux cas bien distincts (bugs prod du
// 2026-08-03) :
//   - PENDING sans booking_date (BoursoBank, carte à débit différé : la date
//     de comptabilisation n'existe pas encore) : stockée avec booking_date
//     NULL en base (migration 003) — jamais une erreur qui ferait échouer
//     tout le compte, comme c'était le cas avant ce correctif ("parsing time
//     \"\" as \"2006-01-02\"").
//   - BOOKED sans booking_date (PayPal : TOUTES ses transactions booked
//     arrivent ainsi) : PAS skippée d'office — repli sur value_date comme
//     date effective (stockage ET hash, cf. effectiveBookingDateStr), avec
//     un log INFO UNE FOIS PAR COMPTE ET PAR APPEL (pas par transaction) pour
//     rester exploitable en observabilité sans noyer les logs. Skip loggé
//     (Error, par transaction) UNIQUEMENT si NI booking_date NI value_date ne
//     sont disponibles — ce cas-là reste anormal et isolé, jamais un échec du
//     compte entier.
func mapTransactions(logger *slog.Logger, accountID uuid.UUID, txs []enablebanking.Transaction) ([]repository.TransactionRow, error) {
	if len(txs) == 0 {
		return nil, nil
	}

	// Filtre les booked sans AUCUNE date exploitable (ni booking_date ni
	// value_date) AVANT le calcul des hash de dédup, pour qu'elles n'entrent
	// pas dans le suffixage des doublons du lot. Les booked qui n'ont qu'un
	// repli value_date sont conservées (usedValueDateFallback tracé pour le
	// log INFO groupé ci-dessous).
	valid := make([]enablebanking.Transaction, 0, len(txs))
	usedValueDateFallback := false
	for _, tx := range txs {
		if tx.BookingDate == "" && tx.IsBooked() {
			if tx.ValueDate == "" {
				logger.Error("sync: transaction booked sans booking_date ni value_date, ignorée (anormal côté ASPSP)",
					"account_id", accountID, "entry_reference", tx.EntryReference)
				continue
			}
			usedValueDateFallback = true
		}
		valid = append(valid, tx)
	}
	if usedValueDateFallback {
		logger.Info("sync: transactions booked sans booking_date, repli sur value_date (ex. PayPal)", "account_id", accountID)
	}
	if len(valid) == 0 {
		return nil, nil
	}

	signed := make([]string, len(valid))
	inputs := make([]dedupInput, len(valid))
	for i, tx := range valid {
		s, err := signedAmount(tx.TransactionAmount.Amount, tx.CreditDebitIndicator)
		if err != nil {
			return nil, fmt.Errorf("sync: transaction %q: %w", tx.EntryReference, err)
		}
		signed[i] = s
		inputs[i] = toDedupInput(tx, s)
	}
	hashes := assignDedupHashes(accountID.String(), inputs)

	rows := make([]repository.TransactionRow, len(valid))
	for i, tx := range valid {
		// Résolution de la date de STOCKAGE : booking_date natif si présent ;
		// sinon, repli value_date UNIQUEMENT pour une booked (garanti non vide
		// ici, filtré plus haut sinon) ; une pending sans booking_date reste
		// SANS repli — bookingDate nil -> NULL en base (colonne nullable
		// depuis la migration 003), comportement volontairement différent du
		// hash (qui, lui, utilise toujours le repli, cf. toDedupInput).
		dateStr := tx.BookingDate
		if dateStr == "" && tx.IsBooked() {
			dateStr = tx.ValueDate
		}
		var bookingDate *time.Time
		if dateStr != "" {
			bd, err := time.Parse(dateLayout, dateStr)
			if err != nil {
				return nil, fmt.Errorf("sync: booking_date invalide %q: %w", dateStr, err)
			}
			bookingDate = &bd
		}

		var valueDate *time.Time
		if tx.ValueDate != "" {
			vd, err := time.Parse(dateLayout, tx.ValueDate)
			if err != nil {
				return nil, fmt.Errorf("sync: value_date invalide %q: %w", tx.ValueDate, err)
			}
			valueDate = &vd
		}
		raw, err := json.Marshal(tx)
		if err != nil {
			return nil, fmt.Errorf("sync: encodage raw transaction: %w", err)
		}

		rows[i] = repository.TransactionRow{
			AccountID:        accountID,
			BookingDate:      bookingDate,
			ValueDate:        valueDate,
			Amount:           signed[i],
			Currency:         tx.TransactionAmount.Currency,
			Counterparty:     tx.CounterpartyName(),
			Description:      tx.RemittanceText(),
			EBEntryReference: tx.EntryReference,
			DedupHash:        hashes[i],
			Raw:              raw,
		}
	}
	return rows, nil
}

// pickClosingBalance choisit le solde à retenir comme photo quotidienne du
// compte parmi les balance_type renvoyés (l'API peut en renvoyer plusieurs :
// solde comptable, solde disponible, prévisionnel...). Priorité au solde
// comptable de clôture ("CLBD", code ISO 20022 BalanceType13Code), puis au
// premier élément renvoyé à défaut — DÉCISION NON SPÉCIFIÉE dans le jalon V1,
// choix par défaut documenté ici pour review (cf. rapport de livraison).
func pickClosingBalance(balances []enablebanking.Balance) *enablebanking.Balance {
	if len(balances) == 0 {
		return nil
	}
	for i := range balances {
		if balances[i].BalanceType == "CLBD" {
			return &balances[i]
		}
	}
	return &balances[0]
}
