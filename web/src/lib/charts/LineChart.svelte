<!--
  LineChart — courbe(s) SVG maison, généreuses et honnêtes (rendition riche
  2026-08-06, resserrée en revue le même jour) : une seule famille de teintes
  (--chart-1…4, du plein au clair), axes fins, grille hairline aux jalons
  ronds, chiffres tabulaires. Richesse SANS mensonge d'échelle :
  - aire en dégradé sous la série principale UNIQUEMENT si le domaine croise
    zéro (ancrée à y=0) — sinon pas d'aire du tout (une aire partant d'un
    plancher arbitraire est un lavis mensonger) ;
  - tracé animé au montage optionnel (prop draw — un seul moment par écran) ;
  - crosshair + tooltip au survol/toucher ET au clavier (flèches, annoncé en
    aria-live poli) ;
  - domaine Y clampable (prop clampY) face aux valeurs aberrantes : le point
    clampé est marqué « hors échelle » (anneau creux) et sa VRAIE valeur
    reste servie par le tooltip et le résumé accessible.
  Sous sourdine, les labels d'axe et les valeurs de tooltip (montants)
  deviennent « ••• » — la courbe reste lisible en relatif.
-->
<script lang="ts">
  import { sourdine } from '$lib/sourdine';

  export interface LinePoint {
    x: number; // position temporelle normalisée (ex. index, ou timestamp)
    y: number | null;
  }
  export interface LineSeries {
    label: string;
    points: LinePoint[];
    /** dashed : série en pointillés (ex. scénario non actif). */
    dashed?: boolean;
  }

  interface Props {
    series: LineSeries[];
    height?: number;
    /** formatY formate une valeur d'ordonnée pour l'axe (ex. "120 000 €"). */
    formatY?: (v: number) => string;
    formatX?: (v: number) => string;
    /** yIsAmount : les labels d'axe sont des montants → masqués sous sourdine.
     * false pour des pourcentages/ratios (relatifs, toujours visibles). */
    yIsAmount?: boolean;
    /** area : aire en dégradé sous la première série pleine — rendue
     * UNIQUEMENT si le domaine croise zéro (ancrage honnête). */
    area?: boolean;
    /** draw : tracé animé au montage. false = fondu simple (quand le moment
     * de l'écran appartient à un autre élément — contrat un-moment-par-écran). */
    draw?: boolean;
    /** clampY : borne le DOMAINE face aux valeurs aberrantes ; les points
     * clampés sont marqués « hors échelle », vraie valeur dans le tooltip. */
    clampY?: { min: number; max: number };
    /** colors : couleur par série, dans l'ordre — les conventions cockpit
     * (vert = réel, magenta = plan) sont posées par l'appelant. À défaut,
     * les tokens --chart-1…4. */
    colors?: string[];
  }

  let {
    series,
    height = 220,
    formatY = (v) => String(Math.round(v)),
    formatX = (v) => String(v),
    yIsAmount = true,
    area = true,
    draw = true,
    clampY,
    colors
  }: Props = $props();

  // Couleur de série : imposée par l'appelant (conventions cockpit), sinon
  // tokens --chart-1…4 — jamais une palette multicolore générée.
  const seriesColor = (i: number) => colors?.[i] ?? `var(--chart-${Math.min(i + 1, 4)})`;

  // Id unique par instance pour le dégradé d'aire (plusieurs charts par page).
  const uid = `lc-${Math.random().toString(36).slice(2, 8)}`;

  // Largeur RÉELLE du conteneur : le SVG se redessine à cette largeur
  // (1 unité = 1 px CSS) — les labels d'axe gardent leur taille lisible sur
  // téléphone au lieu d'être un scale du viewBox desktop.
  let measuredWidth = $state(0);
  const width = $derived(measuredWidth || 640);
  // left 68 : « 270 000 € » en B612 Mono 10 px tient sans rognage.
  const padding = { top: 12, right: 12, bottom: 12, left: 68 };
  const innerWidth = $derived(width - padding.left - padding.right);
  const innerHeight = $derived(height - padding.top - padding.bottom);

  /** Moins de jalons sur une piste étroite : ils restent ronds ET aérés. */
  const tickTarget = $derived(width < 480 ? 3 : 4);

  // Points effectifs : y clampé au domaine demandé (cy), vraie valeur
  // conservée (y) pour le tooltip et le résumé accessible.
  interface EffPoint {
    x: number;
    y: number; // valeur réelle
    cy: number; // valeur tracée (clampée au domaine)
    clamped: boolean;
    start: boolean;
  }

  const effSeries = $derived(
    series.map((s) => ({
      label: s.label,
      dashed: s.dashed,
      pts: s.points.flatMap((p, i): EffPoint[] => {
        if (p.y == null) return [];
        const cy = clampY ? Math.max(clampY.min, Math.min(clampY.max, p.y)) : p.y;
        return [{ x: p.x, y: p.y, cy, clamped: cy !== p.y, start: s.points[i - 1]?.y == null }];
      })
    }))
  );

  const allPoints = $derived(effSeries.flatMap((s) => s.pts));
  const clampedCount = $derived(allPoints.filter((p) => p.clamped).length);
  const xMin = $derived(allPoints.length ? Math.min(...allPoints.map((p) => p.x)) : 0);
  const xMax = $derived(allPoints.length ? Math.max(...allPoints.map((p) => p.x)) : 1);
  // Le domaine Y épouse les données TRACÉES (zéro n'est pas forcé) : une
  // courbe de patrimoine occupe le graphe, les jalons ronds restent honnêtes.
  const yMinRaw = $derived(allPoints.length ? Math.min(...allPoints.map((p) => p.cy)) : 0);
  const yMaxRaw = $derived(allPoints.length ? Math.max(...allPoints.map((p) => p.cy)) : 1);

  /** niceStep : pas d'axe arrondi à 1 / 1,25 / 2 / 2,5 / 5 × 10ⁿ — des
   * jalons ronds (0/25/50 %), jamais des quantiles bruts (76/42/9 %). */
  function niceStep(rough: number): number {
    const mag = Math.pow(10, Math.floor(Math.log10(rough)));
    const norm = rough / mag;
    if (norm <= 1) return mag;
    if (norm <= 1.25) return 1.25 * mag;
    if (norm <= 2) return 2 * mag;
    if (norm <= 2.5) return 2.5 * mag;
    if (norm <= 5) return 5 * mag;
    return 10 * mag;
  }

  /** ticks : jalons ronds englobant l'étendue des données — le domaine de
   * l'axe s'étend aux jalons, le tracé reste honnête à l'intérieur. */
  const ticks = $derived.by(() => {
    if (!(yMaxRaw > yMinRaw)) return [yMinRaw, yMinRaw + 1];
    const step = niceStep((yMaxRaw - yMinRaw) / tickTarget);
    const start = Math.floor(yMinRaw / step) * step;
    const out: number[] = [];
    for (let i = 0; start + i * step < yMaxRaw + step * 0.999; i++) {
      out.push(start + i * step);
    }
    return out.length >= 2 ? out : [start, start + step];
  });

  const yLo = $derived(ticks[0]);
  const yHi = $derived(ticks[ticks.length - 1]);

  function scaleX(x: number): number {
    const span = xMax - xMin || 1;
    return padding.left + ((x - xMin) / span) * innerWidth;
  }
  function scaleY(y: number): number {
    const span = yHi - yLo || 1;
    return padding.top + innerHeight - ((y - yLo) / span) * innerHeight;
  }

  function pathFor(pts: EffPoint[], baseY?: number): string {
    let firstX = 0;
    return pts.map((p, i) => {
      const x = scaleX(p.x);
      if (p.start) firstX = x;
      let part = (p.start ? 'M ' : 'L ') + x + ' ' + scaleY(p.cy);
      if (baseY != null && (i === pts.length - 1 || pts[i + 1].start)) {
        part += ' L ' + x + ' ' + baseY + ' L ' + firstX + ' ' + baseY + ' Z';
      }
      return part;
    }).join(' ');
  }

  // Aire sous la PREMIÈRE série pleine, UNIQUEMENT quand le domaine croise
  // zéro : la base de l'aire est y=0 (le lavis dit « au-dessus/au-dessous de
  // rien »). Quand zéro est hors domaine, une aire partirait d'un plancher
  // arbitraire — mensongère, donc absente.
  const areaSeriesIndex = $derived(
    area ? effSeries.findIndex((s) => !s.dashed && s.pts.length > 1) : -1
  );

  const areaPath = $derived.by(() => {
    if (areaSeriesIndex < 0) return null;
    if (!(yLo <= 0 && 0 <= yHi)) return null; // ancrage à zéro impossible
    const pts = effSeries[areaSeriesIndex].pts;
    return pathFor(pts, scaleY(0));
  });

  // Lignes de grille horizontales aux jalons ronds (hairlines) — jamais une
  // grille dense qui fait écran au tracé lui-même.
  const gridLines = $derived(ticks.map((v) => ({ y: v, py: scaleY(v) })));

  const axisHidden = $derived(yIsAmount && $sourdine);

  // --- Crosshair + tooltip (survol, toucher, clavier) -----------------------
  // Le lecteur vise une DATE, jamais un trait de 2 px : le crosshair s'aimante
  // à l'abscisse de données la plus proche et le tooltip liste TOUTES les
  // séries présentes à cette abscisse (valeur en premier, série ensuite).

  const xs = $derived([...new Set(allPoints.map((p) => p.x))].sort((a, b) => a - b));

  let hoverIdx = $state<number | null>(null);
  let svgEl = $state<SVGSVGElement | null>(null);
  // Annonce clavier (aria-live poli) : alimentée UNIQUEMENT par les flèches —
  // jamais par le pointeur (un survol annoncé en continu serait du bruit).
  let liveText = $state('');

  interface HoverRow {
    label: string;
    y: number; // valeur réelle (jamais la valeur clampée)
    cy: number; // position tracée
    clamped: boolean;
    color: string;
  }

  const hover = $derived.by(() => {
    if (hoverIdx === null || !xs.length) return null;
    const x = xs[Math.max(0, Math.min(hoverIdx, xs.length - 1))];
    const rows: HoverRow[] = [];
    effSeries.forEach((s, i) => {
      const pt = s.pts.find((p) => p.x === x);
      if (pt)
        rows.push({ label: s.label, y: pt.y, cy: pt.cy, clamped: pt.clamped, color: seriesColor(i) });
    });
    if (!rows.length) return null;
    return { x, px: scaleX(x), rows };
  });

  function tipValue(r: HoverRow): string {
    if (axisHidden) return '•••';
    return r.clamped ? `${formatY(r.y)} (hors échelle)` : formatY(r.y);
  }

  function pointToIndex(clientX: number): number | null {
    if (!svgEl || !xs.length) return null;
    const rect = svgEl.getBoundingClientRect();
    const px = ((clientX - rect.left) / rect.width) * width;
    let best = 0;
    let bestD = Infinity;
    for (let i = 0; i < xs.length; i++) {
      const d = Math.abs(scaleX(xs[i]) - px);
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    }
    return best;
  }

  function onPointerMove(e: PointerEvent) {
    hoverIdx = pointToIndex(e.clientX);
  }

  function onPointerLeave() {
    hoverIdx = null;
  }

  function announceCurrent() {
    if (!hover) return;
    const vals = hover.rows.map((r) => `${r.label} ${tipValue(r)}`).join(', ');
    liveText = `${formatX(hover.x)} : ${vals}`;
  }

  function onKeyDown(e: KeyboardEvent) {
    if (!xs.length) return;
    const last = xs.length - 1;
    let next: number | null = null;
    if (e.key === 'ArrowRight') next = hoverIdx === null ? last : Math.min(last, hoverIdx + 1);
    else if (e.key === 'ArrowLeft') next = hoverIdx === null ? last : Math.max(0, hoverIdx - 1);
    else if (e.key === 'Home') next = 0;
    else if (e.key === 'End') next = last;
    else if (e.key === 'Escape') {
      hoverIdx = null;
      liveText = '';
      return;
    } else {
      return;
    }
    e.preventDefault();
    hoverIdx = next;
    announceCurrent();
  }

  function onBlur() {
    hoverIdx = null;
    liveText = '';
  }

  /** Résumé accessible : dernière valeur RÉELLE de chaque série (masquée
   * sous sourdine quand c'est un montant — même règle que l'axe). */
  const ariaSummary = $derived.by(() => {
    const parts = effSeries
      .filter((s) => s.pts.length > 0)
      .map((s) => {
        const lastPt = s.pts[s.pts.length - 1];
        const v = axisHidden ? 'montant masqué' : formatY(lastPt.y);
        return `${s.label} : ${v} (${formatX(lastPt.x)})`;
      });
    return `Courbe. ${parts.join(' ; ')}. Flèches gauche et droite pour parcourir les valeurs.`;
  });
</script>

<!-- Widget de lecture assumé (pattern crosshair clavier) : le wrapper porte
     tabindex + flèches, un résumé aria-label et une région aria-live polie ;
     le tooltip n'est JAMAIS le seul accès aux valeurs (axes visibles +
     résumé accessible). -->
<!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
<div
  class="chart-wrap"
  bind:clientWidth={measuredWidth}
  role="img"
  aria-label={ariaSummary}
  tabindex="0"
  onpointermove={onPointerMove}
  onpointerleave={onPointerLeave}
  onkeydown={onKeyDown}
  onblur={onBlur}
>
  <svg viewBox="0 0 {width} {height}" class="chart-line" aria-hidden="true" bind:this={svgEl}>
    <defs>
      <linearGradient id="{uid}-area" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" style="stop-color: {areaSeriesIndex >= 0 ? seriesColor(areaSeriesIndex) : 'transparent'}; stop-opacity: 0.16" />
        <stop offset="1" style="stop-color: {areaSeriesIndex >= 0 ? seriesColor(areaSeriesIndex) : 'transparent'}; stop-opacity: 0" />
      </linearGradient>
    </defs>

    {#each gridLines as g (g.py)}
      <line x1={padding.left} x2={width - padding.right} y1={g.py} y2={g.py} class="grid-line" />
      {#if !axisHidden}
        <text
          x={padding.left - 8}
          y={g.py}
          class="axis-label"
          text-anchor="end"
          dominant-baseline="middle">{formatY(g.y)}</text
        >
      {/if}
    {/each}

    {#if areaPath}
      <path d={areaPath} class="area" fill="url(#{uid}-area)" />
    {/if}

    {#each effSeries as s, i (s.label)}
      {#if s.dashed}
        <path
          d={pathFor(s.pts)}
          class="line dashed"
          style="stroke: {seriesColor(i)}; animation-delay: {120 * i}ms"
        />
      {:else}
        <!-- Points-astres : chaque donnée est un petit astre sur la
             trajectoire (série pleine, densité raisonnable seulement —
             au-delà, les points feraient un trait épais mensonger). -->
        {#if s.pts.length > 1 && s.pts.length <= 48}
          {#each s.pts as dp (dp.x)}
            <circle
              cx={scaleX(dp.x)}
              cy={scaleY(dp.cy)}
              r="2"
              class="data-dot"
              style="fill: {seriesColor(i)}"
            />
          {/each}
        {/if}
        <path
          d={pathFor(s.pts)}
          pathLength="1"
          class="line"
          class:line-draw={draw}
          class:line-fade={!draw}
          style="stroke: {seriesColor(i)}; animation-delay: {120 * i}ms"
        />
        {#if s.pts.length > 0}
          {@const lastPt = s.pts[s.pts.length - 1]}
          <circle
            cx={scaleX(lastPt.x)}
            cy={scaleY(lastPt.cy)}
            r="4"
            class="end-dot"
            style="fill: {seriesColor(i)}"
          />
        {/if}
      {/if}
      <!-- Points hors échelle : anneau creux à la borne — le marqueur dit
           « la vraie valeur dépasse », le tooltip la donne. -->
      {#each s.pts.filter((p) => p.clamped) as cp (cp.x)}
        <circle
          cx={scaleX(cp.x)}
          cy={scaleY(cp.cy)}
          r="3.5"
          class="clamp-dot"
          style="stroke: {seriesColor(i)}"
        />
      {/each}
    {/each}

    {#if hover}
      <line
        x1={hover.px}
        x2={hover.px}
        y1={padding.top}
        y2={height - padding.bottom}
        class="crosshair"
      />
      {#each hover.rows as r (r.label)}
        <circle cx={hover.px} cy={scaleY(r.cy)} r="4" class="hover-dot" style="fill: {r.color}" />
      {/each}
    {/if}
  </svg>

  {#if hover}
    <div
      class="chart-tip"
      class:flip={hover.px > width * 0.62}
      style="left: {(hover.px / width) * 100}%"
    >
      <span class="tip-x">{formatX(hover.x)}</span>
      {#each hover.rows as r (r.label)}
        <span class="tip-row">
          <span class="tip-key" style="--sw: {r.color}"></span>
          <strong class="tip-val">{tipValue(r)}</strong>
          {#if series.length > 1}<span class="tip-label">{r.label}</span>{/if}
        </span>
      {/each}
    </div>
  {/if}

  <span class="visually-hidden" aria-live="polite">{liveText}</span>
</div>

{#if clampedCount > 0 && !axisHidden}
  <p class="clamp-note">
    {clampedCount > 1 ? `${clampedCount} points hors échelle` : '1 point hors échelle'}
    (axe borné {formatY(clampY?.min ?? yLo)} à {formatY(clampY?.max ?? yHi)}) — valeur réelle au
    survol.
  </p>
{/if}

{#if series.length > 1}
  <ul class="chart-legend">
    {#each series as s, i (s.label)}
      <li>
        <span class="swatch" class:dashed={s.dashed} style="--sw: {seriesColor(i)}"></span>{s.label}
      </li>
    {/each}
  </ul>
{/if}

<style>
  .chart-wrap {
    position: relative;
    width: 100%;
    touch-action: pan-y;
  }
  .chart-line {
    width: 100%;
    height: auto;
    display: block;
  }
  .grid-line {
    stroke: var(--hairline);
    stroke-width: 1;
  }
  .axis-label {
    font-size: 10px;
    fill: var(--ink-3);
    font-variant-numeric: tabular-nums;
  }
  /* Trajectoire au trait fin — la courbe est une orbite, pas un ruban. */
  .line {
    fill: none;
    stroke-width: 1.75;
    stroke-linejoin: round;
    stroke-linecap: round;
  }

  /* Point-astre : la donnée posée sur sa trajectoire. */
  .data-dot {
    opacity: 0.9;
    animation: chart-fade 300ms var(--ease-out) 450ms backwards;
  }
  .line.dashed {
    stroke-dasharray: 5 4;
    animation: chart-fade 400ms var(--ease-out) backwards;
  }
  /* Tracé au montage : pathLength=1 → un seul dash de la longueur du chemin,
     l'offset se résorbe (propriété de peinture, pas de layout). */
  .line-draw {
    stroke-dasharray: 1 1;
    stroke-dashoffset: 1;
    animation: line-draw 700ms var(--ease-out) forwards;
  }
  @keyframes line-draw {
    to {
      stroke-dashoffset: 0;
    }
  }
  /* Fondu simple : quand le moment de l'écran appartient à autre chose. */
  .line-fade {
    animation: chart-fade 400ms var(--ease-out) backwards;
  }
  .area {
    animation: chart-fade 500ms var(--ease-out) 250ms backwards;
  }
  /* Point terminal : cerclé de surface (2 px) pour rester lisible sur le
     tracé — le marqueur du « où on en est ». */
  .end-dot {
    stroke: var(--instr);
    stroke-width: 2;
    animation: chart-fade 300ms var(--ease-out) 550ms backwards;
  }
  @keyframes chart-fade {
    from {
      opacity: 0;
    }
  }
  /* Hors échelle : anneau creux (fond surface) à la borne du domaine. */
  .clamp-dot {
    fill: var(--instr);
    stroke-width: 2;
  }
  .crosshair {
    stroke: var(--hairline-strong);
    stroke-width: 1;
  }
  .hover-dot {
    stroke: var(--instr);
    stroke-width: 2;
  }
  .chart-tip {
    position: absolute;
    top: 6px;
    transform: translateX(10px);
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    padding: 0.45rem 0.65rem;
    background: var(--instr);
    border: 1px solid var(--hairline-strong);
    border-radius: var(--radius);
    box-shadow: var(--shadow-tip);
    font-size: 0.75rem;
    pointer-events: none;
    white-space: nowrap;
    z-index: 5;
  }
  .chart-tip.flip {
    transform: translateX(calc(-100% - 10px));
  }
  .tip-x {
    color: var(--ink-3);
    font-weight: 500;
    font-variant-numeric: tabular-nums;
  }
  .tip-row {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  /* Clé de série en TRAIT (pas en boîte) : à cette densité, la boîte pleine
     est de l'encre de donnée qui fait un travail de label. */
  .tip-key {
    width: 12px;
    height: 2px;
    border-radius: 1px;
    background: var(--sw);
    flex-shrink: 0;
  }
  .tip-val {
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    color: var(--ink);
  }
  .tip-label {
    color: var(--ink-2);
  }
  .clamp-note {
    margin: 0.45rem 0 0;
    font-size: 0.75rem;
    color: var(--ink-3);
  }
  .chart-legend {
    display: flex;
    flex-wrap: wrap;
    gap: 0.9rem;
    list-style: none;
    margin: 0.6rem 0 0;
    padding: 0;
    font-size: 0.75rem;
    font-weight: 500;
    color: var(--ink-2);
  }
  .chart-legend li {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .swatch {
    width: 16px;
    height: 3px;
    border-radius: 1.5px;
    background: var(--sw);
    display: inline-block;
  }
  .swatch.dashed {
    background: repeating-linear-gradient(to right, var(--sw) 0 4px, transparent 4px 7px);
  }
</style>
