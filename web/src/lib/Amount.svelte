<!--
  Amount — TOUT montant affiché passe par ici : chiffres tabulaires, négatif
  rouge / positif vert (fonctionnels stricts), et sous sourdine « ••• » à
  largeur STABLE (aucune fuite de grandeur, pas un flou CSS).
-->
<script lang="ts">
  import { sourdine } from '$lib/sourdine';

  interface Props {
    /** value : montant DÉJÀ formaté (fr-FR) par l'appelant. */
    value: string;
    tone?: 'pos' | 'neg' | 'neutral';
  }

  let { value, tone = 'neutral' }: Props = $props();
</script>

{#if $sourdine}
  <span class="masked" role="img" aria-label="montant masqué">•••</span>
{:else}
  <span
    class="amount"
    class:amount-positive={tone === 'pos'}
    class:amount-negative={tone === 'neg'}>{value}</span
  >
{/if}
