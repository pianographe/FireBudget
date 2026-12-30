// Formats partagés — TOUT ce qui s'affiche parle fr-FR : dates au format
// 04/08/2026, montants localisés (code devise explicite hors EUR, ex.
// « 2 860,00 VND »), pluriels réels (jamais de « (s) » parenthésé).

/** formatEUR : montant EUR arrondi à l'euro (les décimales n'apportent rien
 * aux vues d'ensemble). */
export function formatEUR(v: string | number): string {
  const n = typeof v === 'string' ? parseFloat(v) : v;
  if (Number.isNaN(n)) return '—';
  return n.toLocaleString('fr-FR', { style: 'currency', currency: 'EUR', maximumFractionDigits: 0 });
}

/** formatMoney : montant dans sa devise — symbole pour l'EUR, code explicite
 * sinon (« 2 860,00 VND ») : une devise non convertie s'annonce, elle ne se
 * déguise pas en euros. */
export function formatMoney(v: string | number, currency: string): string {
  const n = typeof v === 'string' ? parseFloat(v) : v;
  if (Number.isNaN(n)) return '—';
  try {
    return n.toLocaleString('fr-FR', {
      style: 'currency',
      currency,
      currencyDisplay: currency === 'EUR' ? 'symbol' : 'code'
    });
  } catch {
    // Code devise inattendu côté API : montant localisé + code brut, jamais
    // une exception à l'écran.
    return `${n.toLocaleString('fr-FR')} ${currency}`;
  }
}

/** frDate : date seule (« 04/08/2026 ») depuis un ISO, avec ou sans heure. */
export function frDate(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso.includes('T') ? iso : iso + 'T00:00:00');
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleDateString('fr-FR');
}

/** frDateTime : date + heure (« 04/08/2026 03:30:12 »). */
export function frDateTime(iso?: string | null): string {
  if (!iso) return '—';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString('fr-FR');
}

/** plural : « 1 compte non converti », « 1 919 transactions à revoir » —
 * nombre localisé + forme accordée, à utiliser partout où un compte varie. */
export function plural(n: number, singular: string, pluralForm: string): string {
  return `${n.toLocaleString('fr-FR')} ${n > 1 ? pluralForm : singular}`;
}
