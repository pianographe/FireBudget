<script lang="ts">
  // « /energie » = panneau INOP digne : le module n'est pas installé (V4,
  // croisement Linky/Tempo à venir). Un voyant éteint, pas une excuse.
</script>

<svelte:head>
  <title>Énergie — FireBudget</title>
</svelte:head>

<h1>Énergie</h1>

<section class="instr inop-panel" aria-label="Module énergie non installé">
  <span class="lamp inop-lamp" aria-hidden="true">
    ÉNERGIE
    <small>INOP</small>
  </span>
  <h2 class="inop-title">Module non installé</h2>
  <p class="inop-text">
    Le croisement finances × énergie du foyer (consommation Linky, jours Tempo, pilotage du
    chauffe-eau) arrive en V4. Ce poste s'allumera à l'installation — rien à faire ici
    d'ici là.
  </p>
</section>

<style>
  .inop-panel {
    max-width: 620px;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.7rem;
    padding: 2rem 1.8rem;
  }

  .inop-lamp {
    cursor: default;
  }

  .inop-title {
    margin: 0.4rem 0 0;
    font-size: 0.9375rem;
    font-weight: 700;
    letter-spacing: normal;
    text-transform: none;
    color: var(--ink);
  }

  .inop-text {
    margin: 0;
    color: var(--ink-2);
    max-width: 52ch;
  }
</style>
