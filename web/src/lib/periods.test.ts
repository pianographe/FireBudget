// periods.test.ts — node:test natif (aucune dépendance ajoutée), cf.
// package.json "test:periods". Exécuté par `npm run test:periods` (pas par
// npm run build/check, qui restent svelte-check + vite build).
import { test } from 'node:test';
import assert from 'node:assert/strict';

import { compareProvisions, provisionLabels, toDecimal, toPercent, formatDelta } from './fiscalite.ts';
import { computePeriod } from './periods.ts';

// today ancré au 2026-08-06 (mercredi) pour toute la suite — comportement
// déterministe, indépendant du jour d'exécution.
const TODAY = new Date(2026, 7, 6); // 6 août 2026 (mois 0-based : 7 = août)

test('month: période courante = août 2026', () => {
  const p = computePeriod('month', 0, TODAY);
  assert.equal(p.from, '2026-08-01');
  assert.equal(p.to, '2026-08-31');
  assert.equal(p.previousFrom, '2026-07-01');
  assert.equal(p.previousTo, '2026-07-31');
  assert.equal(p.monthsInPeriod, 1);
  assert.equal(p.label, 'Août 2026');
});

test('month: offset -1 = juillet 2026, précédente = juin 2026', () => {
  const p = computePeriod('month', -1, TODAY);
  assert.equal(p.from, '2026-07-01');
  assert.equal(p.to, '2026-07-31');
  assert.equal(p.previousFrom, '2026-06-01');
  assert.equal(p.previousTo, '2026-06-30');
});

test('month: franchissement d\'année (offset -8 depuis août = décembre 2025)', () => {
  const p = computePeriod('month', -8, TODAY);
  assert.equal(p.from, '2025-12-01');
  assert.equal(p.to, '2025-12-31');
  assert.equal(p.previousFrom, '2025-11-01');
  assert.equal(p.previousTo, '2025-11-30');
});

test('quarter: août 2026 est dans T3 (juillet-septembre civil)', () => {
  const p = computePeriod('quarter', 0, TODAY);
  assert.equal(p.from, '2026-07-01');
  assert.equal(p.to, '2026-09-30');
  assert.equal(p.previousFrom, '2026-04-01'); // T2 : avril-juin
  assert.equal(p.previousTo, '2026-06-30');
  assert.equal(p.monthsInPeriod, 3);
  assert.equal(p.label, 'T3 2026');
});

test('quarter: T1 (offset -2 depuis T3) = janvier-mars, précédente = T4 2025', () => {
  const p = computePeriod('quarter', -2, TODAY);
  assert.equal(p.from, '2026-01-01');
  assert.equal(p.to, '2026-03-31');
  assert.equal(p.label, 'T1 2026');
  assert.equal(p.previousFrom, '2025-10-01'); // T4 2025 : octobre-décembre
  assert.equal(p.previousTo, '2025-12-31');
});

test('quarter: T4 2025 (offset -3 depuis T3 2026), franchissement d\'année', () => {
  const p = computePeriod('quarter', -3, TODAY);
  assert.equal(p.from, '2025-10-01');
  assert.equal(p.to, '2025-12-31');
  assert.equal(p.label, 'T4 2025');
  assert.equal(p.previousFrom, '2025-07-01'); // T3 2025
  assert.equal(p.previousTo, '2025-09-30');
});

test('year: 2026 courante, précédente = 2025', () => {
  const p = computePeriod('year', 0, TODAY);
  assert.equal(p.from, '2026-01-01');
  assert.equal(p.to, '2026-12-31');
  assert.equal(p.previousFrom, '2025-01-01');
  assert.equal(p.previousTo, '2025-12-31');
  assert.equal(p.monthsInPeriod, 12);
  assert.equal(p.label, '2026');
});

test('year: offset -1 = 2025', () => {
  const p = computePeriod('year', -1, TODAY);
  assert.equal(p.from, '2025-01-01');
  assert.equal(p.to, '2025-12-31');
  assert.equal(p.label, '2025');
});

test('rolling12: ancré à aujourd\'hui, ignore offset', () => {
  const p0 = computePeriod('rolling12', 0, TODAY);
  const pIgnored = computePeriod('rolling12', -3, TODAY);
  assert.deepEqual(p0, pIgnored); // offset sans effet, spec "ancré à aujourd'hui"
  assert.equal(p0.to, '2026-08-06'); // aujourd'hui inclus, jamais la fin du mois
  assert.equal(p0.from, '2025-09-01'); // 11 mois pleins avant + mois courant
  assert.equal(p0.monthsInPeriod, 12);
  assert.equal(p0.label, '12 mois glissants');
});

test('rolling12: la période précédente = les 12 mois immédiatement avant, sans trou ni recouvrement', () => {
  const p = computePeriod('rolling12', 0, TODAY);
  assert.equal(p.previousFrom, '2024-09-01');
  assert.equal(p.previousTo, '2025-08-31');
  // La fin de la période précédente est le jour AVANT le début de la
  // courante (2025-08-31 -> 2025-09-01) : aucun jour compté deux fois, aucun
  // jour oublié.
  const dayAfterPrevTo = new Date(2025, 7, 31);
  dayAfterPrevTo.setDate(dayAfterPrevTo.getDate() + 1);
  assert.equal(dayAfterPrevTo.getFullYear(), 2025);
  assert.equal(dayAfterPrevTo.getMonth(), 8); // septembre (0-based)
  assert.equal(dayAfterPrevTo.getDate(), 1);
});

test('month: dernier jour d\'un mois à 31 jours (borne "to" correcte pour janvier)', () => {
  const p = computePeriod('month', 0, new Date(2026, 0, 15)); // 15 janvier 2026
  assert.equal(p.from, '2026-01-01');
  assert.equal(p.to, '2026-01-31');
});

test('month: février année bissextile (2028) se termine le 29', () => {
  const p = computePeriod('month', 0, new Date(2028, 1, 10)); // 10 février 2028
  assert.equal(p.to, '2028-02-29');
});

test('month: février année non bissextile (2026) se termine le 28', () => {
  const p = computePeriod('month', 0, new Date(2026, 1, 10)); // 10 février 2026
  assert.equal(p.to, '2026-02-28');
});


test('provisions ouvertes avant les payées, puis par échéance dans chaque groupe', () => {
  const rows = [
    { status: 'paid', due_date: '2026-02-24' },
    { status: 'open', due_date: '2026-12-24' },
    { status: 'paid', due_date: '2026-01-24' },
    { status: 'open', due_date: '2026-03-24' }
  ] as const;
  assert.deepEqual([...rows].sort(compareProvisions), [rows[3], rows[1], rows[2], rows[0]]);
});

test('libellés des provisions fiscales', () => {
  assert.deepEqual(provisionLabels, {
    vat: 'TVA', csg: 'CSG et prélèvements sociaux', is: 'Impôt sur les sociétés',
    urssaf: 'URSSAF', cfe: 'CFE', other: 'Autre'
  });
});

test('taux fiscaux en pourcentage et en décimal', () => {
  for (const [decimal, percent] of [['0.097', '9.7'], ['0.20', '20'], ['0.00', '0'],
    ['1.00', '100'], ['0.00015', '0.015']]) {
    assert.equal(toPercent(decimal), percent);
    assert.equal(toDecimal(percent), decimal);
  }
  assert.equal(toDecimal('9,7'), '0.097');
});

test('écarts signés en euros, au centime près', () => {
  assert.equal(formatDelta('1.01'), '+1,01 €');
  assert.equal(formatDelta('-1'), '-1,00 €');
  assert.equal(formatDelta('0'), '0,00 €');
});

test('un taux négatif ou vide est invalide', () => {
  for (const convert of [toDecimal, toPercent]) {
    for (const value of ['-1', '', '  ']) assert.throws(() => convert(value), RangeError);
  }
});

test('écarts au demi-centime, arrondis en s’éloignant de zéro', () => {
  assert.equal(formatDelta('1.005'), '+1,01 €');
  assert.equal(formatDelta('-0.005'), '-0,01 €');
});
