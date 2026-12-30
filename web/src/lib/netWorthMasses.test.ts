// netWorthMasses.test.ts — node:test natif, cf. package.json "test:periods"
// (le même script exécute les deux fichiers *.test.ts de lib/).
import { test } from 'node:test';
import assert from 'node:assert/strict';

import { cleanLoanLabel, computeMasses } from './netWorthMasses.ts';
import type { AccountDetail, AssetDetail, EntityBreakdown, LiabilityDetail } from './api.ts';

/** closeTo : comparaison flottante tolérante (parseFloat + division en
 * pourcentage accumulent des erreurs d'arrondi IEEE 754 sans signification
 * métier — ex. 55.00000000000001 au lieu de 55). */
function closeTo(actual: number, expected: number, epsilon = 1e-9): void {
  assert.ok(Math.abs(actual - expected) < epsilon, `${actual} n'est pas proche de ${expected}`);
}

function account(overrides: Partial<AccountDetail>): AccountDetail {
  return {
    account_id: 'acc-' + Math.random(),
    name: 'Compte',
    currency: 'EUR',
    balance: '0',
    balance_eur: '0',
    unconverted: false,
    last_balance_date: '2026-08-06',
    kind: 'checking',
    ...overrides
  };
}

function asset(overrides: Partial<AssetDetail>): AssetDetail {
  return {
    asset_id: 'asset-' + Math.random(),
    name: 'Actif',
    currency: 'EUR',
    is_liquid: false,
    value: '0',
    value_eur: '0',
    kind: 'other',
    ...overrides
  };
}

function liability(overrides: Partial<LiabilityDetail>): LiabilityDetail {
  return { liability_id: 'liab-' + Math.random(), name: 'Prêt', remaining_principal: '0', ...overrides };
}

function breakdown(overrides: Partial<EntityBreakdown>): EntityBreakdown {
  return {
    assets_total: '0',
    liabilities_total: '0',
    net: '0',
    accounts: [],
    assets: [],
    liabilities: [],
    unconverted_count: 0,
    ...overrides
  };
}

test('checking -> Liquidités, savings -> Épargne', () => {
  const b = breakdown({
    assets_total: '15000.00',
    accounts: [
      account({ kind: 'checking', balance_eur: '5000.00' }),
      account({ kind: 'savings', balance_eur: '10000.00' })
    ]
  });
  const { assetMasses } = computeMasses(b);
  const liquidites = assetMasses.find((m) => m.label === 'Liquidités');
  const epargne = assetMasses.find((m) => m.label === 'Épargne');
  assert.equal(liquidites?.amount, 5000);
  assert.equal(liquidites?.pct, (5000 / 15000) * 100);
  assert.equal(epargne?.amount, 10000);
});

test('life_insurance rejoint Épargne (avec les comptes savings)', () => {
  const b = breakdown({
    assets_total: '20000.00',
    accounts: [account({ kind: 'savings', balance_eur: '10000.00' })],
    assets: [asset({ kind: 'life_insurance', value_eur: '10000.00' })]
  });
  const { assetMasses } = computeMasses(b);
  const epargne = assetMasses.find((m) => m.label === 'Épargne');
  assert.equal(epargne?.amount, 20000); // 10000 (savings) + 10000 (life_insurance) fusionnés
});

test('pea et crypto rejoignent tous deux Placements', () => {
  const b = breakdown({
    assets_total: '9000.00',
    assets: [asset({ kind: 'pea', value_eur: '6000.00' }), asset({ kind: 'crypto', value_eur: '3000.00' })]
  });
  const { assetMasses } = computeMasses(b);
  const placements = assetMasses.find((m) => m.label === 'Placements');
  assert.equal(placements?.amount, 9000);
});

test('real_estate -> Immobilier, other -> Autres actifs, kind de compte non mappé -> Autres actifs', () => {
  const b = breakdown({
    assets_total: '250000.00',
    accounts: [account({ kind: 'investment', balance_eur: '5000.00' })], // kind non explicitement mappé
    assets: [
      asset({ kind: 'real_estate', value_eur: '200000.00' }),
      asset({ kind: 'other', value_eur: '45000.00' }) // véhicule
    ]
  });
  const { assetMasses } = computeMasses(b);
  const immobilier = assetMasses.find((m) => m.label === 'Immobilier');
  const autres = assetMasses.find((m) => m.label === 'Autres actifs');
  assert.equal(immobilier?.amount, 200000);
  // Autres actifs = 45000 (véhicule) + 5000 (compte investment, repli défensif)
  assert.equal(autres?.amount, 50000);
});

test('une masse à 0€ est absente de la liste (jamais de ligne vide)', () => {
  const b = breakdown({
    assets_total: '5000.00',
    accounts: [account({ kind: 'checking', balance_eur: '5000.00' })]
  });
  const { assetMasses } = computeMasses(b);
  assert.equal(assetMasses.length, 1);
  assert.equal(assetMasses[0].label, 'Liquidités');
});

test('compte non converti exclu des masses (comme du total assets_total)', () => {
  const b = breakdown({
    assets_total: '1000.00',
    accounts: [
      account({ kind: 'checking', balance_eur: '1000.00' }),
      account({ kind: 'checking', unconverted: true, balance_eur: '' })
    ]
  });
  const { assetMasses } = computeMasses(b);
  const liquidites = assetMasses.find((m) => m.label === 'Liquidités');
  assert.equal(liquidites?.amount, 1000); // le compte non converti n'ajoute rien
});

test('chaque prêt = une ligne nommée, montant négatif, % du total ACTIFS (pas du total passifs)', () => {
  const b = breakdown({
    assets_total: '100000.00',
    liabilities_total: '60000.00',
    liabilities: [
      liability({ name: 'Prêt immobilier', remaining_principal: '55000.00' }),
      liability({ name: 'Prêt voiture', remaining_principal: '5000.00' })
    ]
  });
  const { liabilityRows } = computeMasses(b);
  assert.equal(liabilityRows.length, 2);
  const immo = liabilityRows.find((r) => r.label === 'Prêt immobilier');
  const voiture = liabilityRows.find((r) => r.label === 'Prêt voiture');
  assert.equal(immo?.amount, -55000);
  closeTo(immo?.pct ?? NaN, 55); // 55000 / 100000 * 100, PAS / 60000
  assert.equal(voiture?.amount, -5000);
  closeTo(voiture?.pct ?? NaN, 5); // 5000 / 100000 * 100
});

test('label de prêt : la référence bancaire « (réf …) » est purgée à l\'affichage', () => {
  const b = breakdown({
    assets_total: '100000.00',
    liabilities: [liability({ name: 'Prêt immobilier (réf 00000000001TEST)', remaining_principal: '55000.00' })]
  });
  const { liabilityRows } = computeMasses(b);
  assert.equal(liabilityRows[0].label, 'Prêt immobilier');
  // Repli défensif : un nom qui ne serait QU'une réf reste affiché tel quel.
  assert.equal(cleanLoanLabel('(réf 123)'), '(réf 123)');
  // Variantes usuelles : « ref. », casse mêlée, réf en milieu de chaîne.
  assert.equal(cleanLoanLabel('Prêt travaux (Ref. ABC-42) BoursoBank'), 'Prêt travaux BoursoBank');
});

test('assets_total = 0 : pas de division par zéro, pct = 0', () => {
  const b = breakdown({
    assets_total: '0.00',
    liabilities: [liability({ name: 'Prêt', remaining_principal: '1000.00' })]
  });
  const { liabilityRows } = computeMasses(b);
  assert.equal(liabilityRows[0].pct, 0);
});
