<!--
  Gauge — barre de progression (progression FIRE) : piste hairline, portion
  parcourue dans l'accent. Le pourcentage est relatif : il reste visible
  sous sourdine.
-->
<script lang="ts">
  interface Props {
    /** ratio : 0 = départ, 1 = objectif atteint (peut dépasser 1). */
    ratio: number;
    label?: string;
  }

  let { ratio, label }: Props = $props();

  const clamped = $derived(Math.max(0, Math.min(1, ratio)));
  const percentLabel = $derived(`${Math.round(ratio * 100)} %`);
</script>

<div class="gauge">
  <div class="gauge-track" style="--c: {clamped}">
    <div class="gauge-fill"></div>
  </div>
  <div class="gauge-caption">
    <span class="gauge-percent">{percentLabel}</span>
    {#if label}<span class="gauge-label">{label}</span>{/if}
  </div>
</div>

<style>
  .gauge {
    width: 100%;
    padding: 0.4rem 0;
  }
  .gauge-track {
    position: relative;
    height: 6px;
    background: var(--fill-subtle);
    border-radius: 1.5px;
    overflow: hidden;
  }
  /* Remplissage piloté par transform uniquement (pas de layout animé).
     Démoté (revue 2026-08-06) : plus de tracé au montage — le moment
     unique de /fire est le tracé des trajectoires ; la jauge arrive posée
     et ne transitionne que sur changement de valeur (feedback). */
  .gauge-fill {
    position: absolute;
    inset: 0;
    background: var(--grn);
    border-radius: 1.5px;
    transform-origin: left center;
    transform: scaleX(var(--c));
    transition: transform 250ms var(--ease-out);
  }
  .gauge-caption {
    display: flex;
    align-items: baseline;
    gap: 0.55rem;
    margin-top: 0.5rem;
  }
  .gauge-percent {
    font-size: 1.125rem;
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    color: var(--ink);
  }
  .gauge-label {
    font-size: 0.8125rem;
    color: var(--ink-3);
  }
</style>
