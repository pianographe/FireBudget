-- fire V2 — correctif review adversariale (G1) : transfer_peer_id sans
-- ON DELETE explicite bloquait la sync en boucle. Scénario réel : une jambe
-- PENDING d'un virement interne appariée (transfer_peer_id posé par le
-- détecteur) ; au sync suivant, ReplacePendingTransactions purge TOUS les
-- pending du compte (DELETE FROM transactions WHERE account_id=... AND
-- status='pending') — la ligne pending supprimée est encore RÉFÉRENCÉE par
-- sa jambe booked (booked.transfer_peer_id = pending.id), et la contrainte
-- FK par défaut (NO ACTION) fait alors ÉCHOUER ce DELETE avec une violation
-- de contrainte, cassant la synchronisation de ce compte À CHAQUE PASSAGE
-- (le pending qui bloque le DELETE n'est jamais purgé, donc jamais rejoué).
--
-- Application/code (internal/services/rules) exclut désormais les pending du
-- périmètre du détecteur de virements internes (une jambe éphémère n'a pas
-- de sens durable à apparier) — mais la contrainte reste changée en
-- ON DELETE SET NULL en DÉFENSE EN PROFONDEUR : si une jambe référencée
-- disparaît pour une autre raison (données historiques d'avant ce correctif,
-- purge manuelle...), l'autre jambe redevient simplement "non appariée"
-- (transfer_peer_id NULL) plutôt que de bloquer la suppression.
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS transactions_transfer_peer_id_fkey;
ALTER TABLE transactions
    ADD CONSTRAINT transactions_transfer_peer_id_fkey
    FOREIGN KEY (transfer_peer_id) REFERENCES transactions(id) ON DELETE SET NULL;
