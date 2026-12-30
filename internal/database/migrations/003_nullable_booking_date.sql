-- fire V1 — correctif bug prod du 2026-08-03 (BoursoBank, carte à débit
-- différé) : l'API Enable Banking renvoie des transactions "pending" sans
-- booking_date (la date de comptabilisation n'existe pas encore pour un
-- prélèvement carte différé). Le mapping applicatif traitait ça comme une
-- erreur fatale ("parsing time \"\" as \"2006-01-02\""), faisant échouer
-- TOUT le compte — booking_date doit pouvoir être NULL, jamais une
-- contrainte qui fait tomber la synchronisation sur un cas légitime de l'API.
ALTER TABLE transactions ALTER COLUMN booking_date DROP NOT NULL;
