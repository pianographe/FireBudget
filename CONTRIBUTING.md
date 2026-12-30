# Contribuer à FireBudget

1. Ouvrez une issue en français ou en anglais. Précisez le résultat attendu et les étapes pour reproduire le problème. Utilisez des données fictives, y compris dans les captures et les journaux.
2. Créez une branche depuis `main`. Ajoutez un test qui couvre le changement.
3. Depuis la racine, avec la version de Go indiquée dans `go.mod` et Node.js 24, lancez les contrôles ci-dessous.
4. Ouvrez une pull request liée à l’issue et indiquez les contrôles effectués.

```sh
go vet ./cmd/... ./internal/...
go test ./cmd/... ./internal/...
(cd web && npm ci && npm run check && npm run build && npm run test:periods)
```

Pour les modifications SQL ou MCP, exécutez aussi les [tests d’intégration](docs/ARCHITECTURE.md#tests) sur une base jetable.
