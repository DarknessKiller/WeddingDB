<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import { goto } from '$app/navigation';
  import { addToast, getAuth, setAuth } from '#lib/stores/index.ts';
  import { clearGuestCache } from '#lib/stores/guestEvents.ts';
  import { removeQueue, removeKioskCache } from '#lib/offline/queue.ts';
  import { weddingId, setWeddingId } from '#lib/stores/weddingId.ts';
  import { listWeddings, createWedding, updateWedding, deleteWedding, type Wedding } from '#lib/api/weddings.ts';
  import Plus from 'lucide-svelte/icons/plus';
import Pencil from 'lucide-svelte/icons/pencil';
import Trash2 from 'lucide-svelte/icons/trash-2';
import X from 'lucide-svelte/icons/x';
import Calendar from 'lucide-svelte/icons/calendar';
import AlertCircle from 'lucide-svelte/icons/alert-circle';
import Check from 'lucide-svelte/icons/check';
import ChevronRight from 'lucide-svelte/icons/chevron-right';
  import dayjs from 'dayjs';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { validateToken } from '#lib/utils/auth.ts';
  import { parseWeddingDate } from '#lib/utils/date.ts';
  import { apiFetch } from '#lib/api/client.ts';

  let weddings = $state<Wedding[]>([]);
  let loading = $state(true);
  // A failed list request must not offer "Create Wedding" as if the list were empty.
  let loadError = $state('');
  let selecting = $state<string | null>(null);
  let auth = $state<ReturnType<typeof getAuth> | null>(null);
  let currentWeddingId = $state('');

  const unsubscribe = weddingId.subscribe(v => { currentWeddingId = v; });
  onDestroy(unsubscribe);

  let showModal = $state(false);
  function modal(node: HTMLDialogElement) {
    const opener = document.activeElement as HTMLElement | null;
    node.showModal();
    node.querySelector<HTMLInputElement>('input')?.focus();
    return { destroy() { node.close(); opener?.focus(); } };
  }
  let editingWedding = $state<Wedding | null>(null);
  let formName = $state('');
  let formDate = $state('');
  let saving = $state(false);

  onMount(async () => {
    if (!await validateToken()) return;
    auth = getAuth();
    await loadWeddings();
  });

  async function loadWeddings() {
    loading = true;
    try {
      weddings = await listWeddings();
      loadError = '';
    } catch (e: any) {
      loadError = e.message ?? 'Failed to load weddings';
      addToast(loadError, 'error');
    } finally { loading = false; }
  }

  async function selectWedding(w: Wedding) {
    if (selecting !== null) return;
    selecting = w.id;
    let targetUrl = '';
    try {
      const send = () => apiFetch('/api/auth/select-wedding', {
        method: 'POST',
        body: JSON.stringify({ weddingId: w.id, refreshToken: getAuth().refreshToken })
      });
      let res = await send();
      // apiFetch's refresh rotated the token this body carried; resend with the new one.
      if (res.status === 401) res = await send();
      if (!res.ok) {
        const err = await res.json().catch(() => ({ title: 'Failed to select wedding' }));
        addToast(err.title || 'Failed to select wedding', 'error');
        return;
      }
      const data = await res.json();
      const current = getAuth();
      setAuth(data.accessToken, current.refreshToken ?? '', current.role ?? '', current.name ?? '');
      setWeddingId(w.id);
      addToast(`Switched to ${w.name}`, 'success');
      targetUrl = `/${w.id}/dashboard`;
    } catch { addToast('Network error', 'error'); }
    finally {
      selecting = null;
      if (targetUrl) goto(targetUrl, { replaceState: true });
    }
  }

  function openCreate() {
    editingWedding = null;
    formName = '';
    formDate = dayjs().format('YYYY-MM-DD');
    showModal = true;
  }

  function openEdit(w: Wedding, e: Event) {
    e.stopPropagation();
    editingWedding = w;
    formName = w.name;
    formDate = w.date?.slice(0, 10) ?? '';
    showModal = true;
  }

  function closeModal() { showModal = false; editingWedding = null; }

  async function handleSave() {
    if (!formName || !formDate) return;
    saving = true;
    try {
      if (editingWedding) {
        await updateWedding(editingWedding.id, { name: formName, date: formDate });
        addToast('Wedding updated', 'success');
      } else {
        await createWedding({ name: formName, date: formDate });
        addToast('Wedding created', 'success');
      }
      closeModal();
      await loadWeddings();
    } catch (e: any) { addToast(e.message ?? 'Save failed', 'error'); }
    finally { saving = false; }
  }

  async function handleDelete(w: Wedding, e: Event) {
    e.stopPropagation();
    if (!confirm(`Delete wedding "${w.name}"? This cannot be undone.`)) return;
    try {
      await deleteWedding(w.id);
      weddings = weddings.filter(x => x.id !== w.id);
      // The remembered wedding is gone: reopening it would 404 every load.
      // Only this wedding's cache and queue go: other weddings on this device keep theirs.
      clearGuestCache(w.id);
      removeQueue(w.id);
      removeKioskCache(w.id);
      if (w.id === currentWeddingId) setWeddingId('');
      addToast(`${w.name} deleted`, 'info');
    } catch (e: any) { addToast(e.message ?? 'Delete failed', 'error'); }
  }
</script>

<svelte:head><title>Weddings – WeddingDB</title></svelte:head>

<div class="min-h-screen flex items-center justify-center px-4">
  <div class="w-full max-w-sm">
    <!-- Logo -->
    <div class="text-center mb-8">
      <div class="w-16 h-16 bg-deep-red rounded-2xl flex items-center justify-center mx-auto mb-4 shadow-lg">
        <span class="text-2xl font-bold text-white">W</span>
      </div>
      <h1 class="text-2xl font-bold text-gray-900">WeddingDB</h1>
      <p class="text-sm text-gray-500 mt-1">Select a wedding to manage</p>
    </div>

    <div class="bg-white/90 backdrop-blur-xl rounded-2xl shadow-sm border border-black/[0.06] p-6">
      {#if loading}
        <div class="space-y-3">
          {#each Array(3) as _}
            <div class="h-14 bg-gray-50 rounded-xl animate-pulse"></div>
          {/each}
        </div>
      {:else if loadError}
        <div class="text-center py-4">
          <AlertCircle class="w-10 h-10 text-red mx-auto mb-3" />
          <p class="text-sm font-medium text-red mb-1">Failed to load weddings</p>
          <p class="text-sm text-gray-500 mb-4">{loadError}</p>
          <button onclick={() => loadWeddings()}
            class="w-full px-4 py-2.5 bg-deep-red text-white rounded-xl text-sm font-semibold hover:bg-deep-red/90 transition-colors">
            Retry
          </button>
        </div>
      {:else if weddings.length === 0 && auth?.role === 'admin'}
        <div class="text-center py-4">
          <Calendar class="w-10 h-10 text-gray-300 mx-auto mb-3" />
          <p class="text-sm text-gray-500 mb-4">No weddings yet. Create your first wedding to get started.</p>
          <button onclick={openCreate}
            class="w-full px-4 py-2.5 bg-deep-red text-white rounded-xl text-sm font-semibold hover:bg-deep-red/90 transition-colors">
            Create Wedding
          </button>
        </div>
      {:else}
        <div class="space-y-2">
          {#each weddings as w (w.id)}
            {@const isSelected = w.id === currentWeddingId}
            <div class="group flex items-center gap-1">
              <button
                disabled={selecting !== null}
                onclick={() => selectWedding(w)}
                class="w-full flex items-center gap-3 p-3 rounded-xl border transition-all text-left {selecting !== null ? 'cursor-not-allowed opacity-50' : 'cursor-pointer'} {isSelected ? 'border-gold bg-gold-50/50' : 'border-gray-200 hover:border-deep-red hover:bg-red-50'}"
              >
                <div class="w-10 h-10 rounded-lg {isSelected ? 'bg-gold-50 border border-gold-200 text-gold' : 'bg-red-50 border border-red-100 text-red'} flex items-center justify-center flex-shrink-0">
                  {#if isSelected}
                    <Check class="w-5 h-5" />
                  {:else}
                    <Calendar class="w-5 h-5" />
                  {/if}
                </div>
                <div class="flex-1 min-w-0">
                  <div class="font-semibold text-gray-900 text-sm">{w.name}</div>
                  <div class="text-xs text-gray-500">{parseWeddingDate(w.date)?.toLocaleDateString() ?? 'No date'}</div>
                </div>
                {#if selecting === w.id}
                  <div class="w-4 h-4 border-2 border-deep-red/30 border-t-deep-red rounded-full animate-spin"></div>
                {:else if isSelected}
                  <span class="text-xs font-medium text-[var(--color-gold-ink)] bg-gold-50 px-2 py-0.5 rounded-full border border-gold-200">Active</span>
                {:else}
                  <ChevronRight class="w-4 h-4 text-gray-500 group-hover:text-deep-red transition-colors" />
                {/if}
              </button>
                {#if auth?.role === 'admin'}
                  <div class="flex items-center gap-1 ml-2  transition-opacity">
                    <button onclick={(e) => openEdit(w, e)} class="min-w-11 min-h-11 p-1.5 rounded-lg hover:bg-white/80 text-gray-500 hover:text-gray-600 transition-colors" aria-label="Edit">
                      <Pencil class="w-3.5 h-3.5" />
                    </button>
                    <button onclick={(e) => handleDelete(w, e)} class="min-w-11 min-h-11 p-1.5 rounded-lg hover:bg-red-50 text-gray-500 hover:text-red transition-colors" aria-label="Delete">
                      <Trash2 class="w-3.5 h-3.5" />
                    </button>
                  </div>
                {/if}
            </div>
          {/each}
        </div>

        {#if auth?.role === 'admin'}
          <button onclick={openCreate}
            class="w-full mt-3 px-4 py-2.5 border border-dashed border-gray-300 rounded-xl text-sm font-medium text-gray-500 hover:border-deep-red hover:text-deep-red hover:bg-red-50 transition-colors flex items-center justify-center gap-2">
            <Plus class="w-4 h-4" /> New Wedding
          </button>
        {/if}
      {/if}
    </div>
  </div>
</div>

<!-- Create/Edit Modal -->
{#if showModal}
  <dialog use:modal aria-labelledby="wedding-dialog-title" oncancel={closeModal} class="m-auto w-full max-w-md bg-transparent p-4 backdrop:bg-black/40">
    <div class="relative bg-white/95 backdrop-blur-xl rounded-2xl shadow-2xl w-full max-w-md overflow-hidden">
      <div class="flex items-center justify-between p-5 border-b border-gray-100">
        <h3 id="wedding-dialog-title" class="font-bold text-gray-900">{editingWedding ? 'Edit Wedding' : 'New Wedding'}</h3>
        <button aria-label="Close wedding dialog" onclick={closeModal} class="w-11 h-11 rounded-lg flex items-center justify-center hover:bg-gray-100 transition-colors">
          <X class="w-4 h-4 text-gray-500" />
        </button>
      </div>
      <div class="p-5 space-y-4">
        <div>
          <label for="wedding-name" class="text-sm font-semibold text-gray-700 mb-1.5 block">Wedding Name</label>
          <input id="wedding-name" type="text" bind:value={formName} maxlength={LIMITS.name} placeholder="e.g. John & Jane's Wedding"
            class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-gold focus:ring-2 focus:ring-gold/15 transition-all" />
        </div>
        <div>
          <label for="wedding-date" class="text-sm font-semibold text-gray-700 mb-1.5 block">Date</label>
          <input id="wedding-date" type="date" bind:value={formDate}
            class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-gold focus:ring-2 focus:ring-gold/15 transition-all" />
        </div>
      </div>
      <div class="flex gap-3 p-5 pt-0">
        <button onclick={handleSave} disabled={saving || !formName || !formDate}
          class="flex-1 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50">
          {saving ? 'Saving...' : editingWedding ? 'Save Changes' : 'Create Wedding'}
        </button>
        <button onclick={closeModal} class="px-5 py-2.5 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors">
          Cancel
        </button>
      </div>
    </div>
  </dialog>
{/if}
