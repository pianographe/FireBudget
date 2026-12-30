// periods.ts — calcul des bornes de période pour /budget (2026-08-06,
// timeframes multiples). Logique PURE (aucun accès réseau/DOM) : testée
// directement via `npm run test:periods` (node --test, cf. periods.test.ts).
//
// Piège évité : le budget calculait jusqu'ici ses bornes via
// `new Date(y, m, d).toISOString().slice(0, 10)` — .toISOString() convertit
// en UTC, ce qui DÉCALE la date d'un jour à minuit local dès que le fuseau du
// navigateur est en avance sur UTC (Europe/Paris : UTC+1 l'hiver, +2 l'été).
// toISODate() ci-dessous reste en heure locale de bout en bout.

export type Timeframe = 'month' | 'quarter' | 'year' | 'rolling12';

export interface Period {
  from: string; // YYYY-MM-DD, heure locale
  to: string;
  previousFrom: string; // borne équivalente précédente (mois-1, T-1, année-1, ou les 12 mois d'avant)
  previousTo: string;
  monthsInPeriod: number; // 1 pour un mois, 3 pour un trimestre, 12 pour une année/12M glissants
  label: string; // « Août 2026 », « T3 2026 », « 2026 », « 12 mois glissants »
}

/** toISODate : date locale « YYYY-MM-DD » — jamais de conversion UTC (cf.
 * commentaire d'en-tête). */
function toISODate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

/** fromAbsMonth : décompose un index de mois absolu (année*12 + mois 0-based)
 * en (année, mois 0-based) — fonctionne pour les index négatifs (Math.floor
 * gère correctement le passage de siècle/millénaire pour ce calcul). */
function fromAbsMonth(absMonth: number): { year: number; monthIndex0: number } {
  const year = Math.floor(absMonth / 12);
  const monthIndex0 = absMonth - year * 12;
  return { year, monthIndex0 };
}

function absMonth(year: number, monthIndex0: number): number {
  return year * 12 + monthIndex0;
}

/** monthRangeAbs : premier et dernier jour du mois désigné par un index
 * absolu. */
function monthRangeAbs(abs: number): { from: Date; to: Date } {
  const { year, monthIndex0 } = fromAbsMonth(abs);
  return { from: new Date(year, monthIndex0, 1), to: new Date(year, monthIndex0 + 1, 0) };
}

/** quarterRangeAbs : premier et dernier jour du trimestre CIVIL désigné par
 * un index de trimestre absolu (année*4 + trimestre 0-based, T1 = Jan-Mar). */
function quarterRangeAbs(absQuarter: number): { from: Date; to: Date } {
  const startAbsMonth = absQuarter * 3;
  const { from } = monthRangeAbs(startAbsMonth);
  const { to } = monthRangeAbs(startAbsMonth + 2);
  return { from, to };
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

function monthLabel(d: Date): string {
  return capitalize(d.toLocaleDateString('fr-FR', { month: 'long', year: 'numeric' }));
}

/** computePeriod : bornes de la période "timeframe" décalée de "offset"
 * unités par rapport à aujourd'hui (0 = période courante, négatif = passé),
 * plus la période ÉQUIVALENTE précédente pour la comparaison fantôme
 * (mois vs mois précédent, trimestre vs trimestre précédent, année vs
 * année précédente ; 12 mois glissants vs les 12 mois d'avant).
 *
 * "rolling12" ignore offset (toujours ancré à aujourd'hui, spec 2026-08-06 :
 * "sauf pour 12M glissants (ancré à aujourd'hui)") — l'appelant désactive la
 * navigation ‹ › pour ce timeframe.
 */
export function computePeriod(timeframe: Timeframe, offset: number, today: Date = new Date()): Period {
  const y = today.getFullYear();
  const m = today.getMonth();

  if (timeframe === 'rolling12') {
    // Fenêtre glissante : du 1er jour du mois il y a 11 mois pleins jusqu'à
    // aujourd'hui inclus. Précédente = les 12 mois immédiatement avant.
    const to = new Date(y, m, today.getDate());
    const from = new Date(y, m - 11, 1);
    const prevRangeEnd = monthRangeAbs(absMonth(y, m) - 12);
    const prevRangeStart = monthRangeAbs(absMonth(y, m) - 23);
    return {
      from: toISODate(from),
      to: toISODate(to),
      previousFrom: toISODate(prevRangeStart.from),
      previousTo: toISODate(prevRangeEnd.to),
      monthsInPeriod: 12,
      label: '12 mois glissants'
    };
  }

  if (timeframe === 'month') {
    const target = absMonth(y, m) + offset;
    const cur = monthRangeAbs(target);
    const prev = monthRangeAbs(target - 1);
    return {
      from: toISODate(cur.from),
      to: toISODate(cur.to),
      previousFrom: toISODate(prev.from),
      previousTo: toISODate(prev.to),
      monthsInPeriod: 1,
      label: monthLabel(cur.from)
    };
  }

  if (timeframe === 'quarter') {
    const currentAbsQuarter = Math.floor(absMonth(y, m) / 3);
    const targetAbsQuarter = currentAbsQuarter + offset;
    const cur = quarterRangeAbs(targetAbsQuarter);
    const prev = quarterRangeAbs(targetAbsQuarter - 1);
    const quarterIndex0 = ((targetAbsQuarter % 4) + 4) % 4; // 0..3
    return {
      from: toISODate(cur.from),
      to: toISODate(cur.to),
      previousFrom: toISODate(prev.from),
      previousTo: toISODate(prev.to),
      monthsInPeriod: 3,
      label: `T${quarterIndex0 + 1} ${cur.from.getFullYear()}`
    };
  }

  // timeframe === 'year'
  const targetYear = y + offset;
  return {
    from: toISODate(new Date(targetYear, 0, 1)),
    to: toISODate(new Date(targetYear, 11, 31)),
    previousFrom: toISODate(new Date(targetYear - 1, 0, 1)),
    previousTo: toISODate(new Date(targetYear - 1, 11, 31)),
    monthsInPeriod: 12,
    label: String(targetYear)
  };
}
