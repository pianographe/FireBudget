# Product

## Plateforme et usage

FireBudget est un tableau de bord web auto-hébergé. Une même personne suit son patrimoine personnel et celui de sa société. Elle consulte ses soldes sur téléphone et examine les opérations sur ordinateur. Dans les transports ou devant un tiers, elle peut masquer tous les montants d’un geste tout en gardant les proportions visibles.

La projection FIRE répond à une question concrète. À quelle date le patrimoine pourrait-il couvrir les dépenses ? La vue d’ensemble affiche la progression et donne accès aux scénarios. Le suivi professionnel sépare les flux de la société et compare les estimations fiscales aux chiffres du comptable.

## Contraintes

- Enable Banking donne accès aux comptes en lecture seule. La synchronisation quotidienne est prévue vers 3 h 30, heure de Paris.
- Le serveur Go sert le site statique SvelteKit. Les graphiques utilisent SVG et les scripts respectent la politique CSP de SvelteKit.
- L’API transmet les montants décimaux sous forme de chaînes. L’interface utilise les formats français.
- Le proxy assure l’authentification d’une seule identité. L’application ne propose aucun écran de connexion.
- Les états vides indiquent quelles données manquent. Les projections et les chiffres fiscaux restent identifiables comme estimations.

## Identité visuelle

Le [système de design](DESIGN.md) reprend les conventions d’un cockpit. La vue d’ensemble et la projection FIRE occupent tout l’écran. Les postes de travail présentent le détail à côté du registre. La revue « À revoir » montre une opération à la fois et permet de décider au clavier.

Le magenta indique le plan, le vert le réel et le cyan les données. L’ambre signale un point à vérifier. Le rouge est réservé aux alarmes. Le thème sombre est proposé par défaut. Les tableaux restent stables et les animations respectent les préférences de réduction des mouvements.

Les libellés emploient le vocabulaire financier français. « Waypoint LIBERTÉ » et « plan de vol » restent limités à la projection et à la destination affichée sur la vue d’ensemble.

## Product Principles

1. « Quand » avant « combien » : la date FIRE est le totem, tout le reste la sert.
2. Zéro saisie : tout ce qui peut être automatique l'est ; la saisie manuelle est l'exception
   assumée (valorisations, arbitrages de revue).
3. Des chiffres honnêtes : estimations étiquetées, devises non converties signalées, jamais un
   faux « précis ».
4. Deux scènes, une identité : mobile dense et lisible, desktop ample et analytique — même
   langage visuel.
5. Discrétion d'un geste : les montants se masquent instantanément, l'app reste utilisable.

## Accessibility & Inclusion

Chiffres tabulaires et contrastes soignés (lecture nocturne fréquente) ; cibles tactiles
généreuses sur mobile (usage plié une main).
