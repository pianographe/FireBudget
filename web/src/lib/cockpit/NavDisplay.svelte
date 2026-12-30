<!--
  NavDisplay — l'instrument de route de /fire : arc de compas, position
  actuelle (triangle), route vers le waypoint LIBERTÉ (étoile 4 pointes).
  La LONGUEUR de la route représente le trajet complet (0 → nombre FIRE) :
  la position se place à progression % — derrière elle le parcouru (vert =
  réel), devant elle le restant (magenta = plan). Les plans alternatifs
  divergent en pointillé magenta éteint, chacun vers son propre waypoint
  avec son ETA. Aucun chiffre inventé : tout label affiché vient des
  projections de l'API ; les montants passent par <Amount> (occultation).
  Moment de l'écran : la route se trace (pathLength, 500 ms).
-->
<script lang="ts">
  export interface NDAlternate {
    id: string;
    name: string;
    etaLabel: string; // « mars 2034 » ou « > 30 ans »
    reached: boolean;
  }

  interface Props {
    /** Nom du plan actif. */
    name: string;
    /** ETA du plan actif (« mars 2034 ») — null si non atteint sous 30 ans. */
    etaLabel: string | null;
    /** Progression 0–1 vers le nombre FIRE (position sur la route). */
    progression: number;
    alternates: NDAlternate[];
  }

  let { name, etaLabel, progression, alternates }: Props = $props();

  const W = 700;
  const H = 380;
  const startX = W / 2;
  const startY = 340; // départ du trajet (0 €)
  const wpY = 78; // waypoint LIBERTÉ
  const p = $derived(Math.max(0, Math.min(1, progression)));
  const shipY = $derived(startY - (startY - wpY) * p);

  // Arc de compas : centré sur la position, rayon fixe — graduations fines
  // (texture d'instrument, aucune valeur inventée dessus).
  const arcR = 250;

  function polar(cx: number, cy: number, r: number, deg: number): [number, number] {
    const rad = ((deg - 90) * Math.PI) / 180;
    return [cx + r * Math.cos(rad), cy + r * Math.sin(rad)];
  }

  const ticks = $derived.by(() => {
    const out: { x1: number; y1: number; x2: number; y2: number; major: boolean }[] = [];
    for (let a = -60; a <= 60; a += 10) {
      const major = a % 30 === 0;
      const [x1, y1] = polar(startX, shipY, arcR, a);
      const [x2, y2] = polar(startX, shipY, arcR - (major ? 14 : 8), a);
      out.push({ x1, y1, x2, y2, major });
    }
    return out;
  });

  const arcPath = $derived.by(() => {
    const [ax, ay] = polar(startX, shipY, arcR, -60);
    const [bx, by] = polar(startX, shipY, arcR, 60);
    return `M ${ax} ${ay} A ${arcR} ${arcR} 0 0 1 ${bx} ${by}`;
  });

  // Routes alternatives : divergent depuis la position. Angles ≥ 32° pour
  // laisser le waypoint actif et son étiquette seuls au sommet ; l'étiquette
  // de chaque alternative se pose SOUS sa pointe (jamais de collision).
  const altAngles = [-32, 32, -50, 50, -64, 64];

  const altRoutes = $derived(
    alternates.slice(0, 6).map((alt, i) => {
      const angle = altAngles[i];
      const [ex, ey] = polar(startX, shipY, arcR - 34, angle);
      return { ...alt, ex, ey, lx: ex, ly: ey + 20, anchor: angle < 0 ? 'end' : 'start' };
    })
  );
</script>

<div class="nd-scope">
  <svg viewBox="0 0 {W} {H}" class="nd-svg" aria-hidden="true">
    <!-- Arc de compas + graduations. -->
    <path d={arcPath} class="nd-arc" />
    {#each ticks as t, i (i)}
      <line x1={t.x1} y1={t.y1} x2={t.x2} y2={t.y2} class="nd-tick" class:major={t.major} />
    {/each}

    <!-- Routes alternatives (plans non actifs) : magenta éteint, pointillé. -->
    {#each altRoutes as alt (alt.id)}
      <line x1={startX} y1={shipY} x2={alt.ex} y2={alt.ey} class="nd-alt-route" />
      {#if alt.reached}
        <path
          d="M {alt.ex} {alt.ey - 6} L {alt.ex + 6} {alt.ey} L {alt.ex} {alt.ey + 6} L {alt.ex - 6} {alt.ey} Z"
          class="nd-alt-wp"
        />
      {:else}
        <circle cx={alt.ex} cy={alt.ey} r="5" class="nd-alt-open" />
      {/if}
      <text x={alt.lx} y={alt.ly} class="nd-alt-label" text-anchor={alt.anchor}>
        {alt.name} · {alt.etaLabel}
      </text>
    {/each}

    <!-- Route active : parcouru (vert = réel) puis restant (magenta = plan). -->
    {#if p > 0}
      <line x1={startX} y1={startY} x2={startX} y2={shipY} class="nd-flown" />
    {/if}
    <line x1={startX} y1={shipY} x2={startX} y2={wpY} class="nd-route" pathLength="1" />

    <!-- Waypoint LIBERTÉ : étoile 4 pointes. -->
    <path
      d="M {startX} {wpY - 11} L {startX + 3.5} {wpY - 3.5} L {startX + 11} {wpY} L {startX + 3.5} {wpY + 3.5} L {startX} {wpY + 11} L {startX - 3.5} {wpY + 3.5} L {startX - 11} {wpY} L {startX - 3.5} {wpY - 3.5} Z"
      class="nd-wp"
      class:unreached={!etaLabel}
    />
    <text x={startX + 18} y={wpY + 1} class="nd-wp-label">LIBERTÉ</text>
    {#if etaLabel}
      <text x={startX + 18} y={wpY + 17} class="nd-wp-eta">{etaLabel}</text>
    {:else}
      <text x={startX + 18} y={wpY + 17} class="nd-wp-eta">hors de portée (30 ans)</text>
    {/if}

    <!-- Position actuelle : le triangle. -->
    <path
      d="M {startX} {shipY - 9} L {startX + 8} {shipY + 8} L {startX} {shipY + 3} L {startX - 8} {shipY + 8} Z"
      class="nd-ship"
    />
    <text x={startX - 16} y={shipY + 4} class="nd-ship-label" text-anchor="end">{name}</text>
  </svg>
</div>

<style>
  .nd-scope {
    width: 100%;
  }

  .nd-svg {
    display: block;
    width: 100%;
    height: auto;
  }

  .nd-arc {
    fill: none;
    stroke: var(--hairline-strong);
    stroke-width: 1;
  }

  .nd-tick {
    stroke: var(--hairline-strong);
    stroke-width: 1;
  }

  .nd-tick.major {
    stroke: var(--ink-3);
  }

  .nd-flown {
    stroke: var(--actual);
    stroke-width: 2.5;
    stroke-linecap: round;
  }

  /* Le moment de /fire : la route se trace vers le waypoint. */
  .nd-route {
    stroke: var(--mag);
    stroke-width: 2.5;
    stroke-linecap: round;
    stroke-dasharray: 1 1;
    stroke-dashoffset: 1;
    animation: nd-draw var(--dur-3) var(--ease-out) 120ms forwards;
  }

  @keyframes nd-draw {
    to {
      stroke-dashoffset: 0;
    }
  }

  .nd-alt-route {
    stroke: var(--plan-3);
    stroke-width: 1.5;
    stroke-dasharray: 6 5;
    animation: fade-in var(--dur-2) var(--ease-out) 350ms backwards;
  }

  .nd-alt-wp {
    fill: none;
    stroke: var(--plan-3);
    stroke-width: 1.5;
  }

  .nd-alt-open {
    fill: none;
    stroke: var(--ink-3);
    stroke-width: 1.5;
    stroke-dasharray: 2 2;
  }

  .nd-alt-label {
    font-family: var(--font-mono);
    font-size: 11px;
    fill: var(--plan-1);
  }

  .nd-wp {
    fill: var(--mag);
  }

  .nd-wp.unreached {
    fill: none;
    stroke: var(--mag);
    stroke-width: 1.5;
  }

  .nd-wp-label {
    font-family: var(--font-ui);
    font-weight: 700;
    font-size: 12px;
    letter-spacing: 0.1em;
    fill: var(--mag);
  }

  .nd-wp-eta {
    font-family: var(--font-mono);
    font-size: 11px;
    fill: var(--ink-2);
  }

  .nd-ship {
    fill: var(--ink);
  }

  .nd-ship-label {
    font-family: var(--font-mono);
    font-size: 11px;
    fill: var(--ink-2);
  }

  @keyframes fade-in {
    from {
      opacity: 0;
    }
  }
</style>
