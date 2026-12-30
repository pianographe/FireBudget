# Installer FireBudget

Utilisez une machine Linux de confiance avec Docker Engine, le plugin Compose v2 et OpenSSL. Placez-vous à la racine d’une copie du dépôt. Compose construit l’application et lance PostgreSQL 17. Les dépendances de compilation sont dans les images de construction.

Le fichier `docker-compose.yml` suffit pour un essai sur la machine locale. Il publie les ports sur la boucle locale et active l’identité de développement. Pour un accès distant, préparez un nom DNS avec HTTPS et suivez aussi l’étape 3 avant de démarrer.

## 1. Obtenir l’accès bancaire

1. Créez un compte développeur Enable Banking et enregistrez une application dédiée à cette instance. Vérifiez la disponibilité de votre banque et de vos comptes professionnels.
2. Déclarez exactement `https://budget.example.org/api/v1/banking/callback` en remplaçant le domaine par le vôtre. Pour un essai local, vérifiez que le fournisseur accepte l’URL locale indiquée plus bas.
3. Associez une clé RSA à l’application selon la procédure du fournisseur. Conservez l’identifiant d’application et la clé privée PEM correspondante. Le serveur lit les formats PKCS#1 et PKCS#8 sans phrase de passe.
4. Pour vos propres comptes, vérifiez avec le fournisseur les conditions du mode « production restreinte ». **À confirmer auprès d’Enable Banking** avant installation, notamment l’éligibilité, la procédure d’activation et les éventuelles restrictions de redirection. Le code ne permet pas de déduire ces modalités.

## 2. Préparer les secrets Docker

Sur une installation neuve uniquement, créez un répertoire privé. Dans un clone où `secrets/` existe déjà, vérifiez qu’il est réservé à votre compte. Compose monte les fichiers individuellement. Les processus des conteneurs doivent pouvoir les lire, notamment le serveur qui utilise l’UID 65532.

```sh
cp -n .env.example .env
install -d -m 700 secrets
( set -Ce
  umask 077
  openssl rand -hex 32 > secrets/fire_postgres_password
  printf 'postgres://fire:%s@fire-postgres:5432/fire?sslmode=disable\n' \
    "$(cat secrets/fire_postgres_password)" > secrets/fire_database_dsn
  openssl rand -hex 32 > secrets/fire_secretbox_key
)
```

Enregistrez l’identifiant dans `secrets/fire_eb_app_id` et le PEM complet dans `secrets/fire_eb_private_key`. Limitez la lecture aux comptes nécessaires. Par exemple, sur Linux avec Docker sans remappage d’UID, depuis un répertoire privé, attribuez les fichiers du serveur à son UID et le fichier du mot de passe à l’utilisateur PostgreSQL de l’image.

```sh
pg_uid=$(docker compose run --rm --no-deps --entrypoint id fire-postgres -u postgres)
sudo chown "$pg_uid" secrets/fire_postgres_password
sudo chown 65532 secrets/fire_database_dsn secrets/fire_secretbox_key \
  secrets/fire_eb_app_id secrets/fire_eb_private_key
```

Le mot de passe initialise le volume PostgreSQL au premier démarrage. Changer ensuite le fichier seul ne modifie pas le rôle SQL. Sauvegardez séparément la clé secretbox de 32 octets (64 caractères hexadécimaux). La perdre rend les sessions bancaires chiffrées illisibles.

Le profil facultatif `mcp` attend aussi `secrets/fire_mcp_dsn`. Après les migrations, créez un rôle de connexion dédié `fire_mcp_ro` avec son propre mot de passe et appliquez `scripts/mcp_ro_role.sql` à la base. Écrivez son URL PostgreSQL dans ce fichier et rendez-le lisible par l’UID 65532. N’utilisez jamais le compte administrateur pour MCP.

## 3. Protéger l’accès distant

Modifiez `.env` pour faire correspondre l’identité autorisée aux valeurs exactes de votre service d’authentification. Remplacez les deux URL publiques. L’origine ne contient ni chemin ni barre finale. Le Compose local fixe plusieurs valeurs en dur. Pour un serveur, créez à côté de lui un fichier local `docker-compose.override.yml` avec cette surcharge, que Compose charge automatiquement sans option `-f`.

```yaml
services:
  fire:
    environment:
      FIRE_ENV: production
      FIRE_DEV_USER: ""
      FIRE_ALLOWED_USER: ${FIRE_ALLOWED_USER:?}
      FIRE_ALLOWED_EMAIL: ${FIRE_ALLOWED_EMAIL:?}
      FIRE_PUBLIC_BASE_URL: ${FIRE_PUBLIC_BASE_URL:?}
      FIRE_EB_REDIRECT_URL: ${FIRE_EB_REDIRECT_URL:?}
      FIRE_REVIEW_MIN_AMOUNT: ${FIRE_REVIEW_MIN_AMOUNT:-20}
      FIRE_REVIEW_MAX_AGE_DAYS: ${FIRE_REVIEW_MAX_AGE_DAYS:-120}
      FIRE_REVIEW_MAJOR_AMOUNT: ${FIRE_REVIEW_MAJOR_AMOUNT:-500}
```

**Le proxy est la frontière d’authentification.** FireBudget fait confiance aux en-têtes `Remote-User` et `Remote-Email` qu’il reçoit. Placez-le sur un réseau Docker interne que seul le proxy peut joindre, sans port publié sur l’hôte : un autre conteneur du même réseau pourrait sinon forger ces en-têtes.

Les deux exemples supposent un proxy sur l’hôte et un service d’authentification local sur le port 9000. Adaptez son URL. Il doit refuser les sessions invalides et renvoyer les deux en-têtes d’identité après authentification. Conservez les paramètres de la requête de retour bancaire et protégez aussi cette route.

### Traefik

Dans la configuration dynamique, associez ce routeur à votre point d’entrée HTTPS avec son certificat.

```yaml
http:
  routers:
    budget:
      rule: "Host(`budget.example.org`)"
      tls: {}
      middlewares: [clean, login]
      service: budget
  middlewares:
    clean:
      headers:
        customRequestHeaders: {Remote-User: "", Remote-Email: ""}
    login:
      forwardAuth:
        address: http://localhost:9000/verify
        authResponseHeaders: [Remote-User, Remote-Email]
  services:
    budget:
      loadBalancer:
        servers: [{url: "http://localhost:8080"}]
```

### Caddy

```caddyfile
budget.example.org {
    route {
        request_header -Remote-User
        request_header -Remote-Email
        forward_auth localhost:9000 {
            uri /verify
            copy_headers Remote-User Remote-Email
        }
        reverse_proxy localhost:8080
    }
}
```

## 4. Démarrer et vérifier

```sh
docker compose config -q
docker compose up -d --build
docker compose ps
docker compose logs --tail=50 fire
```

1. Le serveur applique les migrations et crée Personnel (`perso`) et Société (`sasu`) ainsi que les catégories initiales. Sur l’hôte, consultez `http://localhost:8080/api/health`. Vérifiez `status: ok` et les deux indicateurs dans `checks`. Même en mode dégradé, la sonde répond HTTP 200. Elle ne valide ni la clé secretbox ni une connexion bancaire réelle.
2. En production, vérifiez que l’accès direct à `/` sans en-têtes renvoie 401 et que le site HTTPS exige une authentification, même si le client fournit ses propres en-têtes. Connectez-vous avec l’identité autorisée.
3. Dans Réglages, choisissez le régime fiscal IR ou IS et vérifiez les taux de TVA et de CSG. Ajoutez une connexion bancaire pour l’entité voulue et terminez le consentement chez la banque.
4. Dans les règles de Réglages, utilisez **Importer** pour charger un tableau JSON issu de **Exporter**. Vérifiez les catégories référencées avant import. L’API accepte jusqu’à 4 Mio sur `POST /api/v1/category-rules/import`. Relancez la catégorisation pour appliquer les règles à l’historique.
5. Pour comparer le résultat à la comptabilité, utilisez le [format d’import comptable](ACCOUNTING_IMPORT.md).

## 5. Sauvegarder, restaurer et mettre à jour

Conservez une copie chiffrée hors machine du fichier de sauvegarde et, séparément, de la configuration et des secrets. Le volume `fire_backups` ne planifie aucune sauvegarde.

```sh
umask 077
dump="$HOME/fire-$(date +%Y%m%d-%H%M%S).dump"
docker compose exec -T fire-postgres pg_dump -U fire -d fire -Fc > "$dump"
docker compose exec -T fire-postgres pg_restore -l < "$dump" > /dev/null
```

Testez la restauration sur une **machine isolée avec un volume neuf**, au même niveau de version. Replacez la configuration et les secrets, puis lancez uniquement PostgreSQL. Attendez son état sain. Si vous utilisez MCP, recréez son rôle avant de restaurer les droits. Remplacez `$dump` par le chemin du fichier transféré.

```sh
docker compose up -d --wait fire-postgres
docker compose exec -T fire-postgres pg_restore --exit-on-error --single-transaction \
  --no-owner -U fire -d fire < "$dump"
docker compose up -d --build fire
```

Vérifiez les entités et les derniers soldes. Isolez l’essai des services bancaires pour éviter une seconde synchronisation. Pour mettre à jour, sauvegardez d’abord, récupérez la version souhaitée du dépôt puis relancez `docker compose up -d --build`. Contrôlez les migrations et la santé comme à l’étape 4. En cas d’incompatibilité de schéma, restaurez la sauvegarde avec l’ancienne version dans un volume neuf.

## Référence de configuration

Valeurs par défaut du serveur Go, avant les substitutions de Compose. Pour les quatre secrets, le contenu non vide de `*_FILE` prime après suppression des espaces périphériques. Si le fichier est illisible ou vide, le serveur utilise la variable directe.

| Variable | Défaut ou usage |
| --- | --- |
| `FIRE_HTTP_ADDR` | `:8080`, site et API |
| `FIRE_METRICS_ADDR` | `:9091`, métriques privées |
| `FIRE_STATIC_DIR` | `/app/static`, résultat du build web |
| `FIRE_ENV` | `production`, remplacé par `development` dans le Compose local |
| `FIRE_DEV_USER` | Vide. Toute valeur non vide en développement autorise une requête sans les deux en-têtes. |
| `FIRE_ALLOWED_USER` | `user`, valeur attendue de Remote-User |
| `FIRE_ALLOWED_EMAIL` | `user@example.com`, valeur attendue de Remote-Email |
| `FIRE_PUBLIC_BASE_URL` | `http://localhost:8080`, origine vérifiée pour les écritures |
| `FIRE_EB_REDIRECT_URL` | `http://localhost:8080/api/v1/banking/callback` |
| `FIRE_DATABASE_DSN` / `FIRE_DATABASE_DSN_FILE` | URL PostgreSQL, fichier `/run/secrets/fire_database_dsn` |
| `FIRE_SECRETBOX_KEY` / `FIRE_SECRETBOX_KEY_FILE` | Clé hexadécimale, fichier `/run/secrets/fire_secretbox_key` |
| `FIRE_EB_APP_ID` / `FIRE_EB_APP_ID_FILE` | Identifiant Enable Banking, fichier `/run/secrets/fire_eb_app_id` |
| `FIRE_EB_PRIVATE_KEY` / `FIRE_EB_PRIVATE_KEY_FILE` | Clé RSA, fichier `/run/secrets/fire_eb_private_key` |
| `FIRE_REVIEW_MIN_AMOUNT` | `20`, seuil en euros pour la revue |
| `FIRE_REVIEW_MAX_AGE_DAYS` | `120`, ancienneté limite en jours |
| `FIRE_REVIEW_MAJOR_AMOUNT` | `500`, seuil de revue quel que soit l’âge |
| `FIRE_MCP_DSN` / `FIRE_MCP_DSN_FILE` | MCP uniquement. La variable directe prime sur le fichier `/run/secrets/fire_mcp_dsn`. |
| `FIRE_PORT` / `FIRE_METRICS_PORT` / `FIRE_DB_PORT` | Ports de l’hôte utilisés par Compose, respectivement 8080, 9091 et 5432 |
| `FIRE_TEST_DATABASE_DSN` | Tests d’intégration uniquement, sur une base jetable |
