<script lang="ts">
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { getLayout } from '#lib/api/layout.ts';
  import { listTables } from '#lib/api/tables.ts';
  import { addToast, selectedGuest, isDrawerOpen, weddingTables } from '#lib/stores/index.ts';
  import { guestList, guestLoadState, tablesRevision } from '#lib/stores/guestEvents.ts';
  import Badge from '#lib/components/ui/Badge.svelte';
  import { getInitials, cn } from '#lib/utils/index.ts';
  import { formatPartySize } from '#lib/utils/seat.ts';
  import Search from 'lucide-svelte/icons/search';
import CheckCircle2 from 'lucide-svelte/icons/check-circle-2';
  import { page } from '$app/state';
  import { goto } from '$app/navigation';
  import type { Guest, HallElement } from '#lib/types/index.ts';
  import { rankGuests } from '#lib/utils/guestSearch.ts';
  import { tableName } from '#lib/utils/tableName.ts';
  import HallMap from '#lib/components/seating/HallMap.svelte';

  let wid = $derived(page.params.wid ?? '');
  let query = $state('');

  // Live table store: a rename or a new table elsewhere must show here too.
  let tables = $derived($weddingTables.wid === wid ? $weddingTables.tables : []);
  // An empty list that failed to load must not read as "no tables yet".
  let tablesFailed = $derived($weddingTables.wid === wid && $weddingTables.failed === true);
  let allGuests = $state<Guest[]>([]);
  let elements = $state<HallElement[]>([]);
  let hallWidth = $state(860);
  let hallHeight = $state(1000);
  let dataLoading = $state(true);
  let errored = $state(false);
  // Once the layout has loaded, a failed refresh must not replace the map.
  let layoutLoaded = $state(false);
  let highlightTableId = $state<string | null>(null);
  let showResults = $state(false);
  let sortCol = $state<string>('name');
  let sortDir = $state<'asc' | 'desc'>('asc');

  // Keep allGuests in sync with the SSE-backed store.
  $effect(() => {
    allGuests = $guestList;
  });

  async function retryTables() {
    try {
      weddingTables.set({ wid, tables: await listTables(wid), failed: false });
    } catch (e: any) {
      addToast(e?.message ?? 'Tables could not load', 'error');
    }
  }

  function toggleSort(col: string) {
    if (sortCol === col) sortDir = sortDir === 'asc' ? 'desc' : 'asc';
    else { sortCol = col; sortDir = 'asc'; }
  }

  let sortedGuests = $derived.by(() => {
    const r = [...allGuests];
    r.sort((a, b) => {
      let av: string | number, bv: string | number;
      switch (sortCol) {
        case 'name': av = a.name; bv = b.name; break;
        case 'rsvp': av = a.rsvp; bv = b.rsvp; break;
        case 'pax': av = a.pax; bv = b.pax; break;
        case 'checkedIn': av = a.checkedIn ? 1 : 0; bv = b.checkedIn ? 1 : 0; break;
        default: av = a.name; bv = b.name;
      }
      const cmp = av < bv ? -1 : av > bv ? 1 : 0;
      return sortDir === 'asc' ? cmp : -cmp;
    });
    return r;
  });

  // Infinite scroll: rows render in steps of PAGE as the sentinel comes into view.
  const PAGE = 50;
  let visible = $state(PAGE);
  let displayGuests = $derived(sortedGuests.slice(0, visible));
  $effect(() => { sortCol; sortDir; visible = PAGE; });

  function loadMoreOnView(node: HTMLElement, _shown: number) {
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) visible += PAGE;
    });
    io.observe(node);
    return {
      update() { io.unobserve(node); io.observe(node); },
      destroy: () => io.disconnect()
    };
  }

  // The route can change without remounting this page; reload for the new wid.
  $effect(() => {
    if (!wid) return;
    elements = [];
    errored = false;
    layoutLoaded = false;
    dataLoading = true;
    void init(wid);
  });

  // A table element change elsewhere must reload the hall layout.
  let lastTablesRev: number | undefined;
  $effect(() => {
    const rev = $tablesRevision;
    if (lastTablesRev === undefined) lastTablesRev = rev;
    else if (rev > lastTablesRev) {
      lastTablesRev = rev;
      if (wid) void init(wid);
    }
  });

  async function init(forWid: string) {
    try {
      // Guest list is already seeded by the layout via SSE store.
      // Only fetch tables and layout here.
      const layout = await getLayout(forWid);
      if (forWid !== wid) return;
      layoutLoaded = true;
      if (layout) {
        elements = layout.elements;
        hallWidth = layout.hallWidth;
        hallHeight = layout.hallHeight;
      }
    } catch {
      if (forWid !== wid) return;
      errored = !layoutLoaded;
      addToast('Failed to load data', 'error');
    } finally {
      if (forWid === wid) dataLoading = false;
    }
  }


  // Derived, so a guest update re-ranks without reopening a dismissed list.
  let results = $derived(query.trim() ? rankGuests(allGuests, query.trim()) : []);

  function openGuest(guest: Guest) {
    $selectedGuest = guest;
    $isDrawerOpen = true;
    highlightTableId = guest.tableId;
    showResults = false;
  }

  function handleTableClick(id: string) {
    highlightTableId = highlightTableId === id ? null : id;
  }

  // Build tableGuests for HallMap
  let tableGuests = $derived.by(() => {
    const obj: Record<string, Guest[]> = {};
    for (const g of allGuests) {
      if (g.tableId === null) continue;
      const key = String(g.tableId);
      if (!obj[key]) obj[key] = [];
      obj[key].push(g);
    }
    return obj;
  });

  // Use store guest for map highlighting, fallback to local highlightTableId
  let highlightedTableId = $derived($selectedGuest?.tableId ?? highlightTableId);
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Search` : 'Search – WeddingDB'}</title></svelte:head>


{#if dataLoading}
  <div class="flex items-center justify-center h-full">
    <div class="text-center text-gray-500">
      <div class="w-8 h-8 border-2 border-red/30 border-t-red rounded-full animate-spin mx-auto mb-3"></div>
      <p class="text-sm">Loading check-in data...</p>
    </div>
  </div>
{:else}
<!-- svelte-ignore a11y_no_static_element_interactions -->
<!-- svelte-ignore a11y_click_events_have_key_events -->
<div
  class="flex flex-col h-full"
  onclick={(e) => {
    const target = e.target as HTMLElement;
    if (!target.closest('[data-search-area]')) {
      showResults = false;
    }
  }}
>

  <h1 class="sr-only">Search</h1>
  <!-- Search Toolbar -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <div data-search-area class="relative bg-white/90 backdrop-blur-xl border-b border-black/[0.06] px-4 py-3 z-30 flex-shrink-0" onclick={(e) => e.stopPropagation()}>
    <div class="relative max-w-xl mx-auto">
      <Search class="absolute left-4 top-1/2 -translate-y-1/2 w-5 h-5 text-gray-500 pointer-events-none" />
      <!-- svelte-ignore a11y_autofocus -->
      <input
        type="text"
        placeholder="Search by name..."
        aria-label="Search guests by name"
        bind:value={query}
        oninput={() => { showResults = query.trim().length > 0; }}
        onfocus={() => { if (query.trim()) showResults = true; }}
        class="w-full pl-12 pr-11 py-3.5 bg-white/80 rounded-2xl text-base border border-black/[0.06] focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all placeholder-gray-500 min-h-[48px] shadow-sm"
        autofocus
      />
    </div>

    <!-- Search Results Dropdown -->
    {#if showResults && query.trim().length > 0}
      <div class="absolute top-full left-0 right-0 mt-2 max-w-xl mx-auto bg-white/95 backdrop-blur-xl rounded-xl shadow-xl border border-black/[0.06] overflow-hidden max-h-[60vh] overflow-y-auto z-50">
        {#if results.length > 0}
          {#each results.slice(0, 10) as guest (guest.id)}
            <button
              class="w-full flex items-center gap-3 px-4 py-3 hover:bg-gray-50 transition-colors text-left border-b border-gray-100 last:border-0"
              onclick={() => openGuest(guest)}
            >
              <div class={cn(
                "w-10 h-10 rounded-full flex items-center justify-center text-sm font-bold flex-shrink-0",
                guest.checkedIn ? "bg-emerald-50 text-emerald-700 border-2 border-emerald-300" :
                guest.isVip ? "bg-gold-50 text-gold-ink border-2 border-gold-300" :
                "bg-red-50 text-red border-2 border-red-200"
              )}>
                {getInitials(guest.name)}
              </div>
              <div class="flex-1 min-w-0">
                <div class="flex items-center gap-1.5">
                  {#if guest.isVip}<span class="text-gold text-xs">★</span>{/if}
                  <span class="font-semibold text-sm text-gray-900 truncate">{guest.name}</span>
                </div>
                <div class="flex items-center gap-2 text-xs text-gray-500">
                  <span>{tableName(guest.tableId, tables, 'Seating is updating')}</span>
                  <span>•</span>
                  <span>{formatPartySize(guest.pax)}</span>
                </div>
              </div>
              <Badge status={guest.rsvp} />
              {#if guest.checkedIn}
                <span class="inline-flex items-center gap-1 px-2 py-0.5 bg-emerald-50 text-emerald-700 rounded-full text-xs font-semibold border border-emerald-200 flex-shrink-0">
                  <CheckCircle2 class="w-3 h-3 text-emerald-700" aria-label="Checked in" role="img" />
                </span>
              {/if}
            </button>
          {/each}
        {:else}
          <div class="px-4 py-6 text-center text-gray-500">
            <Search class="w-8 h-8 mx-auto mb-2 opacity-40" />
            {#if $guestLoadState === 'loading'}
              <p class="text-sm font-medium" role="status" aria-live="polite">Guest list is still loading</p>
              <p class="text-xs mt-1">Try again in a moment.</p>
            {:else if $guestLoadState === 'error'}
              <p class="text-sm font-medium" role="alert">Guest list could not load</p>
              <p class="text-xs mt-1">Use Retry in the banner.</p>
            {:else}
              <p class="text-sm font-medium">No guests found</p>
              <p class="text-xs mt-1">Try fewer letters, or the pinyin of the name.</p>
            {/if}
          </div>
        {/if}
      </div>
    {/if}
  </div>

  <!-- Content Area: Guest List + Map -->
  <div class="flex-1 flex flex-col md:flex-row min-h-0">
    <!-- Guest List (top on mobile, left sidebar on desktop) -->
    {#if !$isDrawerOpen && (!showResults || !query.trim())}
      <div class="md:w-80 lg:w-96 md:border-r border-gray-200 bg-white overflow-y-auto flex-shrink-0 max-h-[35vh] md:max-h-none">
        {#if allGuests.length === 0}
          <div class="p-8 text-center text-gray-500">
            {#if $guestLoadState === 'loading'}
              <p class="text-sm" role="status" aria-live="polite">Loading guests…</p>
            {:else if $guestLoadState === 'error'}
              <p class="text-sm" role="alert">Guest list could not load. Use Retry in the banner.</p>
            {:else}
              <p class="text-sm">No guests yet</p>
            {/if}
          </div>
        {:else}
          <div class="flex items-center gap-2 px-3 py-1.5 border-b border-gray-100 bg-gray-50 text-xs">
            <button onclick={() => toggleSort('name')} aria-label="Sort by name" class="py-1 min-h-11 {sortCol === 'name' ? 'text-red font-bold' : 'text-gray-500'}">Name{sortCol === 'name' ? (sortDir === 'asc' ? ' ↑' : ' ↓') : ''}</button>
            <button onclick={() => toggleSort('rsvp')} aria-label="Sort by RSVP" class="py-1 min-h-11 {sortCol === 'rsvp' ? 'text-red font-bold' : 'text-gray-500'}">RSVP{sortCol === 'rsvp' ? (sortDir === 'asc' ? ' ↑' : ' ↓') : ''}</button>
            <button onclick={() => toggleSort('checkedIn')} aria-label="Sort by check-in status" class="py-1 min-h-11 {sortCol === 'checkedIn' ? 'text-red font-bold' : 'text-gray-500'}">Status{sortCol === 'checkedIn' ? (sortDir === 'asc' ? ' ↑' : ' ↓') : ''}</button>
          </div>
          <div class="divide-y divide-gray-100">
            {#each displayGuests as guest (guest.id)}
              <button
                class="w-full flex items-center gap-3 px-4 py-3 hover:bg-gray-50 transition-colors text-left"
                onclick={() => openGuest(guest)}
              >
                <div class={cn(
                  "w-10 h-10 rounded-full flex items-center justify-center text-sm font-bold flex-shrink-0",
                  guest.checkedIn ? "bg-emerald-50 text-emerald-700 border-2 border-emerald-300" :
                  guest.isVip ? "bg-gold-50 text-gold-ink border-2 border-gold-300" :
                  "bg-red-50 text-red border-2 border-red-200"
                )}>
                  {getInitials(guest.name)}
                </div>
                <div class="flex-1 min-w-0">
                  <div class="flex items-center gap-1.5">
                    {#if guest.isVip}<span class="text-gold text-xs">★</span>{/if}
                    <span class="font-semibold text-sm text-gray-900 truncate">{guest.name}</span>
                  </div>
                  <div class="flex items-center gap-2 text-xs text-gray-500">
                    <span>{tableName(guest.tableId, tables, 'Seating is updating')}</span>
                    <span>•</span>
                    <span>{guest.pax} pax</span>
                  </div>
                </div>
                <Badge status={guest.rsvp} />
                {#if guest.checkedIn}
                  <CheckCircle2 class="w-4 h-4 text-emerald-700 flex-shrink-0" aria-label="Checked in" role="img" />
                {/if}
              </button>
            {/each}
            {#if sortedGuests.length > displayGuests.length}
              <div use:loadMoreOnView={visible} class="h-8"></div>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    <!-- Map (fills remaining space) -->
    <div class="flex-1 relative overflow-hidden min-w-0 flex flex-col">
      {#if errored}
        <div class="flex items-center justify-center h-full">
          <div class="text-center px-6">
            <p class="text-sm text-gray-600 mb-3">Failed to load the hall map.</p>
            <button
              class="px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors"
              onclick={() => { errored = false; dataLoading = true; void init(wid); }}
            >Retry</button>
          </div>
        </div>
      {:else if tablesFailed}
        <div class="flex items-center justify-center h-full">
          <div class="text-center px-6">
            <p class="text-sm font-medium text-gray-700">Tables could not load</p>
            <p class="text-xs text-gray-500 mt-1">The hall map needs the table list.</p>
            <button
              class="mt-3 px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors"
              onclick={() => void retryTables()}
            >Retry</button>
          </div>
        </div>
      {:else if tables.length > 0}
        <HallMap
          tables={tables}
          {elements}
          {hallWidth}
          {hallHeight}
          tableGuests={tableGuests}
          legendPosition="top-left"
          onTableClick={handleTableClick}
          {highlightedTableId}
        />
      {:else}
        <!-- Also covers the moment before $weddingTables publishes. -->
        <div class="flex items-center justify-center h-full">
          <div class="text-center px-6">
            <p class="text-sm font-medium text-gray-700">No tables yet</p>
            <p class="text-xs text-gray-500 mt-1">Add tables first to see the hall map.</p>
            <button
              class="mt-3 px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors"
              onclick={() => goto(`/${wid}/tables`)}
            >Add Tables</button>
          </div>
        </div>
      {/if}
    </div>
  </div>
</div>
{/if}
