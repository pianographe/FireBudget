# Architecture de FireBudget

## Du navigateur à PostgreSQL

Le proxy HTTPS authentifie une seule identité. Le binaire Go `cmd/server` sert les fichiers statiques de SvelteKit et l’API JSON sur le même port. `Dockerfile.app` compile le front puis copie `web/build` dans `/app/static`. Node.js intervient uniquement à la construction.

Les routes de `internal/handlers/router.go` délèguent les calculs aux services et les accès PostgreSQL 17 à `internal/repository` via pgx. Le serveur applique les migrations SQL embarquées au démarrage. Il peut encore servir le front si la base ou les identifiants bancaires manquent. Dans ce cas, plusieurs routes répondent 503, y compris celles du patrimoine.

Le second binaire, `cmd/mcp`, dialogue sur l’entrée et la sortie standard avec un client Model Context Protocol. Il lit directement PostgreSQL avec le rôle restreint de `scripts/mcp_ro_role.sql`. Le serveur refuse un rôle capable d’écrire. Les droits excluent notamment la charge bancaire brute et la session chiffrée. Le profil Compose `mcp` est facultatif.

## Synchronisation et tâches planifiées

Lors du consentement, le navigateur revient sur `/api/v1/banking/callback`. Le serveur consomme l’autorisation et chiffre l’identifiant de session Enable Banking avec NaCl secretbox. Seul cet identifiant bénéficie de ce chiffrement applicatif. Protégez aussi le volume PostgreSQL et ses sauvegardes.

Le planificateur tourne dans le processus Go quand la base et le client bancaire sont opérationnels. Il vérifie l’heure chaque minute, en Europe/Paris, avec un décalage aléatoire de ±5 minutes fixé au démarrage pour chaque tâche.

| Heure cible | Tâche | Travail effectué |
| --- | --- | --- |
| 03 h 30 | `bank_sync` | Importe comptes et opérations via Enable Banking, actualise les soldes puis lance le classement. |
| 04 h 15 | `networth_snapshot` | Enregistre le patrimoine net du jour. |
| 04 h 30 | `liability_snapshot` | Enregistre le capital restant dû le premier jour du mois. |
| 05 h 00 | `tax_provisions_estimate` | Recalcule les provisions le deuxième jour du mois. |
| 07 h 00 | `fx_refresh` | Actualise les cours de change via Frankfurter. |

Les deux tâches mensuelles vérifient le jour à chaque réveil quotidien. Le serveur peut rattraper une période manquée au démarrage. Le rattrapage bancaire tient compte du dernier succès pour limiter les appels. Un verrou en mémoire empêche la synchronisation et le rejeu des règles de se chevaucher. Gardez une seule instance du serveur par base.

## Modèle de données

Les migrations de `internal/database/migrations/` font référence. Les débits sont négatifs et les crédits positifs. Pour les montants décimaux PostgreSQL, l’API renvoie des chaînes comme `"-42.50"`. L’import comptable reçoit des centimes entiers.

| Tables | Relations et usage |
| --- | --- |
| `entities`, `eb_connections`, `eb_authorizations` | Chaque connexion appartient à Personnel ou Société. Les autorisations sont rattachées à la connexion. |
| `accounts`, `transactions`, `balance_snapshots` | Le compte appartient à une entité et peut référencer une connexion. Il porte les opérations et l’historique des soldes. |
| `categories`, `category_rules` | Une catégorie peut avoir un parent. Les règles ciblent une catégorie et peuvent se limiter à un compte ou une entité. |
| `assets`, `asset_valuations` | Chaque actif appartient à une entité et conserve ses valorisations datées. |
| `liabilities`, `liability_snapshots` | Un emprunt appartient à une entité, avec un compte facultatif et des relevés de capital. |
| `fx_rates`, `net_worth_snapshots`, `fire_scenarios` | Les cours servent aux conversions. Les relevés mémorisent le patrimoine par entité ou consolidé. Les scénarios conservent les hypothèses de projection. |
| `app_settings`, `tax_provisions`, `accounting_snapshots` | Paramètres globaux, provisions par entité et période, chiffres importés par date d’extraction. |
| `job_runs`, `alerts`, `energy_daily` | Historique des traitements, alertes et table réservée aux relevés d’énergie. |

Le champ `categories.kind` distingue les dépenses (`expense`), revenus (`income`), transferts (`transfer`), impôts (`tax`), mouvements internes (`internal`) et remboursements (`reimbursement`). Le marqueur `inter_entity` distingue les flux entre société et personne.

## Comment une transaction est classée

1. La synchronisation déduplique les opérations comptabilisées (`booked`) et remplace les opérations en attente (`pending`). Les comptes miroirs sont écartés pour éviter les doubles comptes.
2. Sur les opérations comptabilisées, le détecteur cherche deux montants exactement opposés à trois jours d’écart au plus, sur deux comptes différents de la même entité. Il privilégie l’IBAN de l’autre compte dans le texte. À défaut, un indice comme « VIR » est nécessaire et la paire passe en revue. Les deux opérations se référencent via `transfer_peer_id`. Un paiement de la société vers le compte personnel reste classable comme rémunération.
3. Pour les opérations restantes, y compris celles en attente, la première règle active qui correspond gagne, par priorité numérique croissante. Les critères portent sur le texte, les bornes de montant et le périmètre de la règle.
4. Sans correspondance, les opérations comptabilisées de moins de 20 € en valeur absolue ou de plus de 120 jours passent par défaut en « Divers » ou « Divers revenus ». À partir de 500 €, la revue reste obligatoire quel que soit l’âge. Les seuils sont [configurables](INSTALL.md#référence-de-configuration).

## Provisions et comparaison comptable

Le moteur de `internal/services/tax` estime la TVA collectée à partir des encaissements de la société. Il calcule le HT par division du TTC par `1 + taux`, puis retranche le HT du TTC. Il reprend le mois courant et les deux précédents, en préservant les mois déjà payés. Le libellé `TVA1-032026-3310CA3` rattache par exemple un paiement à février 2026.

En régime IR, le moteur estime la CSG sur la valeur absolue des rémunérations de l’année, hors indemnités kilométriques. Il ne calcule pas l’impôt personnel du foyer. En régime IS, il additionne le chiffre d’affaires et les frais signés, divise par 1,2 puis ajoute les rémunérations signées. Ce diviseur reste fixe même si le taux de TVA configuré change. Le code applique 15 % aux premiers 42 500 € de résultat positif et 25 % au surplus.

Ces hypothèses décrivent le calcul logiciel. Le volet professionnel affiche l’écart entre estimation et comptabilité. Un [import JSON](ACCOUNTING_IMPORT.md) remplace uniquement le relevé de même date si son contenu change.

## Sécurité HTTP

Le proxy supprime les en-têtes d’identité entrants et pose `Remote-User` et `Remote-Email` après authentification. Go compare les deux valeurs à l’identité configurée, sauf pour `/api/health`. Aucune vérification de `X-Fire-Gate` n’existe dans le serveur. L’isolement du port HTTP est donc indispensable. Le repli de développement doit rester désactivé sur le serveur.

La protection CSRF exige que `Origin` corresponde exactement à `FIRE_PUBLIC_BASE_URL` pour POST, PUT, PATCH et DELETE. Go interdit l’intégration dans une frame et les objets embarqués via la politique de sécurité du contenu (CSP). SvelteKit ajoute une CSP par empreintes dans les pages statiques. Les métriques Prometheus utilisent une écoute séparée, privée.

## Tests

```sh
go vet ./cmd/... ./internal/...
go test ./cmd/... ./internal/...
(cd web && npm ci && npm run check && npm run build && npm run test:periods)
```

Les tests d’intégration modifient les tables et les rôles. Réservez-leur un PostgreSQL 17 jetable avec un compte administrateur. Sans `FIRE_TEST_DATABASE_DSN`, ils sont ignorés. Exécutez les paquets en série puisqu’ils partagent la base.

```sh
FIRE_TEST_DATABASE_DSN='postgres://fire:test@localhost:55433/firetest?sslmode=disable' \
  go test -count=1 -p 1 -tags=integration ./internal/repository/... ./internal/mcpserver/...
```
