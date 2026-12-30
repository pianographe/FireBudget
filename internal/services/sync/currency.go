package sync

import (
	"strings"

	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

// isRealCurrency écarte les placeholders renvoyés par certains ASPSP pour le
// champ devise d'un cash account (bug prod 2026-08-03, BoursoBank : les 3
// comptes sont arrivés avec currency="XXX" — code générique ISO 4217 "devise
// inconnue", pas une vraie devise) — jamais vide ni "XXX".
func isRealCurrency(currency string) bool {
	c := strings.TrimSpace(currency)
	return c != "" && c != "XXX"
}

// deduceAccountCurrency choisit une devise concrète pour remplacer un
// placeholder de compte ("" ou "XXX") : priorité au premier solde connu
// (GetBalances, appelé avant les transactions dans syncAccount), repli sur la
// première transaction du lot si aucun solde n'a de devise exploitable.
// Chaîne vide si aucune source ne fournit de devise réelle (rien à mettre à
// jour, l'appelant garde le placeholder tel quel plutôt que d'écrire du vide).
func deduceAccountCurrency(balances []enablebanking.Balance, txs []enablebanking.Transaction) string {
	for _, b := range balances {
		if isRealCurrency(b.BalanceAmount.Currency) {
			return b.BalanceAmount.Currency
		}
	}
	for _, tx := range txs {
		if isRealCurrency(tx.TransactionAmount.Currency) {
			return tx.TransactionAmount.Currency
		}
	}
	return ""
}
