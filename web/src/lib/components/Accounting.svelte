<script lang="ts">
  import Amount from '$lib/Amount.svelte';
  import { importAccounting, type AccountingImport, type ProSummary } from '$lib/api';
  import { formatDelta } from '$lib/fiscalite';
  import { formatMoney, frDate } from '$lib/format';
  import { sourdine } from '$lib/sourdine';

  let { summary, reload }: { summary: ProSummary; reload: () => Promise<boolean> } = $props();
  const snapshot = $derived(summary.accounting);
  const metrics: Record<string, string> = {
    ca_ht: 'CA HT', bnc: 'BNC', ik: 'Indemnités kilométriques', balance: 'Solde', vat_due: 'TVA due'
  };
  const messages = {
    created: 'Import enregistré.',
    replaced: 'Import du même jour remplacé.',
    unchanged: 'Déjà importé, rien à changer.'
  };
  const example = $derived<AccountingImport>({
    extracted_at: `${summary.year}-01-31`,
    balance_cents: 0, vat_due_cents: 0, csg_n_cents: 0, csg_n1_cents: 0,
    bnc_cents: 0, ik_cents: 0, monthly_revenue_ht: [{ month: `${summary.year}-01`, cents: 0 }]
  });
  let input = $state('');
  let busy = $state(false);
  let error = $state('');
  let message = $state('');

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    error = message = '';
    try {
      JSON.parse(input);
    } catch {
      error = 'Le texte collé ne respecte pas le format JSON.';
      return;
    }
    busy = true;
    const res = await importAccounting(input);
    if (res.ok) {
      message = messages[res.data.status];
      input = '';
      if (!(await reload())) error = "Les chiffres n'ont pas pu être actualisés. Recharge la page.";
    } else error = res.error;
    busy = false;
  }
</script>

<section class="instr">
  <h2>Chiffres du comptable</h2>
  {#if snapshot}
    <strong>Chiffres du comptable du {frDate(snapshot.extracted_at)}</strong>
    <div class="figures">
      <span>Solde <Amount value={formatMoney(snapshot.balance, 'EUR')} /></span>
      <span>TVA due <Amount value={formatMoney(snapshot.vat_due, 'EUR')} /></span>
      <span>CSG de l’année (N) <Amount value={formatMoney(snapshot.csg_n, 'EUR')} /></span>
      <span>CSG de l’année précédente (N-1) <Amount value={formatMoney(snapshot.csg_n1, 'EUR')} /></span>
      <span>BNC <Amount value={formatMoney(snapshot.bnc, 'EUR')} /></span>
      <span>Indemnités kilométriques <Amount value={formatMoney(snapshot.ik, 'EUR')} /></span>
    </div>
    <div class="scroll">
      <table class="data-table">
        <thead>
          <tr>
            <th>Indicateur</th>
            <th class="num">FireBudget</th>
            <th class="num">Comptable</th>
            <th class="num">Écart (estimation moins comptable)</th>
          </tr>
        </thead>
        <tbody>
          {#each summary.ecarts as row (row.metric)}
            <tr>
              <td>{metrics[row.metric] ?? row.metric}</td>
              <td class="num"><Amount value={formatMoney(row.fire, 'EUR')} /></td>
              <td class="num"><Amount value={formatMoney(row.accounting, 'EUR')} /></td>
              <td class="num" class:attention={!$sourdine && Math.abs(Number(row.delta)) > 1}>
                <Amount value={formatDelta(row.delta)} />
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {:else}
    <p>Aucun import.</p>
  {/if}

  {#if $sourdine}
    <p>Pour coller les chiffres du comptable, désactive le mode discret.</p>
  {:else}
    <form onsubmit={submit}>
      <label for="accounting">Colle les données du comptable au format JSON, avec les montants en centimes.</label>
      <details>
        <summary>Voir le format attendu</summary>
        <pre>{JSON.stringify(example, null, 2)}</pre>
      </details>
      <textarea id="accounting" rows="6" spellcheck="false" bind:value={input} disabled={busy}></textarea>
      <button disabled={busy || !input.trim()}>{busy ? 'Import en cours…' : 'Importer'}</button>
    </form>
  {/if}
  {#if error}<p class="banner error" role="alert">{error}</p>{/if}
  {#if message}<p role="status">{message}</p>{/if}
</section>

<style>
  .figures {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 17rem), 1fr));
    gap: 0.55rem;
    margin: 0.9rem 0;
    color: var(--ink-2);
  }
  .attention :global(.amount) { color: var(--amb); }
  .scroll, pre { overflow-x: auto; }
  summary { cursor: pointer; color: var(--ink-2); }
  form { margin-top: 1rem; }
  textarea {
    display: block;
    margin: 0.55rem 0;
    width: 100%;
    resize: vertical;
    background: var(--instr-2);
    color: var(--ink);
    border: 1px solid var(--hairline-strong);
    border-radius: 3px;
    font-family: var(--font-mono);
    padding: 0.55rem;
  }
</style>
