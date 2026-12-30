---
name: FireBudget — Le Cockpit
description: L'avionique de précision — panneau anthracite, instruments sur noir vrai, conventions aviation au service de l'honnêteté.
colors:
  instrument: "#05070a"
  instrument-2: "#0b0f16"
  instrument-3: "#121822"
  ink: "#eceff3"
  ink-2: "#a9b3bd"
  ink-3: "#87929e"
  bezel: "#2a323c"
  bezel-strong: "#3a444f"
  hairline: "#1a212a"
  hairline-strong: "#2c3540"
  panel-nuit: "#101318"
  panel-2-nuit: "#171b21"
  panel-ink-nuit: "#dfe3e9"
  panel-ink-2-nuit: "#9aa4af"
  panel-line-nuit: "#262c34"
  panel-jour: "#c9cdd3"
  panel-2-jour: "#d6d9de"
  panel-ink-jour: "#212730"
  panel-ink-2-jour: "#454d58"
  panel-line-jour: "#aab0b8"
  vert-actif: "#46d17c"
  vert-encre: "#04140b"
  magenta-plan: "#e478dd"
  cyan-donnee: "#4fc3e8"
  ambre-attention: "#edaa3f"
  rouge-alarme: "#f2545f"
  corail-negatif: "#f2808d"
  lamp-grn-bg: "#0a2416"
  lamp-amb-bg: "#2b1e08"
  lamp-red-bg: "#2d0d10"
  lamp-off-bg: "#0d1118"
  lamp-off-ink: "#6b7684"
  fantome: "#55606c"
  plan-1: "#f0a9e9"
  plan-2: "#e478dd"
  plan-3: "#a958a2"
  plan-4: "#6f3c6a"
  actual-soft: "#a4e6c0"
  panel-grn-jour: "#14563a"
  panel-amb-jour: "#6f4a0d"
  panel-red-jour: "#9c222d"
  cat-expense: "#e08894"
  cat-transfer: "#7d9bee"
  cat-reimbursement: "#3fbfa8"
  cat-tax: "#cf9a4e"
  cat-income: "#63d68f"
typography:
  display:
    fontFamily: "'B612 Mono', ui-monospace, 'Cascadia Mono', monospace"
    fontSize: "clamp(2.1rem, 4.5vw, 3.1rem)"
    fontWeight: 400
    lineHeight: 1.1
  headline:
    fontFamily: "'B612 Mono', ui-monospace, 'Cascadia Mono', monospace"
    fontSize: "1.75rem"
    fontWeight: 400
    lineHeight: 1.15
  body:
    fontFamily: "'B612', 'Segoe UI', system-ui, sans-serif"
    fontSize: "0.875rem"
    fontWeight: 400
    lineHeight: 1.5
  label:
    fontFamily: "'B612', 'Segoe UI', system-ui, sans-serif"
    fontSize: "0.6875rem"
    fontWeight: 700
    letterSpacing: "0.1em"
  data:
    fontFamily: "'B612 Mono', ui-monospace, 'Cascadia Mono', monospace"
    fontSize: "0.8125rem"
    fontWeight: 400
rounded:
  lamp: "2px"
  control: "3px"
  card: "5px"
spacing:
  xs: "0.4rem"
  sm: "0.55rem"
  md: "0.9rem"
  lg: "1.1rem"
components:
  button-primary:
    backgroundColor: "{colors.vert-actif}"
    textColor: "{colors.vert-encre}"
    rounded: "{rounded.control}"
    padding: "0.42rem 0.85rem"
  button-primary-hover:
    backgroundColor: "color-mix(in srgb, #46d17c 88%, #ffffff)"
  button-ghost:
    backgroundColor: "transparent"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    padding: "0.42rem 0.85rem"
  button-danger:
    backgroundColor: "{colors.rouge-alarme}"
    textColor: "#160507"
    rounded: "{rounded.control}"
    padding: "0.42rem 0.85rem"
  input:
    backgroundColor: "{colors.instrument-2}"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    padding: "0.4rem 0.65rem"
    height: "2.2rem"
  lamp-off:
    backgroundColor: "{colors.lamp-off-bg}"
    textColor: "{colors.lamp-off-ink}"
    rounded: "{rounded.lamp}"
    padding: "0.35rem 0.6rem"
  lamp-lit-ambre:
    backgroundColor: "{colors.lamp-amb-bg}"
    textColor: "{colors.ambre-attention}"
    rounded: "{rounded.lamp}"
    padding: "0.35rem 0.6rem"
  readout:
    backgroundColor: "{colors.instrument-2}"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    padding: "0.6rem 0.75rem"
---

# Design System: FireBudget — Le Cockpit

## Overview

**Creative North Star: "Le Cockpit"**.

FireBudget est le poste de pilotage du vol vers l'indépendance financière : le patrimoine est la machine, la date FIRE la destination. Chaque écran est un **instrument** ou un **poste de travail**, jamais une page de rapport. L'avionique de précision fournit la matière : panneau anthracite (#101318), écrans sur noir vrai (#05070a), lueur des affichages, biseaux doubles, vis de coin en pointe fine, annonciateurs rectangulaires à coins droits légèrement lumineux quand actifs. La sophistication vient de la calibration — contrastes calculés WCAG, chiffres tabulaires par construction, conventions de couleur strictement fonctionnelles — pas de l'ornement : les faux reflets vitre, textures photoréalistes et aiguilles kitsch sont interdits.

La vue patrimoniale `/` et la projection `/fire` occupent tout l’écran. Un tiroir latéral donne accès aux détails. Les postes de travail `/transactions`, `/budget`, `/pro` et `/reglages` utilisent une vue maître-détail. En revue, une seule transaction occupe le centre. La file et les piles de tri restent visibles pendant le classement au clavier.

Le monde vit dans la forme, pas dans les mots : libellés utilisateur en français financier clair, avec deux licences verbales seulement — « waypoint LIBERTÉ » et « plan de vol », sur `/fire` et sur la réservation de destination du PFD.

**Key Characteristics:**
- Deux niveaux de surface, un seul instrument : le panneau suit le scheme (nuit/jour), l'écran reste noir dans les deux.
- Conventions aviation fonctionnelles : magenta = plan, vert = réel, cyan = donnée, ambre = attention, rouge = alarme seulement.
- B612 + B612 Mono (la fonte Airbus des écrans de cockpit) ; tout chiffre en mono, tabulaire par construction.
- Structure hybride : instruments plein écran / postes denses / verdict-run clavier ; détail à la demande via tiroirs.
- Dataviz honnête re-prouvée : aire ancrée à zéro, hors-échelle marqué, jalons ronds, estimations étiquetées.
- Occultation d'un geste (« ••• » à largeur stable), l'app reste lisible en relatif.
- Un moment focal par écran ; tables immobiles ; reduced-motion coupe tout.

## Colors

Une avionique calibrée : surfaces sombres neutres, cinq teintes vives dont chacune est un **verbe**, jamais une décoration (contrastes calculés : sur instrument, ink 17,5:1, vert 10,3:1, magenta 7,7:1, cyan 9,9:1, ambre 10,0:1, rouge 6,0:1).

### Primary
- **Vert actif** (`vert-actif`) : l'état nominal et le réel — action principale (fond plein + encre `vert-encre`), série « réel » des graphes, voyant à l'heure, point d'alimentation de la marque, sélection (`::selection`), focus et anneau de champ sur instrument. Sa moyenne dérivée s'adoucit en `actual-soft` (même teinte, pointillé — une dérivée, pas une seconde grandeur).

### Secondary
- **Magenta plan** (`magenta-plan`) : la trajectoire, le plan, la projection — route active du Navigation Display, waypoint LIBERTÉ, date FIRE de la réservation haute, série « plan » des graphes. Les plans commutables déclinent la **rampe magenta ordinale** validée dataviz (`plan-1` → `plan-4`, monotone, ΔL ≥ 0,06).

### Tertiary
- **Cyan donnée** (`cyan-donnee`) : la donnée et le libellé secondaire — série par défaut des barres, liens sur instrument (jamais un `.btn` : son encre-sur-aplat est calibrée à part), touches `kbd` du clavier de tri.

### Neutral
- **Instrument** (`instrument`, `instrument-2`, `instrument-3`) : le noir vrai des écrans et ses deux niveaux en creux (sous-panneaux, champs, sélection de rangée). Identique jour et nuit.
- **Encres d'instrument** (`ink` 17,5:1, `ink-2` 9,5:1, `ink-3` 6,4:1) : texte, texte secondaire, légendes gravées.
- **Biseaux et filets** (`bezel`, `bezel-strong`, `hairline`, `hairline-strong`) : bords d'instrument et filets de table.
- **Panneau nuit** (`panel-nuit`, `panel-2-nuit`, encres `panel-ink-nuit`/`panel-ink-2-nuit`, filet `panel-line-nuit`) : le glareshield et le fond de page en scheme sombre.
- **Panneau jour** (`panel-jour`, `panel-2-jour`, encres `panel-ink-jour`/`panel-ink-2-jour`, filet `panel-line-jour`) : mêmes rôles en scheme clair, avec états assombris pour tenir ≥ 4,5:1 (`panel-grn-jour`, `panel-amb-jour`, `panel-red-jour`).
- **Fantôme** (`fantome`) : la période précédente des comparaisons (3,15:1, une marque, pas un texte).

### Signaux d'état
- **Ambre attention** (`ambre-attention`) : estimation, retard, non converti, désynchronisé, « à revoir » — jamais une esthétique.
- **Rouge alarme** (`rouge-alarme`) : alarme SEULEMENT (connexion interrompue, erreur, bouton destructeur).
- **Corail négatif** (`corail-negatif`) : les montants négatifs — volontairement distinct du rouge-alarme (7,0:1 sur instrument). Les positifs reprennent le vert.
- **Fonds de voyant** (`lamp-grn-bg`, `lamp-amb-bg`, `lamp-red-bg`, `lamp-off-bg` + `lamp-off-ink`) : fond sourd + texte teinté + liseré ; texte sur fond calculé (vert 8,6:1, ambre 8,4:1, rouge 5,1:1 ; INOP 4,6:1 reste lisible).

### Catégories
Identités de transaction, jamais des états : `cat-expense`, `cat-transfer`, `cat-reimbursement` (carré creux — réduit une dépense, pas un revenu), `cat-tax`, `cat-income`. Palette validée CVD (pire paire 8,3 ΔE, marques ≥ 3:1) — **le libellé texte est toujours présent à côté de la couleur**.

### Named Rules
**La Règle des Deux Surfaces.** Le PANNEAU (fond de page, glareshield) change avec le scheme — anthracite la nuit, gris clair le jour. L'INSTRUMENT (écrans `.instr`) reste NOIR dans les deux schemes, comme dans un vrai cockpit : de jour le panneau s'éclaire, les écrans restent noirs. Conséquence : tous les tokens on-instrument sont calibrés une seule fois ; seuls les tokens `panel-*` ont une variante jour.

**La Règle du Code Avionique.** Magenta = trajectoire/plan/projection ; vert = actif/valide/réel ; cyan = donnée/libellé secondaire ; ambre = attention (estimation, retard, non converti) ; rouge = alarme SEULEMENT. Jamais décoratif : chaque teinte vive à l'écran doit pouvoir se lire comme une phrase.

**La Règle « une dépense n'est pas une alarme ».** Le négatif des montants est un corail adouci (`corail-negatif`), jamais le rouge-alarme des voyants.

## Typography

**Display Font:** B612 Mono (avec ui-monospace, 'Cascadia Mono', monospace)
**Body Font:** B612 (avec 'Segoe UI', system-ui, sans-serif)
**Label/Mono Font:** B612 (labels placard) / B612 Mono (toute donnée chiffrée)

**Character:** B612 est la fonte conçue par Airbus pour les écrans de cockpit — le monde a sa fonte officielle (@fontsource, latin 400/700, zéro CDN). Le couple est technique et lisible de nuit : l'UI parle B612, tout chiffre parle B612 Mono.

### Hierarchy
- **Display** (400, `clamp(2.1rem, 4.5vw, 3.1rem)`, lh 1.1, B612 Mono) : le chiffre totem — patrimoine net du PFD, montant de la carte de tri (`clamp(2rem, 5vw, 2.9rem)`). Se compose au montage via CountUp (≈700 ms), sans jamais faire bouger la ligne.
- **Headline** (400, 1.75rem, lh 1.15, B612 Mono) : la destination — date FIRE de la réservation haute (magenta).
- **Title** (700, 0.8125rem, capitales, letter-spacing 0.12em) : les `h1` de page — un placard de poste, pas un titre éditorial. Les `h2` d'instrument suivent la grammaire placard (0.6875rem) ; les `h3` 0.75rem/700/capitales.
- **Body** (400, 0.875rem, lh 1.5) : texte courant ; prose bornée à 52ch dans les états vides.
- **Label / Placard** (700, 0.6875rem, capitales, letter-spacing 0.1em) : la légende gravée d'instrument — `.placard`, `.instr h2`, en-têtes de table.
- **Data** (400, 0.8125rem, B612 Mono) : tables, readouts (1.25rem), heure de sync (0.71875rem), labels d'axe SVG (10–11px).

### Named Rules
**La Règle du Mono Intégral.** TOUT chiffre passe en B612 Mono : les chiffres tabulaires sont garantis par construction (monospace) — montants, dates, compteurs, axes, `kbd`. Aucun montant ne s'affiche en B612 proportionnelle.

**La Règle du Placard.** Les capitales espacées sont une grammaire CHOISIE — étiquettes de commandes, en-têtes, voyants — jamais un eyebrow posé sur du texte courant.

**La Règle du fr-FR intégral.** Dates 04/08/2026, montants localisés (code devise explicite hors EUR : « 2 860,00 VND »), pluriels réels accordés (jamais de « (s) » parenthésé), langue française partout.

## Layout

La coquille : un **glareshield** sticky de 46px (fond `panel-2`, filet bas 2px) portant la marque (point d'alimentation vert), les 7 destinations en onglets typographiques capitales (actif = accent + filet bas 2px), l'heure de dernière sync en readout mono et la commande OCCULT. **Pas de sidebar : l'espace appartient aux instruments.** Le `main` respire en 1rem 1.25rem 3rem.

Trois registres structurels :

1. **Instruments plein écran** (`/`, `/fire`) : une composition maîtresse par écran. Le PFD occupe le viewport (`min-height: calc(100vh - 46px - 4.5rem)`, max 1400px centré) : réservation haute en 3 zones (1fr auto 1fr), corps en `300px | 1fr | 300px` (échelle actifs | situation | échelle passifs, même échelle % des actifs), panneau d'annonciateurs en pied. Le ND de `/fire` : instrument de route + poste latéral 320px, projections dessous.
2. **Postes FMS denses** (`/transactions`, `/budget`, `/pro`, `/reglages`) : l'écran travaille en LARGEUR, scroll minimal. Grille `.fms-grid` `250px | minmax(0,1fr) | 330px` (chiffres | visualisations | listes ; `/pro` en 2 colonnes `280px | 1fr`). Le registre des transactions est un maître-détail `1fr | 340px` (liste bornée 64vh, inspecteur sticky), navigation aux flèches ↑/↓.
3. **Verdict-run** (mode tri de `/transactions`) : scène `1fr | 260px` — carte courante au centre (min 15rem), file en profondeur derrière (3 fantômes translatés/réduits), piles latérales qui croissent, clavier de CDU en pied (touches auto-fill `minmax(11rem, 1fr)`).

Rythme : 0.9rem entre instruments et dans les grilles ; 0.4–0.6rem dans les rangées et formulaires.

**Responsive** : bascule unique à 880px — le glareshield perd sa nav au profit d'une barre basse fixe (`tabbar`, icônes trait 1,5px + labels, items ≥ 48px, `safe-area-inset-bottom`), les grilles s'empilent en une colonne, l'inspecteur devient tiroir, la colonne `col-md` des tables disparaît, le tiroir passe en 100vw. Le PFD s'empile à 1050px (instrument central en premier, échelles basculées à l'horizontale). `pointer: coarse` impose 44px de hauteur minimale aux boutons, voyants et champs.

### Named Rules
**La Règle Instrument/Poste.** Une vue d'ensemble est un instrument plein écran — une seule composition, aucune pile de cartes empilées. Un écran de travail est un poste dense maître-détail. On ne mélange pas les deux registres sur un même écran.

**La Règle du Détail à la Demande.** Tout détail secondaire vit dans un tiroir latéral (annonciateur → soldes par compte, plan de vol → éditeur, transaction → règle) : l'instrument reste net, le détail coulisse.

## Elevation & Depth

Pas d'ombres portées de cartes : la profondeur est **en creux**, celle d'un panneau usiné. Un instrument est une plaque noire bordée (`1px solid bezel`) au biseau double en inset ; ses sous-zones descendent d'un niveau de surface (`instrument-2` pour champs et readouts, `instrument-3` pour la sélection). Les seules ombres portées appartiennent aux couches flottantes (tiroir, tooltip) et à la **lueur** des voyants allumés.

### Shadow Vocabulary
- **Biseau d'instrument** (`box-shadow: inset 0 0 0 1px #000000, inset 0 1px 0 1px rgba(236, 239, 243, 0.03)`) : bord + creux intérieur de toute plaque `.instr` et des états vides.
- **Ombre de tiroir** (`box-shadow: 0 12px 32px rgba(0, 0, 0, 0.65), 0 2px 8px rgba(0, 0, 0, 0.45)`) : le Drawer, seule surface qui flotte au-dessus du panneau (backdrop `rgba(0,0,0,0.55)`).
- **Ombre de tooltip** (`box-shadow: 0 4px 14px rgba(0, 0, 0, 0.5)`) : l'infobulle de graphe.
- **Lueur de voyant** (`box-shadow: 0 0 12px color-mix(in srgb, <teinte> 18–25%, transparent)`) : l'annonciateur allumé (10px sur la commande OCCULT pressée).
- **Anneau de focus de champ** (`box-shadow: 0 0 0 3px color-mix(in srgb, #46d17c 22%, transparent)`) : champ focalisé sur instrument.

### Named Rules
**La Règle de la Lueur Fonctionnelle.** Le glow n'existe que sur un voyant allumé — c'est de la lumière d'état, jamais un halo décoratif posé sur un titre ou une carte.

## Shapes

Coins droits d'avionique : les rayons sont minimes et hiérarchisés — 5px (`card`) pour les plaques d'instrument, 3px (`control`) pour boutons et champs, 2px (`lamp`) pour voyants, badges et `kbd`, 1–1.5px pour les marques de donnée (pastilles de catégorie carrées, barres, swatches). Aucune pilule, aucun cercle décoratif : la pastille de catégorie est un carré de 7px (`border-radius: 1px`), le remboursement un carré **creux** (bordure 2px `cat-reimbursement` — il réduit une dépense, il n'est pas un revenu), le point « à revoir » un carré ambre de 6px.

Le détail gravé, unique et discret : quatre **vis de coin** en pointe fine (radial-gradient 1.5px, `bezel-strong`) dans le biseau de chaque instrument — jamais de skeuomorphisme lourd. Les échelles du PFD sont des règles graduées (fond strié tous les 10 %) ; le ND parle en géométrie d'instrument : arc de compas gradué, triangle de position, étoile 4 pointes du waypoint, losanges et pointillés pour les routes alternatives.

### Named Rules
**La Règle des Coins Droits.** Rayon maximal 5px, et une marque de donnée est carrée (1px) — un rond décoratif est un corps étranger dans ce monde.

## Components

### Buttons
- **Character:** commandes fermes, feedback immédiat (150 ms), enfoncement physique (`translateY(1px)` à l'activation).
- **Shape:** coins droits (3px), B612 700 0.78125rem ; `btn-small` 0.71875rem.
- **Primary:** aplat `vert-actif`, encre `vert-encre` (encre-sur-aplat calibrée — jamais un lien vert posé sur le vert), padding 0.42rem 0.85rem. Hover : éclairci `color-mix(88 %, blanc)`. **Le vert plein n'appartient qu'à l'action principale.**
- **Ghost:** transparent, encre `ink`, bordure `hairline-strong`, graisse 400 ; hover fond `ink` à 5 %.
- **Danger / Danger-ghost:** aplat `rouge-alarme` (encre #160507) pour confirmer ; fantôme corail pour armer. Toute destruction se confirme en deux temps, dans le flux (« Supprimer ce plan de vol ? » + Confirmer/Annuler).
- **Disabled:** opacité 0.45, `cursor: not-allowed`.

### Annonciateur (voyant) — signature
Pastille rectangulaire à coins droits (2px), min 5.5rem × 2.6rem, capitales B612 0.6875rem espacées + sous-ligne mono : nom court en haut (BOURSO, CA, N26, REVOLUT, SWAN, REVUE, ÉNERGIE), état en petit (« À l'heure », « Retardée », « Interrompue », « INOP », compteur). Éteint : `lamp-off-bg` + `lamp-off-ink` (INOP reste lisible, 4,6:1). Allumé : fond sourd + texte teinté + liseré `color-mix` 40–45 % + lueur 12px — vert/ambre/rouge selon le Code Avionique. Au PFD, chaque voyant **ouvre son tiroir de détail** ; au boot ils s'allument en séquence (60 ms d'écart, stabilisés < 500 ms). Le module non installé est un voyant INOP digne, pas une excuse.

### Chips / Badges
- **Status-badge:** le vocabulaire du voyant en petit, inline dans les tables — capitales 0.6875rem, coins 2px, fond sourd/texte teinté/liseré 35 % (`ok`, `degraded`, `error`). Porte les badges d'honnêteté : « estimé », « non converti », « désynchronisé », « En attente ».
- **Entity-badge:** cartouche neutre (bordure `hairline-strong`, fond `ink` 7 %) pour « Pro » — une appartenance, pas un état.
- **Category-badge:** carré de couleur 7px + libellé texte toujours présent.
- **Tab-badge:** compteur mono sur fond ambre sourd (le nombre « à revoir »).

### Cards / Containers
- **Instrument (`.instr`):** plaque noire `instrument`, bordure 1px `bezel`, coins 5px, biseau double inset, vis de coin, padding 0.9rem 1.1rem 1rem. C'est LE conteneur — il n'existe pas de « carte » d'une autre nature.
- **Readout (cartouche):** bloc chiffre-clé des postes FMS — fond `instrument-2` en creux, bordure `hairline`, placard 0.65625rem + valeur mono 1.25rem + note 0.71875rem.
- **Banner:** bandeau plein-largeur (coins 5px) au vocabulaire des voyants (`ok`/`error`/`notice` ambre — la bannière Accounting de `/pro`).
- **Empty states:** toujours habités — le cadre de l'instrument avec sa géométrie fantôme (route pointillée `plan-4` + waypoint creux sur `/fire`), icône trait 22px, titre, prose ≤ 52ch, action. L'instrument attend son plan, il n'est pas éteint.

### Inputs / Fields
- **Style:** fond `instrument-2` en creux, bordure 1px `hairline-strong`, coins 3px, min-height 2.2rem (44px au toucher) ; nombres et dates en B612 Mono ; placeholder `ink-3` ; format attendu nommé à côté (`field-hint` mono « jj/mm/aaaa »).
- **Focus:** bordure `vert-actif` + anneau `color-mix` 22 % (pas d'outline navigateur).
- **Checkbox:** `accent-color` vert, 1rem.
- **Dans un tiroir ou un `rule-form`:** label 0.78125rem au-dessus, champ pleine largeur.

### Navigation
- **Glareshield (desktop):** onglets typographiques capitales 0.71875rem/700, encre secondaire → encre pleine au survol, actif = `panel-accent` + filet bas 2px. Heure de sync mono à droite (retard = ambre), commande OCCULT en style annonciateur (`aria-pressed`, état pressé = ambre sourd + lueur).
- **Tabbar (mobile ≤ 880px):** barre basse fixe, 7 items icône + label, ≥ 48px, actif = `panel-accent`.
- **Tabs / Segmented (rangée de touches FMS):** onglets capitales sans fond ; actif = traitement voyant vert (`lamp-grn-bg` + liseré). Le segmented (période, entité Perso/Pro) : conteneur bordé, options séparées par un filet, active en voyant vert.

### Tiroir (Drawer) — signature
Panneau latéral droit `min(440px, 94vw)` (100vw mobile), fond `instrument`, bordure gauche `bezel-strong`, ombre overlay, entrée 250 ms (translation 30px + fondu). Sémantique `role="dialog" aria-modal` complète : focus entrant à l'ouverture, **piégeage Tab cyclique**, Échap ferme, clic hors ferme, focus rendu au déclencheur. Tête placard + bouton Fermer sur filet. Tout détail à la demande y vit : annonciateur, plan de vol, règle, inspecteur mobile.

### NavDisplay — signature
L'instrument de route de `/fire` (SVG 700×380) : arc de compas gradué (graduations fines, aucune valeur inventée), triangle de position, route active **vert = parcouru / magenta = restant** (la longueur représente le trajet complet 0 → nombre FIRE), étoile 4 pointes du waypoint LIBERTÉ (creuse si non daté, « hors de portée (30 ans) »), plans alternatifs divergents en pointillé `plan-3` à ≥ 32° avec ETA mono sous leur pointe (jamais de collision d'étiquettes). Moment de l'écran : la route se trace (`pathLength`, 500 ms). Tout label vient des projections de l'API ; tout montant passe par `<Amount>`.

### Verdict-run (mode tri) — signature
Le staging du moment de l'app : UNE carte au centre (montant display, contrepartie, méta mono), la file en profondeur (fantômes translatés −7px/profondeur, échelle −2 %, opacité −25 %), les **piles latérales** qui croissent — compteur mono à pulsation (`scale(1.3)` → 1, 150 ms, rejouée à chaque verdict) + lattes physiques de 6px par verdict (plafonnées à 14, sans transition de layout). Le clavier de CDU : touches `1`–`9` = catégories les plus utilisées (stats réelles, « interne » exclu), `N` passer (sur la dernière carte, N termine proprement — une touche inerte est un mensonge d'interface), `R` règle pré-remplie, `U` dissocier, `Échap` en deux temps (vide le champ, puis termine). **Légende clavier toujours visible : aucun raccourci secret.** Touches nues uniquement — aucun raccourci ne double le navigateur. Verdicts optimistes en vol par transaction, rollback visible en cas d'échec : jamais un verdict silencieusement perdu.

### Charts (SVG maison, honnêtes)
- **LineChart:** trait fin 1.75px, une seule famille de teintes (imposées par l'appelant selon le Code Avionique, sinon rampe de série), grille hairline aux **jalons ronds** (pas d'axe 1/1,25/2/2,5/5×10ⁿ, jamais des quantiles bruts), labels d'axe mono 10px, points-astres (≤ 48 points), point terminal cerclé de surface. **Aire en dégradé UNIQUEMENT si le domaine croise zéro** (ancrée à y=0) — sinon aucune aire. `clampY` marque les points hors échelle d'un anneau creux, vraie valeur au tooltip + note « N points hors échelle (axe borné…) ». Crosshair aimanté à l'abscisse + tooltip (valeur d'abord, clé de série en TRAIT de 12×2px, pas en boîte) au survol, au toucher ET au clavier (flèches, Home/End, annonce `aria-live` polie — alimentée par le clavier seul). Résumé accessible en `aria-label` ; le tooltip n'est jamais le seul accès aux valeurs.
- **BarChart:** barres horizontales 6px `cyan-donnee`, comparaison en **barre fantôme** `fantome` — dès qu'un fantôme existe, la légende nomme l'encodage (« période courante / période précédente »). Déploiement étagé au viewport (scaleX pur, 50 ms d'écart plafonné, fallback 300 ms, jamais de phase repliée sous reduced-motion).
- **Gauge:** piste hairline + remplissage vert (transform seul) ; le pourcentage est relatif — visible sous occultation.

### Tables FMS
Denses, immobiles, chiffres mono alignés à droite (`.num`) : en-tête placard sur filet appuyé, rangées 0.42rem sur filets hairline, hover `ink` 5 % (seule vie autorisée), rangée sélectionnée `instrument-3` + filet vert inset 2px à gauche. Groupes en rangées-titres sans hover. Colonnes `col-md` masquées sur mobile.

### Occultation (sourdine) — signature
La commande OCCULT éclipse tous les montants d'un geste : « ••• » à **largeur stable** (3.2em, mono, non sélectionnable) — aucune fuite de grandeur, pas un flou CSS. Persiste (localStorage), actif dès le chargement, `aria-pressed` stable. Les axes-montants des graphes se masquent ; les grandeurs **relatives** (%, jauge, longueurs de barres, années restantes) restent lisibles. `CountUp` : la vraie valeur est servie aux lecteurs d'écran dès le premier rendu (le décompte animé est `aria-hidden`), reduced-motion = valeur finale immédiate.

### Motion (grammaire à 3 durées)
`--dur-1` 150 ms = feedback (hover, pulsation de pile, entrée de carte) ; `--dur-2` 250 ms = changement d'état (tiroir, fondus) ; `--dur-3` 500 ms = LE moment focal, un par écran — self-test du PFD (échelles qui se déploient, voyants en séquence), tracé de route du ND, déploiement des barres de `/budget`, glissement du tri. Easing unique `cubic-bezier(0.16, 1, 0.3, 1)`. Transform/opacity uniquement (jamais de layout animé) ; `backwards` pour les entrées. `prefers-reduced-motion: reduce` coupe TOUT (bloc global 0.01ms sur animations et transitions).

## Do's and Don'ts

### Do:
- **Do** poser tout contenu de donnée sur un instrument noir (`#05070a`, bordure `bezel`, biseau inset, vis de coin) — et ne calibrer les couleurs on-instrument qu'une fois : elles sont identiques jour et nuit.
- **Do** appliquer le Code Avionique à toute teinte vive : magenta = plan, vert = réel, cyan = donnée, ambre = attention, rouge = alarme seulement.
- **Do** mettre tout chiffre en B612 Mono et tout montant dans `<Amount>`/`<CountUp>` (tons fonctionnels, occultation « ••• » à largeur stable).
- **Do** router tout détail secondaire vers un tiroir (dialog modal, focus piégé, Échap, focus rendu) plutôt que d'épaissir l'écran.
- **Do** étiqueter l'incertitude avec les badges d'honnêteté : « estimé », « non converti », « désynchronisé », « (est.) », « hors échelle », mention Accounting en ambre sur `/pro`.
- **Do** donner un moment focal par écran (500 ms, transform/opacity, `backwards`) et couper tout mouvement sous `prefers-reduced-motion`.
- **Do** garantir 44px de cible sous `pointer: coarse`, 48px dans la tabbar, et des contrastes CALCULÉS (pas estimés) à chaque nouvelle couleur.
- **Do** afficher la légende de tout encodage (barre fantôme, séries multiples) et la légende clavier de tout mode à raccourcis.

### Don't:
- **Don't** empiler des cartes. Organiser chaque écran autour de son instrument principal ou de sa vue maître-détail.
- **Don't** utiliser le jargon aviation dans les libellés utilisateur : « waypoint LIBERTÉ » et « plan de vol » sont les SEULES licences, sur `/fire` et la réservation de destination du PFD. Le reste parle français financier clair.
- **Don't** poser de faux reflets vitre, textures photoréalistes ou aiguilles kitsch — le monde vit dans la forme, pas dans le pastiche.
- **Don't** peindre un montant négatif en rouge-alarme (corail `#f2808d`), ni employer le rouge hors alarme, ni une couleur de catégorie comme état.
- **Don't** animer une table, une largeur ou une hauteur : les tables sont immobiles, le mouvement est transform/opacity, et les barres n'ont jamais de phase repliée sous reduced-motion.
- **Don't** tracer une aire non ancrée à zéro, des jalons non ronds, ou masquer une valeur clampée : le hors-échelle se marque (anneau creux) et se dit (note + tooltip).
- **Don't** flouter les montants occultés (fuite de grandeur) ni faire varier la largeur du masque « ••• » (3.2em fixe).
- **Don't** poser un lien coloré sur un aplat de bouton (l'encre-sur-aplat est calibrée à part), ni un rayon > 5px, ni un rond décoratif là où le monde attend un carré.
