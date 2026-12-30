<!--
  Drawer — le tiroir latéral du cockpit : TOUT détail « à la demande »
  (annonciateur du PFD, préparation d'un plan de vol, règle depuis une
  transaction). Sémantique dialog, Échap ferme, clic hors ferme, le focus
  entre à l'ouverture et revient au déclencheur à la fermeture (le
  navigateur restaure le focus sur l'élément précédemment actif mémorisé).
-->
<script lang="ts">
  import { onMount } from 'svelte';
  import type { Snippet } from 'svelte';

  interface Props {
    title: string;
    onclose: () => void;
    children: Snippet;
  }

  let { title, onclose, children }: Props = $props();

  let panel = $state<HTMLElement | null>(null);
  let opener: Element | null = null;

  onMount(() => {
    opener = document.activeElement;
    panel?.focus();
    return () => {
      if (opener instanceof HTMLElement) opener.focus();
    };
  });

  /** Piégeage du focus (aria-modal l'exige) : Tab cycle à l'intérieur du
   * tiroir, jamais vers la page occultée derrière. */
  function trapTab(e: KeyboardEvent) {
    if (e.key !== 'Tab' || !panel) return;
    const focusables = panel.querySelectorAll<HTMLElement>(
      'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])'
    );
    if (focusables.length === 0) return;
    const first = focusables[0];
    const last = focusables[focusables.length - 1];
    const active = document.activeElement;
    if (e.shiftKey && (active === first || active === panel)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first.focus();
    }
  }

  function onKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      e.stopPropagation();
      onclose();
      return;
    }
    trapTab(e);
  }
</script>

<div class="drawer-backdrop" onclick={onclose} onkeydown={onKeydown} role="presentation"></div>
<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
<div
  class="drawer"
  role="dialog"
  aria-modal="true"
  aria-label={title}
  tabindex="-1"
  bind:this={panel}
  onkeydown={onKeydown}
>
  <div class="drawer-head">
    <h2>{title}</h2>
    <button type="button" class="btn-ghost btn-small" onclick={onclose}>Fermer</button>
  </div>
  {@render children()}
</div>
