-- fire V3 — correctif : 6 catégories créées à la main via l'API pendant le
-- rodage V2 (shopping, credits, especes, allocations, frais-juridiques,
-- remuneration) existent en PRODUCTION (~26 transactions SASU + 2
-- category_rules pointent déjà sur "remuneration") mais n'ont jamais été
-- posées par une migration — le schéma versionné (002_seed_categories.sql)
-- ne les connaissait pas, contrairement à ce qu'un grep des migrations
-- laissait croire pendant le développement de ce jalon (F-remuneration,
-- signalé par l’utilisateur avant déploiement V3). Cette migration les seed de
-- façon idempotente (ON CONFLICT DO NOTHING, comme 002) pour qu'une base
-- FRAÎCHE (ephemeral test Postgres, redéploiement propre) redevienne
-- fidèle à l'état réel de prod — sans elle, tout environnement autre que la
-- prod actuelle (déjà corrigée à la main via l'API) manquerait ces 6
-- catégories, et internal/services/tax + internal/handlers/pro.go
-- compteraient la rémunération à zéro (résultat IS faussé).
INSERT INTO categories (slug, name, kind) VALUES
    ('shopping', 'Shopping', 'expense'),
    ('credits', 'Crédits', 'expense'),
    ('especes', 'Espèces', 'expense'),
    ('frais-juridiques', 'Frais juridiques', 'expense'),
    ('allocations', 'Allocations', 'income'),
    ('remuneration', 'Rémunération', 'expense')
ON CONFLICT (slug) DO NOTHING;
