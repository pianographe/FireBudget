# FireBudget

FireBudget est un tableau de bord financier et patrimonial auto-hébergé pour une personne et sa société.
Il estime à quelle date votre épargne pourrait couvrir vos dépenses et vous permettre d’atteindre l’indépendance financière (FIRE).
Le volet professionnel s’adresse aux indépendants français qui suivent leur TVA mensuelle et leurs bénéfices non commerciaux (BNC), puis comparent ces estimations aux chiffres importés de leur comptable.

<!-- Captures à venir avec des données fictives : vue d’ensemble et projection FIRE. -->

## Ce que vous pouvez faire

- Regrouper les comptes de plusieurs banques en lecture seule et distinguer les virements internes des dépenses.
- Classer les opérations par règles et passer les cas ambigus en revue au clavier.
- Suivre le patrimoine net, y compris les biens valorisés à la main et le capital restant dû sur les emprunts.
- Comparer plusieurs scénarios FIRE selon le rendement et l’inflation.
- Suivre les provisions de la société et [importer les chiffres du comptable](docs/ACCOUNTING_IMPORT.md).

## Avant de commencer

Prévoyez Docker avec Compose et PostgreSQL 17 (fourni par Compose). Pour y accéder à distance, il faut un proxy HTTPS qui authentifie l’utilisateur et transmet **Remote-User et Remote-Email**.

Le point le plus difficile est l’accès bancaire. Il vous faut un compte développeur Enable Banking, votre propre application et sa clé privée. Vérifiez que vous pouvez connecter vos banques avant de préparer le serveur. Sans ces identifiants, même une partie des fonctions patrimoniales reste indisponible.

## Démarrage rapide

Depuis la racine du dépôt, après avoir [préparé les secrets et le proxy](docs/INSTALL.md), lancez ces cinq commandes. Adaptez les valeurs dans l’éditeur. Pour un essai local, laissez les valeurs proposées et utilisez uniquement la machine hôte.

```sh
cp -n .env.example .env
${EDITOR:-vi} .env
docker compose config -q
docker compose up -d --build
docker compose ps
```

En local, ouvrez `http://localhost:8080`. **Le Compose de développement autorise l’accès sans authentification.** Pour un serveur, installez la surcharge décrite dans le guide avant le premier démarrage.

## État du projet

Version 0.x, une seule instance connue. L’API peut encore changer. Les calculs fiscaux sont des estimations. La comptabilité fait foi.

[Architecture](docs/ARCHITECTURE.md) · [Contribuer](CONTRIBUTING.md) · [Licence AGPL-3.0](LICENSE)

## English summary

FireBudget is a self-hosted dashboard for personal and business finances.
It estimates when your savings could cover your expenses.
You can compare financial independence scenarios and track net worth.
Bank connections are read-only and use Enable Banking.
You need your own developer application and private key.
The French interface includes monthly VAT estimates and BNC tracking.
You can import your accountant’s figures as JSON.
Docker Compose runs the Go server and PostgreSQL 17.
Remote access requires an authenticating proxy that sets Remote-User and Remote-Email.
FireBudget is licensed under AGPL-3.0 and its 0.x API may change.
