<!--
  CountUp — chiffre totem qui se compose à l'arrivée (≈700 ms, UNE fois par
  montage de page, rendition riche 2026-08-06). Chiffres tabulaires : le
  décompte ne fait jamais bouger la ligne. prefers-reduced-motion → valeur
  finale immédiate ; sourdine → « ••• » stable, aucune animation. La vraie
  valeur est lue par les lecteurs d'écran dès le premier rendu (le décompte
  animé est aria-hidden).
-->
<script lang="ts">
  import { onMount } from 'svelte';
  import { sourdine } from '$lib/sourdine';

  interface Props {
    /** value : montant numérique final (NaN toléré — affiché tel que formaté). */
    value: number;
    /** format : formateur fr-FR (ex. formatEUR de lib/format). */
    format: (v: number) => string;
    duration?: number;
  }

  let { value, format, duration = 700 }: Props = $props();

  let progress = $state(0);
  let settled = $state(false);

  onMount(() => {
    if (!Number.isFinite(value) || window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      settled = true;
      return;
    }
    let raf = 0;
    const start = performance.now();
    const tick = (t: number) => {
      const p = Math.min(1, (t - start) / duration);
      progress = 1 - Math.pow(1 - p, 3); // ease-out cubique
      if (p < 1) raf = requestAnimationFrame(tick);
      else settled = true;
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  });

  const shown = $derived(settled ? value : value * progress);
</script>

{#if $sourdine}
  <span class="masked" role="img" aria-label="montant masqué">•••</span>
{:else}
  <span class="visually-hidden">{format(value)}</span><span class="amount" aria-hidden="true"
    >{format(shown)}</span
  >
{/if}
