-- fire V0 — jeu de catégories françaises de départ. idempotente (ON CONFLICT DO NOTHING),
-- rejouable sans effet si déjà appliquée manuellement.

INSERT INTO categories (slug, name, kind) VALUES
    -- Revenus
    ('salaire', 'Salaire', 'income'),
    ('dividendes', 'Dividendes', 'income'),
    ('remboursements', 'Remboursements', 'income'),
    ('ca', 'Chiffre d''affaires', 'income'),
    -- Dépenses courantes
    ('logement', 'Logement', 'expense'),
    ('courses', 'Courses', 'expense'),
    ('energie', 'Énergie', 'expense'),
    ('transport', 'Transport', 'expense'),
    ('enfants', 'Enfants', 'expense'),
    ('sante', 'Santé', 'expense'),
    ('loisirs', 'Loisirs', 'expense'),
    ('restaurants', 'Restaurants', 'expense'),
    ('abonnements', 'Abonnements', 'expense'),
    ('assurances', 'Assurances', 'expense'),
    ('impots', 'Impôts', 'expense'),
    ('frais-bancaires', 'Frais bancaires', 'expense'),
    ('vacances', 'Vacances', 'expense'),
    ('frais-pro', 'Frais professionnels', 'expense'),
    -- Mouvements internes
    ('virement-interne', 'Virement interne', 'internal'),
    ('provision', 'Provision', 'internal'),
    -- Fiscalité professionnelle
    ('tva', 'TVA', 'tax'),
    ('is', 'Impôt sur les sociétés', 'tax')
ON CONFLICT (slug) DO NOTHING;
