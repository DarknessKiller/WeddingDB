<script lang="ts">
  import HallMap from '#lib/components/seating/HallMap.svelte';
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { selectedGuest, isDrawerOpen, addToast, weddingTables } from '#lib/stores/index.ts';
  import { guestList, tableOccupancy, tablesRevision } from '#lib/stores/guestEvents.ts';
  import { goto } from '$app/navigation';
  import { assignSeat } from '#lib/api/guests.ts';
  import { listTables } from '#lib/api/tables.ts';
  import { getLayout, saveLayout } from '#lib/api/layout.ts';
  import Badge from '#lib/components/ui/Badge.svelte';
  import { cn, getInitials } from '#lib/utils/index.ts';
  import { seatOccupant } from '#lib/utils/reservation.ts';
  import { rankGuests } from '#lib/utils/guestSearch.ts';
  import { unseatedGuests } from '#lib/utils/seat.ts';
  import { tableName } from '#lib/utils/tableName.ts';
  import { page } from '$app/state';
  import Users from 'lucide-svelte/icons/users';
import Star from 'lucide-svelte/icons/star';
import X from 'lucide-svelte/icons/x';
import Search from 'lucide-svelte/icons/search';
import AlertCircle from 'lucide-svelte/icons/alert-circle';
import Plus from 'lucide-svelte/icons/plus';
import CheckCircle2 from 'lucide-svelte/icons/check-circle-2';
import Banknote from 'lucide-svelte/icons/banknote';
import Gift from 'lucide-svelte/icons/gift';
import Pencil from 'lucide-svelte/icons/pencil';
  import type { BanquetTable, Guest, RSVPStatus, TableOccupancy, HallElement } from '#lib/types/index.ts';

  let allTables = $state<BanquetTable[]>([]);
  let elements = $state<HallElement[]>([]);
  let hallWidth = $state(860);
  let hallHeight = $state(1000);
  let loading = $state(true);
  let errored = $state(false);
  let error = $state<string | null>(null);
  let editMode = $state(false);

  let selectedTableId = $state<string | null>(null);
  let showMobilePanel = $state(false);
  let guestSearch = $state('');
  let assigningSeat = $state<number | null>(null);
  let assigning = $state(false);

  // Swipe-to-dismiss for mobile panel
  let panelDragY = $state(0);
  let panelDragging = $state(false);
  let panelStartY = $state(0);

  function onPanelTouchStart(e: TouchEvent) {
    if (window.innerWidth >= 768) return; // desktop only
    panelStartY = e.touches[0].clientY;
    panelDragging = true;
  }

  function onPanelTouchMove(e: TouchEvent) {
    if (!panelDragging) return;
    const delta = e.touches[0].clientY - panelStartY;
    if (delta > 0) panelDragY = delta;
  }

  function onPanelTouchEnd() {
    if (!panelDragging) return;
    panelDragging = false;
    if (panelDragY > 80) closePanel();
    panelDragY = 0;
  }
  // Guest rows and occupancy live in the SSE-backed stores: a local mirror went
  // stale and needed a hand-written patch on every mutation.
  let allGuests = $derived([...$guestList]);
  let unassignedGuests = $derived(allGuests.filter(g => g.tableId === null));

  let wid = $derived(page.params.wid ?? '');

  async function loadData(): Promise<boolean> {
    const forWid = wid;
    const layout = await getLayout(forWid);
    // A newer route already reloaded: do not paint this wedding's rows for it.
    if (forWid !== wid) return false;
    if (layout) {
      allTables = layout.tables ?? [];
      elements = layout.elements ?? [];
      hallWidth = layout.hallWidth ?? 860;
      hallHeight = layout.hallHeight ?? 1000;
    } else {
      const tables = await listTables(forWid);
      if (forWid !== wid) return false;
      allTables = tables;
    }
    return true;
  }

  async function retry() {
    loading = true;
    await init();
  }

  async function init() {
    const forWid = wid;
    try {
      if (!await loadData()) return;
      errored = false;
      error = null;
    } catch (e: any) {
      if (forWid !== wid) return;
      errored = true;
      error = e.message ?? 'Failed to load seating data';
      addToast(error ?? 'Failed to load seating data', 'error');
    } finally {
      if (forWid !== wid) return;
      loading = false;
      const tableParam = page.url.searchParams.get('table');
      if (tableParam) {
        if (allTables.some(t => t.id === tableParam)) {
          selectedTableId = tableParam;
          showMobilePanel = true;
        }
      }
    }
  }

  // The route can change without remounting this page; reload for the new wid.
  $effect(() => {
    if (!wid) return;
    selectedTableId = null;
    showMobilePanel = false;
    editMode = false;
    allTables = [];
    elements = [];
    void retry();
  });

  // Another device changed a table or the layout. Not while the editor holds
  // unsaved state: the effect re-runs when editing ends and reloads then.
  let lastTablesRevision = $tablesRevision;
  $effect(() => {
    const rev = $tablesRevision;
    if (rev === lastTablesRevision || editMode) return;
    lastTablesRevision = rev;
    loadData().catch((e: any) => addToast(e?.message ?? 'Failed to refresh seating', 'error'));
  });

  let selectedTable = $derived(selectedTableId ? allTables.find(t => t.id === selectedTableId) ?? null : null);
  let selectedTableGuests = $derived(selectedTableId ? allGuests.filter(g => g.tableId === selectedTableId) : []);
  // Assigned to this table but to no seat: the seat grid cannot show them.
  let unseatedTableGuests = $derived(unseatedGuests(selectedTableGuests));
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
  let selectedOccupancy = $derived.by((): TableOccupancy | null => {
    if (!selectedTableId || !selectedTable) return null;
    const occupied = $tableOccupancy.get(selectedTableId) ?? 0;
    const capacity = selectedTable.capacity;
    return { tableId: selectedTableId, tableName: selectedTable.name || `Table`, occupied, capacity, percentage: capacity > 0 ? Math.round((occupied / capacity) * 100) : 0 };
  });

  // Same ranking as the staff list and kiosk: exact, prefix, pinyin, substring.
  let filteredUnassignedGuests = $derived(
    guestSearch.trim() ? rankGuests(unassignedGuests, guestSearch) : unassignedGuests
  );

  function handleTableClick(id: string) {
    // A pending seat was picked for the table it was tapped on, not the next one.
    assigningSeat = null;
    guestSearch = '';
    selectedTableId = selectedTableId === id ? null : id;
    showMobilePanel = selectedTableId !== null;
  }

  function handleSeatClick(tableId: string, seatNum: number, guest: Guest | null) {
    if (guest) {
      $selectedGuest = guest;
      $isDrawerOpen = true;
      return;
    }
    // Empty seat: the panel says "Click to assign", so open it for this seat.
    selectedTableId = tableId;
    showMobilePanel = true;
    assigningSeat = seatNum;
    guestSearch = '';
  }

  function closePanel() {
    selectedTableId = null;
    showMobilePanel = false;
    assigningSeat = null;
    guestSearch = '';
  }

  async function assignGuestToSeat(guest: Guest, seatNum: number) {
    if (!selectedTable || assigning) return;
    assigning = true;
    const tableId = selectedTableId;
    try {
      const result = await assignSeat(wid, guest.id, String(selectedTable.id), seatNum);
      // A newer pick while the request ran owns the panel: do not clobber it.
      if (assigningSeat === seatNum && selectedTableId === tableId) {
        assigningSeat = null;
        guestSearch = '';
      }
      // A queued seat is not assigned yet: do not claim it.
      if (result === 'queued') addToast(`${guest.name} queued offline; not applied yet`, 'info');
      else addToast(`${guest.name} assigned to seat ${seatNum}`, 'success');
    } catch (e: any) {
      addToast(e.message ?? 'Assignment failed', 'error');
    } finally {
      assigning = false;
    }
  }

  async function handleSaveLayout(editTables: BanquetTable[], editElements: HallElement[], hw: number, hh: number, knownElementIds: string[] | undefined) {
    try {
      await saveLayout(wid, {
        hallWidth: hw,
        hallHeight: hh,
        tables: editTables.map(t => ({ id: t.id, x: t.x, y: t.y, degree: t.degree, capacity: t.capacity, isVip: t.isVip })),
        elements: editElements,
        knownElementIds,
      });
      addToast('Layout saved', 'success');
      // Guests bulk move and the drawer read $weddingTables: publish the saved
      // capacities or they validate against the old numbers. The save already
      // landed, so a failed reload must not report the save as failed.
      try {
        if (await loadData()) weddingTables.set({ wid, tables: allTables });
      } catch {
        addToast('Layout saved; table list will refresh on the next load', 'info');
      }
      // After the reload: leaving edit mode first shows the stale layout.
      editMode = false;
    } catch (e: any) {
      addToast(e.message ?? 'Save failed', 'error');
    }
  }

  function handleCancelEdit() {
    editMode = false;
  }
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Seating` : 'Seating – WeddingDB'}</title></svelte:head>


{#if loading}
  <div class="flex flex-1 min-h-0 items-center justify-center">
    <div class="flex flex-col items-center gap-3 text-gray-500">
      <div class="w-8 h-8 border-2 border-red/30 border-t-red rounded-full animate-spin"></div>
      <span class="text-sm">Loading seating map...</span>
    </div>
  </div>
{:else if errored}
  <div class="flex flex-1 min-h-0 items-center justify-center">
    <div class="flex flex-col items-center gap-3 text-center">
      <div class="w-16 h-16 bg-red-50 rounded-full flex items-center justify-center">
        <AlertCircle class="w-8 h-8 text-red" />
      </div>
      <p class="text-red font-medium">Failed to load seating data</p>
      <p class="text-sm text-gray-500">{error}</p>
      <button onclick={() => retry()} class="px-4 py-2 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors">
        Retry
      </button>
    </div>
  </div>
{:else if allTables.length === 0}
  <div class="flex flex-1 min-h-0 items-center justify-center">
    <div class="flex flex-col items-center gap-3 text-center">
      <div class="w-16 h-16 bg-gray-100 rounded-full flex items-center justify-center">
        <Users class="w-8 h-8 text-gray-500" />
      </div>
      <p class="text-gray-500 font-medium">No tables yet</p>
      <p class="text-sm text-gray-500">Add tables first to manage seating.</p>
      <button onclick={() => goto(`/${wid}/tables`)} class="px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors flex items-center gap-2">
        <Plus class="w-4 h-4" /> Add Tables
      </button>
    </div>
  </div>
{:else}

<div class="relative flex flex-1 min-h-0 min-w-0">
  <h1 class="sr-only">Seating Map</h1>
  <!-- HallMap renders the edit toolbar and the stage as siblings, so it needs a column wrapper -->
  <div class="flex-1 flex flex-col min-h-0 min-w-0">
  <HallMap
    selectedTableId={editMode ? null : selectedTableId}
    tableGuests={tableGuests}
    tables={allTables}
    {elements}
    {hallWidth}
    {hallHeight}
    mode={editMode ? 'edit' : 'view'}
    legendPosition="top-left"
    onTableClick={editMode ? undefined : handleTableClick}
    onSeatClick={editMode ? undefined : handleSeatClick}
    onSaveLayout={handleSaveLayout}
    onCancelEdit={handleCancelEdit}
  />
  </div>

  {#if !editMode}
    <button
      onclick={() => (editMode = true)}
      class="absolute top-3 right-14 sm:top-4 sm:right-16 z-10 px-2.5 py-1.5 bg-white border border-gray-200 rounded-lg shadow-sm text-xs font-semibold text-gray-700 hover:bg-gray-50 transition-colors flex items-center gap-1"
    >
      <Pencil class="w-3 h-3" /> Edit Layout
    </button>
  {/if}

  <!-- Desktop Side Panel -->
  {#if selectedTable && !editMode}
    <div class="hidden md:flex w-[340px] bg-white/90 backdrop-blur-xl border-l border-black/[0.06] flex-col overflow-hidden animate-in">
      <!-- Panel Header -->
      <div class="flex items-center justify-between px-5 py-4 border-b border-gray-100">
        <div class="flex items-center gap-3">
          <div class="w-10 h-10 rounded-xl bg-red-50 border border-red-100 flex items-center justify-center text-red font-bold text-lg">
            {tableName(selectedTable.id, allTables, 'Table')}
          </div>
          <div>
            <div class="font-semibold text-gray-900">{tableName(selectedTable.id, allTables, 'Table')}</div>
            <div class="text-xs text-gray-500">
              {selectedOccupancy?.occupied ?? 0} of {selectedTable.capacity} seats
              {#if selectedTable.isVip}
                <span class="text-gold-ink font-semibold">• VIP</span>
              {/if}
            </div>
          </div>
        </div>
        <button onclick={closePanel} class="p-2 rounded-lg hover:bg-gray-100 text-gray-500 hover:text-gray-600 transition-colors" aria-label="Close panel">
          <X class="w-5 h-5" />
        </button>
      </div>

      <!-- Occupancy Bar -->
      <div class="px-5 py-3 border-b border-gray-100">
        <div class="flex items-center justify-between text-xs text-gray-500 mb-1.5">
          <span>Occupancy</span>
          <span class="font-semibold text-gray-700">{selectedOccupancy?.percentage ?? 0}%</span>
        </div>
        <div class="h-2 bg-gray-100 rounded-full overflow-hidden">
          <div
            class="h-full rounded-full transition-all duration-500"
            style="width: {selectedOccupancy?.percentage ?? 0}%; background-color: {(selectedOccupancy?.percentage ?? 0) >= 90 ? 'var(--color-red)' : (selectedOccupancy?.percentage ?? 0) >= 60 ? 'var(--color-gold)' : '#059669'};"
          ></div>
        </div>
      </div>

      <!-- Seat List -->
      <div class="flex-1 overflow-y-auto px-5 py-3 space-y-1.5">
        <div class="text-xs font-semibold text-gray-500 uppercase tracking-wider mb-2">Seat Assignments</div>
        {#each Array(selectedTable.capacity) as _, seatIdx}
          {@const seatNum = seatIdx + 1}
          {@const guest = seatOccupant(selectedTableGuests, String(selectedTable.id), seatNum)}
          <button
            class="w-full flex items-center gap-3 p-2.5 rounded-xl transition-all duration-150 text-left {guest ? 'hover:bg-gray-50' : 'hover:bg-gray-50/50'}"
            onclick={() => {
              if (guest) {
                $selectedGuest = guest;
                $isDrawerOpen = true;
              } else {
                assigningSeat = seatNum;
                guestSearch = '';
              }
            }}
          >
            <div class={cn(
              "w-8 h-8 rounded-full flex items-center justify-center text-xs font-bold flex-shrink-0 border-2 transition-colors",
              guest?.checkedIn ? "bg-emerald-50 border-emerald-400 text-emerald-700" :
              guest ? "bg-red-50 border-red text-red" :
              assigningSeat === seatNum ? "border-dashed border-gold text-gold-ink" :
              "bg-gray-50 border-gray-200 text-gray-500"
            )}>
              {seatNum}
            </div>
            {#if guest}
              <div class="flex-1 min-w-0">
                <div class="flex items-center gap-1.5">
                  {#if guest.isVip}
                    <Star class="w-3 h-3 text-gold fill-gold flex-shrink-0" />
                  {/if}
                  <span class="font-semibold text-sm text-gray-900 truncate">{guest.name}</span>
                </div>
                <div class="flex items-center gap-1.5 text-xs text-gray-500">
                  <span>{guest.pax} pax</span>
                </div>
              </div>
              <div class="flex items-center gap-1.5">
                <Badge status={guest.rsvp} />
                {#if guest.checkedIn}
                  <span class="inline-flex items-center gap-0.5 px-1.5 py-0.5 bg-emerald-50 text-emerald-700 rounded-full text-xs font-semibold border border-emerald-200">
                    <CheckCircle2 class="w-2.5 h-2.5" /> In
                  </span>
                {/if}
              </div>
            {:else}
              <span class="text-xs text-gray-500 italic">{assigningSeat === seatNum ? 'Select a guest below...' : 'Click to assign'}</span>
            {/if}
          </button>
        {/each}

        {#if unseatedTableGuests.length > 0}
          <div class="text-xs font-semibold text-gray-500 uppercase tracking-wider mt-4 mb-2">No seat yet</div>
          {#each unseatedTableGuests as guest (guest.id)}
            <button
              class="w-full flex items-center gap-3 p-2.5 rounded-xl hover:bg-gray-50 transition-colors text-left"
              onclick={() => { $selectedGuest = guest; $isDrawerOpen = true; }}
            >
              <div class="w-8 h-8 rounded-full flex items-center justify-center text-xs font-bold flex-shrink-0 border-2 border-dashed border-gray-300 text-gray-500">
                –
              </div>
              <div class="flex-1 min-w-0">
                <div class="flex items-center gap-1.5">
                  {#if guest.isVip}
                    <Star class="w-3 h-3 text-gold fill-gold flex-shrink-0" />
                  {/if}
                  <span class="font-semibold text-sm text-gray-900 truncate">{guest.name}</span>
                </div>
                <div class="flex items-center gap-1.5 text-xs text-gray-500">
                  <span>{guest.pax} pax</span>
                </div>
              </div>
              <Badge status={guest.rsvp} />
            </button>
          {/each}
        {/if}

        {#if selectedTableGuests.length === 0}
          <p class="text-xs text-gray-500 text-center py-2">No guests at this table yet</p>
        {/if}
      </div>

      <!-- Guest Search (when assigning) -->
      {#if assigningSeat !== null}
        <div class="px-5 py-3 border-t border-gray-100 space-y-2">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-gray-500">Assign Seat {assigningSeat}</span>
            <button onclick={() => assigningSeat = null} class="text-xs text-gray-500 hover:text-gray-600 px-3 py-2 min-h-11">Cancel</button>
          </div>
          <div class="relative">
            <Search class="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-gray-500" />
            <input
              type="text"
              placeholder="Search unassigned guests..."
              aria-label="Search unassigned guests"
              bind:value={guestSearch}
              class="w-full pl-9 pr-3 py-2 border border-gray-200 rounded-lg text-sm focus:border-gold min-h-11"
            />
          </div>
          <div class="max-h-[200px] overflow-y-auto space-y-1">
            {#each filteredUnassignedGuests as guest}
              <button
                onclick={() => { if (assigningSeat !== null) assignGuestToSeat(guest, assigningSeat); }}
                disabled={assigning}
                class="w-full flex items-center gap-3 p-2 rounded-lg hover:bg-gray-50 text-left transition-colors disabled:opacity-50"
              >
                <div class="w-8 h-8 rounded-full bg-red-50 text-red flex items-center justify-center text-xs font-bold">
                  {getInitials(guest.name)}
                </div>
                <div class="flex-1 min-w-0">
                  <div class="text-sm font-medium text-gray-900 truncate">{guest.name}</div>
                  <div class="text-xs text-gray-500">{guest.pax} pax</div>
                </div>
              </button>
            {:else}
              <p class="text-xs text-gray-500 text-center py-2">
                {guestSearch.trim() ? `No unassigned guest matches “${guestSearch.trim()}”` : 'No unassigned guests'}
              </p>
            {/each}
          </div>
        </div>
      {/if}

      <!-- Panel Footer -->
      <div class="px-5 py-4 border-t border-gray-100 bg-gray-50/50 space-y-2">
        <button onclick={() => goto(`/${wid}/tables`)} class="w-full py-2.5 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors">
          Manage Tables
        </button>
      </div>
    </div>
  {/if}

  <!-- Mobile Bottom Panel -->
  {#if selectedTable && showMobilePanel && !editMode}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="md:hidden fixed inset-x-0 bottom-0 z-40 bg-white/95 backdrop-blur-xl border-t border-black/[0.06] rounded-t-2xl shadow-2xl animate-slide-up pb-[env(safe-area-inset-bottom)]"
      style="max-height: 60vh; transform: translateY({panelDragY}px); transition: {panelDragging ? 'none' : 'transform 300ms cubic-bezier(0.2, 0.8, 0.2, 1)'}"
    >
      <!-- Pill dismiss (acts as drag handle): only it takes the swipe, so
           scrolling the seat grid below never drags the panel. -->
      <div class="flex justify-center py-2" role="presentation" style="touch-action: none;"
        ontouchstart={onPanelTouchStart}
        ontouchmove={onPanelTouchMove}
        ontouchend={onPanelTouchEnd}
      >
        <div class="w-10 h-1 bg-gray-300 rounded-full"></div>
      </div>

      <!-- Panel Header -->
      <div class="flex items-center px-4 py-3 border-b border-gray-100">
        <div class="flex items-center gap-3">
          <div class="w-9 h-9 rounded-xl bg-red-50 border border-red-100 flex items-center justify-center text-red font-bold text-sm">
            {tableName(selectedTable.id, allTables, 'Table')}
          </div>
          <div>
            <div class="font-semibold text-gray-900 text-sm">{tableName(selectedTable.id, allTables, 'Table')}</div>
            <div class="text-xs text-gray-500">
              {selectedOccupancy?.occupied ?? 0}/{selectedTable.capacity}
              {#if selectedTable.isVip}• VIP{/if}
            </div>
          </div>
        </div>
        <button onclick={closePanel} aria-label="Close panel" class="ml-auto -mr-2 min-w-11 min-h-11 flex items-center justify-center rounded-lg hover:bg-gray-100 text-gray-500 hover:text-gray-600 transition-colors">
          <X class="w-5 h-5" />
        </button>
      </div>

      <!-- Occupancy -->
      <div class="px-4 py-2 border-b border-gray-100">
        <div class="h-1.5 bg-gray-100 rounded-full overflow-hidden">
          <div class="h-full rounded-full transition-all" style="width: {selectedOccupancy?.percentage ?? 0}%; background-color: {(selectedOccupancy?.percentage ?? 0) >= 90 ? 'var(--color-red)' : '#D4AF37'};"></div>
        </div>
      </div>

      <!-- Seat Grid (compact) -->
      {#if assigningSeat === null}
      <div class="overflow-y-auto px-4 py-3" style="max-height: calc(60vh - 120px);">
        <div class="grid grid-cols-2 gap-2">
          {#each Array(selectedTable.capacity) as _, seatIdx}
            {@const seatNum = seatIdx + 1}
            {@const guest = seatOccupant(selectedTableGuests, String(selectedTable.id), seatNum)}
            <button
              class="flex items-center gap-2 p-2 rounded-lg text-left min-h-11 {guest ? 'bg-gray-50' : 'bg-white border border-gray-100'}"
              onclick={() => {
                if (guest) { $selectedGuest = guest; $isDrawerOpen = true; }
                else { assigningSeat = seatNum; guestSearch = ''; }
              }}
            >
              <div class={cn(
                "w-7 h-7 rounded-full flex items-center justify-center text-xs font-bold flex-shrink-0 border-2",
                guest?.checkedIn ? "bg-emerald-50 border-emerald-400 text-emerald-700" :
                guest ? "bg-red-50 border-red text-red" :
                "bg-gray-50 border-gray-200 text-gray-500"
              )}>
                {seatNum}
              </div>
              <div class="flex-1 min-w-0">
                {#if guest}
                  <div class="text-xs font-semibold text-gray-900 truncate">{guest.name}</div>
                  {#if guest.checkedIn}
                    <div class="text-xs font-semibold text-emerald-700">✓ Checked in</div>
                  {/if}
                  <div class="text-xs text-gray-500">{guest.pax} pax</div>
                {:else}
                  <div class="text-xs text-gray-500 italic">Tap to assign</div>
                {/if}
              </div>
            </button>
          {/each}
        </div>

        {#if unseatedTableGuests.length > 0}
          <div class="text-xs font-semibold text-gray-500 uppercase tracking-wider mt-3 mb-1">No seat yet</div>
          <div class="space-y-2">
            {#each unseatedTableGuests as guest (guest.id)}
              <button
                class="w-full flex items-center gap-2 p-2 min-h-11 rounded-lg bg-white border border-gray-100 text-left"
                onclick={() => { $selectedGuest = guest; $isDrawerOpen = true; }}
              >
                <div class="w-7 h-7 rounded-full flex items-center justify-center text-xs font-bold flex-shrink-0 border-2 border-dashed border-gray-300 text-gray-500">
                  –
                </div>
                <div class="flex-1 min-w-0">
                  <div class="text-xs font-semibold text-gray-900 truncate">{guest.name}</div>
                  <div class="text-xs text-gray-500">{guest.pax} pax</div>
                </div>
              </button>
            {/each}
          </div>
        {/if}

        {#if selectedTableGuests.length === 0}
          <p class="text-xs text-gray-500 text-center py-2">No guests at this table yet</p>
        {/if}
      </div>
      {:else}
        <!-- Assign guest to the tapped seat: same search and call as the desktop panel -->
        <div class="overflow-y-auto px-4 py-3 space-y-2" style="max-height: calc(60vh - 120px);">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-gray-500">Assign Seat {assigningSeat}</span>
            <button onclick={() => { assigningSeat = null; guestSearch = ''; }} class="text-xs text-gray-500 hover:text-gray-600 px-3 py-2 min-h-11">Cancel</button>
          </div>
          <div class="relative">
            <Search class="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-gray-500" />
            <input
              type="search"
              placeholder="Search unassigned guests..."
              aria-label="Search unassigned guests"
              bind:value={guestSearch}
              class="w-full pl-9 pr-3 py-2 border border-gray-200 rounded-lg text-sm focus:border-gold min-h-11"
            />
          </div>
          <div class="space-y-1">
            {#each filteredUnassignedGuests as guest}
              <button
                onclick={() => assignGuestToSeat(guest, assigningSeat!)}
                disabled={assigning}
                class="w-full flex items-center gap-3 p-2 min-h-11 rounded-lg hover:bg-gray-50 text-left transition-colors disabled:opacity-50"
              >
                <div class="w-8 h-8 rounded-full bg-red-50 text-red flex items-center justify-center text-xs font-bold">
                  {getInitials(guest.name)}
                </div>
                <div class="flex-1 min-w-0">
                  <div class="text-sm font-medium text-gray-900 truncate">{guest.name}</div>
                  <div class="text-xs text-gray-500">{guest.pax} pax</div>
                </div>
              </button>
            {:else}
              <p class="text-xs text-gray-500 text-center py-2">
                {guestSearch.trim() ? `No unassigned guest matches “${guestSearch.trim()}”` : 'No unassigned guests'}
              </p>
            {/each}
          </div>
        </div>
      {/if}
    </div>
  {/if}
</div>

{/if}

<style>
  @keyframes slideIn {
    from { transform: translateX(100%); opacity: 0; }
    to { transform: translateX(0); opacity: 1; }
  }
  @keyframes slideUp {
    from { transform: translateY(100%); }
    to { transform: translateY(0); }
  }
  .animate-in {
    animation: slideIn 0.2s ease-out;
  }
  .animate-slide-up {
    animation: slideUp 0.25s ease-out;
  }
</style>
