# Importer les chiffres du comptable

Dans le volet professionnel, ouvrez « Chiffres du comptable ». Désactivez le mode discret pour coller le JSON, puis cliquez sur « Importer ». L’import sert à comparer les données comptables aux estimations de FireBudget. Il ne modifie aucune transaction bancaire.

Pour situer son origine, ce format est né d'un export du logiciel comptable Hiway retravaillé à la main ; tout logiciel peut l'alimenter.

## Corps de la requête

Envoyez un seul objet JSON à `POST /api/v1/accounting/import`, avec une session authentifiée et l’en-tête `Origin` de l’application. Tous les champs sont obligatoires. Le serveur refuse les champs inconnus ou répétés et les valeurs `null`. Les montants sont des entiers signés sur 64 bits, en centimes d’euro. Écrivez `1250` pour 12,50 €.

| Champ | Signification |
| --- | --- |
| `extracted_at` | Date d’extraction au format AAAA-MM-JJ, sans heure. Elle identifie le relevé. |
| `balance_cents` | Solde à la date d’extraction, négatif en cas de découvert. |
| `vat_due_cents` | TVA restant à payer. |
| `csg_n_cents` | Contribution sociale généralisée de l’année N. |
| `csg_n1_cents` | CSG de l’année précédente, N−1. |
| `bnc_cents` | Bénéfices non commerciaux. |
| `ik_cents` | Indemnités kilométriques. |
| `monthly_revenue_ht` | Tableau des chiffres d’affaires mensuels hors taxes. Un tableau vide est accepté. |
| `monthly_revenue_ht[].month` | Mois au format AAAA-MM, unique dans le tableau. |
| `monthly_revenue_ht[].cents` | Chiffre d’affaires HT du mois en centimes. |

### Exemple à zéro

```json
{
  "extracted_at": "2025-01-31",
  "balance_cents": 0,
  "vat_due_cents": 0,
  "csg_n_cents": 0,
  "csg_n1_cents": 0,
  "bnc_cents": 0,
  "ik_cents": 0,
  "monthly_revenue_ht": [{"month": "2025-01", "cents": 0}]
}
```

## Réponses

Le serveur trie les mois avant de calculer l’empreinte du contenu. Changer leur ordre ne crée donc aucun nouvel import.

| HTTP | Résultat |
| --- | --- |
| 201 | `{"data":{"status":"created"}}` pour une nouvelle date. |
| 200 | `data.status` vaut `unchanged` si le contenu est identique ou `replaced` si le relevé de cette date a été remplacé en entier. |
| 400 | `VALIDATION_ERROR` si le JSON ou une valeur est invalide. |
| 401 / 403 | Identité absente, identité non autorisée ou origine refusée. |
| 500 / 503 | Erreur interne ou service indisponible. |

`GET /api/v1/accounting/latest` renvoie le relevé dont la date d’extraction est la plus récente, ou `data: null`. Les montants de cette réponse sont des chaînes en euros, par exemple `"0.00"`. Pour réimporter un relevé, utilisez le format en centimes ci-dessus.
