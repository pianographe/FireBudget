<!--
  BarChart — barres horizontales dans la teinte de série unique (--chart-1),
  comparaison au mois précédent en barre fantôme claire (--chart-4),
  chiffres tabulaires. Sous sourdine, les valeurs (montants) deviennent
  « ••• » — les longueurs relatives des barres restent lisibles.
-->
<script lang="ts">
  import { sourdine } from '$lib/sourdine';

  export interface BarItem {
    label: string;
    value: number; // toujours positif (valeur absolue déjà appliquée par l'appelant) — pilote la longueur de la barre
    previousValue?: number; // mois précédent, pour comparaison (barre fantôme)
    /** valueLabel (2026-08-06, drill-down patrimoine) : texte affiché à droite
     * à la place de formatValue(value) — ex. « 12 340 € · 34 % » quand
     * l'appelant a besoin d'une part en % en plus du montant. Optionnel,
     * rétrocompatible (les barres de dépenses du budget continuent d'utiliser
     * formatValue seul). */
    valueLabel?: string;
  }

  interface Props {
    items: BarItem[];
    formatValue?: (v: number) => string;
  }

  let { items, formatValue = (v) => `${Math.round(v)} €` }: Props = $props();

  const maxValue = $derived(
    Math.max(1, ...items.map((i) => Math.max(i.value, i.previousValue ?? 0)))
  );

  /** hasComparison (revue 2026-08-06) : dès qu'une barre fantôme existe,
   * l'encodage est nommé à l'écran — une ligne de légende sobre, jamais un
   * code muet que seul l'auteur sait lire. */
  const hasComparison = $derived(items.some((i) => i.previousValue !== undefined));

  /** Déploiement étagé (rendition riche 2026-08-06) : les barres se
   * déploient à l'entrée dans le viewport — transform scaleX pur (la
   * largeur est posée statiquement, jamais animée). L'état par défaut
   * (sans JS / sans IntersectionObserver) reste ENTIÈREMENT VISIBLE :
   * "pre" (barres repliées) n'est posé que par l'action, au montage —
   * en états Svelte + class: (jamais classList : le compilateur
   * élaguerait les sélecteurs qu'il croit inutilisés).
   *
   * Garanties anti-gel (revue 2026-08-06 — barres vues à scaleX(0) sur
   * captures) : reduced-motion → "pre" n'est JAMAIS posé (aucune phase
   * repliée, même transitoire) ; timer de secours ~300 ms → l'état déployé
   * est atteint même si l'IntersectionObserver ne se déclenche jamais
   * (environnement de capture, animations gelées, iframe...). */
  let pre = $state(false);
  let deploy = $state(false);

  function reveal(node: HTMLElement) {
    if (typeof IntersectionObserver === 'undefined') return;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    pre = true;
    const arm = () => {
      deploy = true;
    };
    const fallback = setTimeout(arm, 300);
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          if (e.isIntersecting) {
            arm();
            io.disconnect();
          }
        }
      },
      { threshold: 0.2 }
    );
    io.observe(node);
    return {
      destroy: () => {
        clearTimeout(fallback);
        io.disconnect();
      }
    };
  }
</script>

<div class="bar-chart" class:pre class:deploy use:reveal>
  {#each items as item, i (item.label)}
    <div class="bar-row" style="--d: {Math.min(i, 8) * 50}ms">
      <span class="bar-label">{item.label}</span>
      <div class="bar-track">
        {#if item.previousValue !== undefined}
          <div class="bar-ghost" style="width: {(item.previousValue / maxValue) * 100}%"></div>
        {/if}
        <div class="bar-fill" style="width: {(item.value / maxValue) * 100}%"></div>
      </div>
      <span class="bar-value">
        {#if $sourdine}<span class="masked" role="img" aria-label="montant masqué">•••</span
          >{:else}{item.valueLabel ?? formatValue(item.value)}{/if}
      </span>
    </div>
  {/each}
</div>

{#if hasComparison}
  <ul class="bar-legend">
    <li><span class="bar-swatch current"></span>période courante</li>
    <li><span class="bar-swatch previous"></span>période précédente</li>
  </ul>
{/if}

<style>
  .bar-chart {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    margin-top: 0.5rem;
  }
  .bar-row {
    display: grid;
    /* Colonne label au contenu (plancher 9rem, plafond de sécurité) : plus
       de « Rémunération dirig… » tronqués. Colonne valeur en minmax (plancher
       6rem, contenu réel) : un valueLabel composé (montant + part en %, cf.
       drill-down patrimoine 2026-08-06) ne doit jamais se replier sur deux
       lignes — cf. .bar-value white-space: nowrap ci-dessous. */
    grid-template-columns: minmax(9rem, max-content) 1fr minmax(6rem, max-content);
    align-items: center;
    gap: 0.6rem;
  }
  .bar-label {
    font-size: 0.8125rem;
    color: var(--ink-2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 18rem;
  }
  .bar-track {
    position: relative;
    height: 6px;
    background: var(--fill-subtle);
    border-radius: 1.5px;
  }
  .bar-ghost {
    position: absolute;
    inset: 0 auto 0 0;
    height: 100%;
    background: var(--chart-4);
    border-radius: 1.5px;
  }
  .bar-fill {
    position: relative;
    height: 100%;
    border-radius: 1.5px;
    min-width: 2px;
    background: var(--chart-1);
  }

  /* Déploiement étagé (voir reveal() ci-dessus) : repliées tant que le
     conteneur n'est pas entré dans le viewport, puis chaque rangée se
     déploie avec 50 ms d'écart (plafonné), la barre fantôme un souffle
     après la pleine. Transform/opacity uniquement. */
  .bar-chart.pre .bar-fill,
  .bar-chart.pre .bar-ghost {
    transform: scaleX(0);
    transform-origin: left center;
  }

  .bar-chart.pre.deploy .bar-fill {
    animation: bar-deploy 480ms var(--ease-out) forwards;
    animation-delay: var(--d);
  }

  .bar-chart.pre.deploy .bar-ghost {
    animation: bar-deploy 480ms var(--ease-out) forwards;
    animation-delay: calc(var(--d) + 80ms);
  }

  @keyframes bar-deploy {
    to {
      transform: scaleX(1);
    }
  }
  .bar-value {
    font-size: 0.84375rem;
    font-variant-numeric: tabular-nums;
    text-align: right;
    color: var(--ink);
    white-space: nowrap;
  }

  /* Légende de comparaison : même vocabulaire que la légende de LineChart
     (clé en trait, pas en boîte), encre 2, une seule ligne sobre. */
  .bar-legend {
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

  .bar-legend li {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }

  .bar-swatch {
    width: 16px;
    height: 6px;
    border-radius: 1.5px;
    display: inline-block;
  }

  .bar-swatch.current {
    background: var(--chart-1);
  }

  .bar-swatch.previous {
    background: var(--chart-4);
  }

  /* Corridor mobile : le label passe sur deux lignes plutôt que d'écraser
     la barre. */
  @media (max-width: 880px) {
    .bar-row {
      grid-template-columns: minmax(7.5rem, 40%) 1fr minmax(5.5rem, max-content);
    }
    .bar-label {
      white-space: normal;
      line-height: 1.25;
      max-width: none;
    }
  }
</style>
