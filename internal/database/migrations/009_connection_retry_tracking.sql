-- fire — correctif robustesse sync (2026-08-04) : deux incidents en 48h (CA
-- 400 transitoire, BoursoBank 422 transitoire — les mêmes appels Enable
-- Banking passent quelques heures plus tard) où une erreur HTTP passagère
-- côté banque marquait la connexion status='error' et la sortait
-- DÉFINITIVEMENT du périmètre de la sync nocturne (seul status='active' est
-- repris par ListSyncableConnections) jusqu'à réactivation manuelle.
--
-- sync_retryable distingue une erreur HTTP transitoire côté ASPSP (4xx/5xx
-- hors 401/403 — 401/403 signifie session expirée, jamais retentée
-- automatiquement, cf. status='expired') d'une erreur permanente (bug de
-- mapping, panne DB...) qui, elle, reste hors périmètre de la sync
-- automatique comme aujourd'hui. sync_failure_count compte les échecs
-- consécutifs pour abandonner après 3 nuits et lever une alerte plutôt que
-- de retenter indéfiniment une connexion durablement en panne.
ALTER TABLE eb_connections
    ADD COLUMN sync_retryable BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN sync_failure_count INT NOT NULL DEFAULT 0;
