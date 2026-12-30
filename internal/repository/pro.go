// pro.go porte l'agrégat consommé par GET /api/v1/pro/summary (jalon V3) :
// somme signée des transactions catégorisées d'une entité sur une catégorie
// et une période données (CA encaissé, frais professionnels, rémunérations
// versées — cf. internal/handlers/pro.go pour l'interprétation de chaque
// slug).
//
// Vérifié 2026-08-07 (correctif "rémunération gonfle le consolidé",
// categories.inter_entity) : NON CONCERNÉ — SumAmountByCategorySlug prend
// TOUJOURS un entityID unique (jamais un scope consolidé multi-entités,
// /pro est l'écran SASU). La rémunération y compte normalement comme une
// dépense SASU, exactement le comportement attendu (cf. TransactionStats :
// "avec un filtre entity posé, ces catégories comptent normalement").
package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// SumAmountByCategorySlug renvoie la somme SIGNÉE (décimal, jamais un float)
// des transactions BOOKED de comptes appartenant à entityID, catégorisées
// sous le slug categorySlug, avec booking_date dans [from, to] — "0" si
// aucune ligne (COALESCE, jamais NULL décodé comme une erreur côté appelant).
//
// M1 (correctif review V3) : status='booked' — aligné sur
// internal/repository/savings.go. Sans ce filtre, une transaction SASU
// encore "pending" pouvait être comptée ICI, puis RECOMPTÉE une seconde fois
// une fois "booked" (le pending initial n'est jamais supprimé rétroactivement
// des sommes déjà calculées les mois précédents) — double comptage du CA, des
// frais ou de la rémunération.
//
// t.currency = 'EUR' (correctif défensif 2026-08-07, cause 1) : même
// alignement que ListSavingsTransactions/TransactionStats — le compte pro
// (Swan) n'opère qu'en EUR en pratique, donc ce filtre est aujourd'hui inerte,
// mais l'omettre laisserait la même classe de bug guetter ce total (un
// virement en devise étrangère additionné tel quel comme si son montant brut
// était en euros) si un jour un compte SASU non-EUR existait.
func (s *Store) SumAmountByCategorySlug(ctx context.Context, entityID uuid.UUID, categorySlug string, from, to time.Time) (string, error) {
	var sum string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(t.amount), 0)
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		JOIN categories c ON c.id = t.category_id
		WHERE a.entity_id = $1 AND a.is_active AND c.slug = $2 AND (c.slug <> 'ca' OR c.kind='income') AND t.status = 'booked' AND t.currency = 'EUR' AND t.booking_date BETWEEN $3 AND $4
	`, entityID, categorySlug, from, to).Scan(&sum)
	if err != nil {
		return "", fmt.Errorf("repository: somme transactions catégorie %q: %w", categorySlug, err)
	}
	return sum, nil
}

type MonthAmount struct {
	Month  string `json:"month"`
	Amount string `json:"amount"`
}

func (s *Store) SumAmountByCategorySlugMonthly(ctx context.Context, entityID uuid.UUID, slug string, from, to time.Time) ([]MonthAmount, error) {
	rows, err := s.pool.Query(ctx, `SELECT to_char(t.booking_date,'YYYY-MM'),SUM(t.amount)
 FROM transactions t JOIN accounts a ON a.id=t.account_id JOIN categories c ON c.id=t.category_id
 WHERE a.entity_id=$1 AND a.is_active AND c.slug=$2 AND (c.slug<>'ca' OR c.kind='income')
 AND t.status='booked' AND t.currency='EUR' AND t.booking_date BETWEEN $3 AND $4
 GROUP BY 1 ORDER BY 1`, entityID, slug, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MonthAmount{}
	for rows.Next() {
		var m MonthAmount
		if err := rows.Scan(&m.Month, &m.Amount); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
