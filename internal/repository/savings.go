// savings.go alimente internal/services/fire.SavingsRate (fonction PURE) en
// transactions brutes déjà catégorisées — cf. commentaire de SavingsRate pour
// la sémantique exacte des exclusions (internal, virements appariés).
//
// Vérifié 2026-08-07 (correctif "rémunération gonfle le consolidé",
// categories.inter_entity) : NON CONCERNÉ — ListSavingsTransactions prend
// TOUJOURS un entityID unique en paramètre (le taux d'épargne FIRE est
// exclusivement perso, cf. internal/handlers/fire.go), jamais un scope
// consolidé multi-entités. La neutralisation inter_entity ne s'applique QUE
// quand deux entités sont mélangées dans un même total (TransactionStats,
// scope "Tous") — ce cas ne se produit jamais ici.
package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/services/fire"
)

// ListSavingsTransactions renvoie les transactions BOOKED, CATÉGORISÉES
// (category_id IS NOT NULL, via le JOIN categories), EN EUR, d'entityID
// depuis "from", réduites aux champs dont fire.SavingsRate a besoin. Les
// transactions "pending" sont exclues : le taux d'épargne porte sur des
// mouvements définitivement comptabilisés, pas sur un état provisoire qui
// peut encore changer (cf. models.Transaction.BookingDate, nullable
// seulement pour les pending — jamais pour un booked, donc booking_date est
// toujours exploitable ici pour le regroupement mensuel).
//
// G1 (correctif review V3) : SEULES les transactions EUR entrent dans le
// calcul — une transaction en devise étrangère (ex. compte Revolut en VND)
// N'EST JAMAIS additionnée telle quelle comme si son montant brut était en
// euros (bug constaté en prod : −861 120 VND ≈ −29€ réels aurait compté
// comme une dépense de 861 120€, produisant une épargne mensuelle moyenne de
// −71 760€ et une projection FIRE "jamais atteint"). Aligné sur
// internal/services/networth, qui exclut de la même façon toute devise sans
// taux de change connu — SANS tenter de conversion ici (contrairement à
// networth, qui convertit via un taux du jour) : le taux d'épargne est un
// ratio mensuel glissant, pas un total patrimonial figé à une date, et
// convertir a posteriori une devise dont le taux fluctue introduirait un
// artefact de change dans un ratio censé mesurer un comportement d'épargne,
// pas un gain/perte de change — plus simple et plus honnête de l'exclure et
// de le SIGNALER (excludedCount) que de le convertir approximativement.
//
// excludedCount renvoie le nombre de transactions BOOKED, catégorisées, de
// devise NON-EUR dans la même fenêtre — exposé par l'appelant (handler) pour
// affichage explicite ("N transaction(s) non converties exclues"), jamais un
// silence qui laisserait croire que le calcul est complet.
func (s *Store) ListSavingsTransactions(ctx context.Context, entityID uuid.UUID, from time.Time) ([]fire.SavingsTxn, int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT to_char(t.booking_date, 'YYYY-MM'), c.kind, (t.transfer_peer_id IS NOT NULL), t.amount
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		JOIN categories c ON c.id = t.category_id
		WHERE a.entity_id = $1 AND a.is_active AND t.status = 'booked' AND t.booking_date >= $2 AND t.currency = 'EUR'
		ORDER BY t.booking_date
	`, entityID, from)
	if err != nil {
		return nil, 0, fmt.Errorf("repository: liste transactions taux d'épargne: %w", err)
	}
	defer rows.Close()

	var out []fire.SavingsTxn
	for rows.Next() {
		var t fire.SavingsTxn
		if err := rows.Scan(&t.Month, &t.CategoryKind, &t.IsTransfer, &t.Amount); err != nil {
			return nil, 0, fmt.Errorf("repository: scan transaction taux d'épargne: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var excluded int64
	err = s.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		JOIN categories c ON c.id = t.category_id
		WHERE a.entity_id = $1 AND a.is_active AND t.status = 'booked' AND t.booking_date >= $2 AND t.currency != 'EUR'
	`, entityID, from).Scan(&excluded)
	if err != nil {
		return nil, 0, fmt.Errorf("repository: comptage transactions non-EUR exclues: %w", err)
	}

	return out, int(excluded), nil
}
