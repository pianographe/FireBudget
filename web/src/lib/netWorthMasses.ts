// netWorthMasses.ts — regroupement du patrimoine en grandes masses lisibles
// (2026-08-06, drill-down "/" sous le bloc Patrimoine net). Logique PURE
// (aucun accès réseau/DOM), testée via periods.test.ts sibling
// netWorthMasses.test.ts (node --test, npm run test:periods).
//
// Masses ACTIFS (ordre d'affichage fixe) :
//   Liquidités        — comptes kind=checking
//   Épargne           — comptes kind=savings + actifs kind=life_insurance
//   Placements        — actifs kind=pea|crypto
//   Immobilier        — actifs kind=real_estate
//   Autres actifs     — actifs kind=other (véhicules...) ET tout kind de
//                       compte/actif NON explicitement mappé ci-dessus
//                       (investment/loan/card côté comptes) : un repli
//                       défensif, pas une catégorie métier — sans lui, la
//                       somme des masses affichées pourrait diverger du total
//                       "Actifs" affiché juste au-dessus (assets_total), ce
//                       qui donnerait l'impression que de l'argent a disparu
//                       de l'écran. Aucun compte de ces kinds n'existe en
//                       prod aujourd'hui (seuls checking/savings sont
//                       synchronisés), ce repli est donc inerte tant que ça
//                       reste vrai.
//
// PASSIFS : une ligne par prêt nommé (jamais groupés — spec 2026-08-06 :
// "chaque prêt nommé avec son restant dû"), montant négatif.
//
// Le pourcentage de CHAQUE ligne (masse d'actif OU passif) est calculé sur le
// total ACTIFS (assets_total) — jamais sur le total passifs pour les lignes
// de passif (spec explicite : "les passifs en % du total actifs").

import type { AccountDetail, AssetDetail, EntityBreakdown } from './api';

export interface MassRow {
  label: string;
  amount: number; // positif pour une masse d'actif, négatif pour un passif
  pct: number; // % du total actifs (assets_total), toujours >= 0
}

export interface MassBreakdown {
  assetMasses: MassRow[]; // masses non nulles uniquement, ordre fixe ci-dessus
  liabilityRows: MassRow[]; // un prêt = une ligne, montant négatif
}

const ASSET_MASS_LABELS = ['Liquidités', 'Épargne', 'Placements', 'Immobilier', 'Autres actifs'] as const;

function accountMassLabel(kind: AccountDetail['kind']): (typeof ASSET_MASS_LABELS)[number] {
  switch (kind) {
    case 'checking':
      return 'Liquidités';
    case 'savings':
      return 'Épargne';
    default:
      // investment|loan|card, ou tout futur kind : cf. commentaire d'en-tête.
      return 'Autres actifs';
  }
}

function assetMassLabel(kind: AssetDetail['kind']): (typeof ASSET_MASS_LABELS)[number] {
  switch (kind) {
    case 'life_insurance':
      return 'Épargne';
    case 'pea':
    case 'crypto':
      return 'Placements';
    case 'real_estate':
      return 'Immobilier';
    default:
      // 'other' (véhicules...) ou tout futur kind : Autres actifs.
      return 'Autres actifs';
  }
}

/** cleanLoanLabel (revue 2026-08-06) : purge la référence bancaire d'un nom
 * de prêt — « Prêt immobilier (réf 10001000692…) » → « Prêt immobilier ».
 * Le nom propre suffit à l'écran ; la réf reste consultable dans /reglages.
 * La parenthèse doit contenir au moins un CHIFFRE (une vraie réf) — un
 * « (refinancement) » n'est jamais purgé. Repli défensif : si la purge vide
 * le libellé (nom qui ne serait QU'une réf), on garde le nom d'origine
 * plutôt qu'une ligne anonyme. */
export function cleanLoanLabel(name: string): string {
  const cleaned = name.replace(/\s*\(r[ée]f\.?[^)]*\d[^)]*\)/gi, '').trim();
  return cleaned || name;
}

export function computeMasses(breakdown: EntityBreakdown): MassBreakdown {
  const assetsTotal = parseFloat(breakdown.assets_total) || 0;
  const pctOfAssets = (amount: number): number => (assetsTotal > 0 ? (amount / assetsTotal) * 100 : 0);

  const buckets: Record<string, number> = Object.fromEntries(ASSET_MASS_LABELS.map((l) => [l, 0]));

  for (const acc of breakdown.accounts) {
    // Un compte non converti (devise sans taux BCE) n'a pas de valeur EUR
    // fiable — il reste hors des masses, exactement comme il reste hors
    // d'assets_total côté service networth (cf. Compute, toEUR).
    if (acc.unconverted) continue;
    const eur = parseFloat(acc.balance_eur) || 0;
    buckets[accountMassLabel(acc.kind)] += eur;
  }

  for (const a of breakdown.assets) {
    if (!a.value_eur) continue;
    const eur = parseFloat(a.value_eur) || 0;
    buckets[assetMassLabel(a.kind)] += eur;
  }

  const assetMasses: MassRow[] = ASSET_MASS_LABELS.map((label) => ({
    label,
    amount: buckets[label],
    pct: pctOfAssets(buckets[label])
  })).filter((row) => row.amount > 0);

  const liabilityRows: MassRow[] = breakdown.liabilities.map((l) => {
    const remaining = parseFloat(l.remaining_principal) || 0;
    return { label: cleanLoanLabel(l.name), amount: -remaining, pct: pctOfAssets(remaining) };
  });

  return { assetMasses, liabilityRows };
}
