<script lang="ts">
  // B612 / B612 Mono : la fonte conçue par Airbus pour les écrans de
  // cockpit — le monde a sa fonte officielle. Latin 400/700, zéro CDN.
  import '@fontsource/b612/latin-400.css';
  import '@fontsource/b612/latin-700.css';
  import '@fontsource/b612-mono/latin-400.css';
  import '@fontsource/b612-mono/latin-700.css';
  import '../app.css';
  import { onMount } from 'svelte';
  import { page } from '$app/stores';
  import { sourdine } from '$lib/sourdine';
  import { fetchJobRuns, type JobRun } from '$lib/api';

  let { children } = $props();

  // Glareshield : les 7 destinations. Icônes trait 1,5 px pour la barre
  // basse mobile uniquement (le bandeau desktop est typographique).
  const nav = [
    { href: '/', label: 'Vue', icon: ['M3 10.5 12 3l9 7.5', 'M5 9.5V21h5v-6h4v6h5V9.5'] },
    {
      href: '/transactions/',
      label: 'Transactions',
      icon: ['m8 3-4 4 4 4', 'M4 7h16', 'm16 21 4-4-4-4', 'M20 17H4']
    },
    {
      href: '/budget/',
      label: 'Budget',
      icon: ['M21.21 15.89A10 10 0 1 1 8 2.83', 'M22 12A10 10 0 0 0 12 2v10z']
    },
    {
      href: '/pro/',
      label: 'Pro',
      icon: [
        'M3 9a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
        'M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2'
      ]
    },
    {
      href: '/fire/',
      label: 'FIRE',
      icon: ['M4 15s1-1 4-1 5 2 8 2 4-1 4-1V3s-1 1-4 1-5-2-8-2-4 1-4 1z', 'M4 22v-7']
    },
    { href: '/energie/', label: 'Énergie', icon: ['M13 2 3 14h9l-1 8 10-12h-9l1-8z'] },
    {
      href: '/reglages/',
      label: 'Réglages',
      icon: [
        'M20 7h-9',
        'M14 17H5',
        'M17 14a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
        'M7 4a3 3 0 1 0 0 6 3 3 0 0 0 0-6z'
      ]
    }
  ];

  function toggleSourdine() {
    sourdine.update((v) => !v);
  }

  // Heure de dernière synchronisation bancaire — readout du glareshield.
  let lastSync = $state<JobRun | null>(null);

  onMount(async () => {
    const res = await fetchJobRuns('bank_sync', 1);
    if (res.ok && res.data.length > 0) lastSync = res.data[0];
  });

  const syncLabel = $derived.by(() => {
    if (!lastSync) return null;
    const d = new Date(lastSync.started_at);
    if (Number.isNaN(d.getTime())) return null;
    const sameDay = new Date().toDateString() === d.toDateString();
    const hm = d.toLocaleTimeString('fr-FR', { hour: '2-digit', minute: '2-digit' });
    return sameDay ? hm : `${d.toLocaleDateString('fr-FR')} ${hm}`;
  });

  const syncLate = $derived.by(() => {
    if (!lastSync) return false;
    if (lastSync.status === 'error') return true;
    return Date.now() - new Date(lastSync.started_at).getTime() > 36 * 3600 * 1000;
  });
</script>

<div class="app">
  <header class="glareshield">
    <a href="/" class="brand">FireBudget</a>
    <nav class="gs-nav" aria-label="Navigation principale">
      {#each nav as item (item.href)}
        <a
          href={item.href}
          class="gs-item"
          aria-current={$page.url.pathname === item.href ? 'page' : undefined}
        >
          {item.label}
        </a>
      {/each}
    </nav>
    <div class="gs-right">
      {#if syncLabel}
        <span class="gs-sync" title="Dernière synchronisation bancaire">
          <span class:late={syncLate}>Sync {syncLabel}</span>
        </span>
      {/if}
      <!-- Occultation : masque tous les montants d'un geste (aria-pressed
           stable, largeur stable des « ••• »). -->
      <button type="button" class="mute-toggle" aria-pressed={$sourdine} onclick={toggleSourdine}>
        <span>Occult</span>
        <span class="visually-hidden">
          {$sourdine ? '— montants occultés' : '— montants visibles'}
        </span>
      </button>
    </div>
  </header>

  <main>
    {@render children()}
  </main>

  <nav class="tabbar" aria-label="Navigation principale (mobile)">
    {#each nav as item (item.href)}
      <a
        href={item.href}
        class="tabbar-item"
        aria-current={$page.url.pathname === item.href ? 'page' : undefined}
      >
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.5"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          {#each item.icon as d (d)}
            <path {d} />
          {/each}
        </svg>
        <span>{item.label}</span>
      </a>
    {/each}
  </nav>
</div>
