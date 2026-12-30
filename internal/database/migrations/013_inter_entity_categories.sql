-- fire — correctif "rémunération gonfle le consolidé" (rectificatif
-- utilisateur, 2026-08-07). La rémunération SASU→l’utilisateur est une sortie
-- pour la société (catégorie "remuneration", kind=expense, côté SASU) ET
-- une recette pour le perso (jusqu'ici catégorisée "salaire", kind=income,
-- côté perso) — CORRECT par entité, mais la vue CONSOLIDÉE ("Tous", aucun
-- filtre entity) gonfle à la fois les dépenses ET les revenus d'un flux qui
-- n'est qu'un déplacement interne au foyer économique, jamais un
-- enrichissement net à l'échelle du foyer.
--
-- categories.inter_entity marque les catégories dont les DEUX jambes (une
-- dépense d'un côté, un revenu de l'autre) représentent le MÊME mouvement vu
-- depuis deux entités différentes — TransactionStats (internal/repository/
-- transactions.go) retire ces catégories de l'agrégat monétaire consolidé
-- (scope "Tous" seulement) ; avec un filtre entity posé (perso ou sasu),
-- elles comptent normalement.
ALTER TABLE categories ADD COLUMN IF NOT EXISTS inter_entity BOOLEAN NOT NULL DEFAULT FALSE;

-- "remuneration" (SASU, kind=expense, seed 007) est la jambe DÉPENSE du flux.
UPDATE categories SET inter_entity = TRUE WHERE slug = 'remuneration';

-- "remuneration-recue" (perso, kind=income) est la nouvelle jambe REVENU
-- dédiée — jusqu'ici la rémunération du dirigeant arrivait côté perso sous
-- "salaire", indistincte d'un vrai salaire d'employeur tiers. Après cette
-- migration, l’utilisateur retargette la règle "SOCIETE→perso" de "salaire"
-- vers "remuneration-recue" via l'API (category-rules existant) puis rejoue
-- (POST /admin/rules/replay) — "salaire" reste disponible pour un vrai
-- salaire, jamais confondu avec la rémunération de sa propre société.
INSERT INTO categories (slug, name, kind, inter_entity) VALUES
    ('remuneration-recue', 'Rémunération reçue', 'income', TRUE)
ON CONFLICT (slug) DO NOTHING;
