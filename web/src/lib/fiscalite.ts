import type { TaxProvision } from './api';

export const provisionLabels: Record<TaxProvision['kind'], string> = {
  vat: 'TVA',
  csg: 'CSG et prélèvements sociaux',
  is: 'Impôt sur les sociétés',
  urssaf: 'URSSAF',
  cfe: 'CFE',
  other: 'Autre'
};

type ProvisionOrder = Pick<TaxProvision, 'status' | 'due_date'>;

export function compareProvisions(a: ProvisionOrder, b: ProvisionOrder): number {
  if (a.status !== b.status) return a.status === 'open' ? -1 : 1;
  return a.due_date.localeCompare(b.due_date);
}

// Décaler la virgule sans introduire d'arrondi binaire dans les taux envoyés à l'API.
function rateParts(value: string): string[] {
  const clean = value.trim().replace(',', '.');
  if (!/^\d+(?:\.\d+)?$/.test(clean)) throw new RangeError('Taux invalide');
  return clean.split('.');
}

export function toPercent(decimal: string): string {
  const [whole, fraction = ''] = rateParts(decimal);
  const digits = fraction.padEnd(2, '0');
  const rest = digits.slice(2).replace(/0+$/, '');
  return String(Number(whole + digits.slice(0, 2))) + (rest ? '.' + rest : '');
}

export function toDecimal(percent: string): string {
  const [whole, fraction = ''] = rateParts(percent);
  const digits = whole.padStart(3, '0');
  return Number(digits.slice(0, -2)) + '.' + digits.slice(-2) + fraction.replace(/0+$/, '');
}

const signedEuro = new Intl.NumberFormat('fr-FR', {
  style: 'currency', currency: 'EUR', signDisplay: 'exceptZero'
});

export function formatDelta(delta: string): string {
  return signedEuro.format(Number(delta));
}
