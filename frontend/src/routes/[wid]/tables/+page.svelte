<script lang="ts">
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { goto } from '$app/navigation';
  import { cn } from '#lib/utils/index.ts';
  import { addToast, isDrawerOpen } from '#lib/stores/index.ts';
  import { guestList, guestLoadState, tablesRevision } from '#lib/stores/guestEvents.ts';
  import { groupGuestsByTable, highestOccupiedSeat } from '#lib/utils/seat.ts';
  import TableDrawer from '#lib/components/ui/TableDrawer.svelte';
  import ConfirmDialog from '#lib/components/ui/ConfirmDialog.svelte';
  import Star from 'lucide-svelte/icons/star';
import Users from 'lucide-svelte/icons/users';
import Plus from 'lucide-svelte/icons/plus';
import MoreVertical from 'lucide-svelte/icons/more-vertical';
import Pencil from 'lucide-svelte/icons/pencil';
import Trash2 from 'lucide-svelte/icons/trash-2';
import AlertCircle from 'lucide-svelte/icons/alert-circle';
import Map from 'lucide-svelte/icons/map';
  import { listTables, createTable, updateTable, deleteTable, getOccupancy } from '#lib/api/tables.ts';
  import { weddingTables } from '#lib/stores/index.ts';
  import { getLayout, saveLayout } from '#lib/api/layout.ts';
  import { isNetworkError } from '#lib/api/client.ts';
  import { defaultSlot } from '#lib/utils/layout.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { tableName, nextTableName } from '#lib/utils/tableName.ts';
  import { page } from '$app/state';
  import type { BanquetTable, TableOccupancy, HallElement, HallLayoutData } from '#lib/types/index.ts';

  type TableCreateData = Omit<BanquetTable, 'id'>;
  import HallMap from '#lib/components/seating/HallMap.svelte';

  const RING_R = 24;
  const RING_CIRCUM = 2 * Math.PI * RING_R;

  // ponytail: computed unused; kept only as the delete-guard sentinel for the old modal
  let tables = $state<BanquetTable[]>([]);

  function publishTables(forWid = wid) {
    weddingTables.set({ wid: forWid, tables });
  }
  let elements = $state<HallElement[]>([]);
  let hallWidth = $state(860);
  let hallHeight = $state(1000);
  let tablesError = $state<string | null>(null);
  let occupancy: Record<string, TableOccupancy> = $state.raw({});
  let loading = $state(true);
  let editMode = $state(false);

  let gridCols = $derived.by(() => {
    const n = (tables ?? []).length;
    if (n <= 2) return 'grid-cols-2';
    if (n <= 4) return 'grid-cols-2 md:grid-cols-3';
    if (n <= 6) return 'grid-cols-2 md:grid-cols-3 lg:grid-cols-4';
    return 'grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5';
  });

  const tableNameCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

  // Keep hall-map coordinates untouched; only sort the cards for display.
  let sortedTables = $derived(
    [...tables].sort((a, b) => {
      if (a.isVip !== b.isVip) return a.isVip ? -1 : 1;
      return tableNameCollator.compare(a.name, b.name);
    })
  );

  // Context menu
  let contextMenu = $state<{ x: number; y: number; table: BanquetTable } | null>(null);
  let contextMenuEl = $state<HTMLElement>();
  let menuReturnFocus: HTMLElement | null = null;
  const menuWidth = 180;
  const menuHeight = 120;

  // Delete confirmation
  let showDeleteConfirm = $state(false);
  let deleteTarget = $state<BanquetTable | null>(null);

  // Drawer state
  let showDrawer = $state(false);
  let editingTable = $state<BanquetTable | null>(null);
  let formName = $state('');
  let formCapacity = $state(10);
  let formVip = $state(false);
  // The name/isVip the drawer opened with: a save keeps the server's value for
  // any field the user did not touch, so it cannot undo another device's edit.
  let formBaseline = $state<{ name: string; isVip: boolean; capacity: number }>({ name: '', isVip: false, capacity: 0 });
  let saving = $state(false);

  const drawerOccupied = $derived(editingTable ? getOcc(editingTable.id).occupied : 0);
  // The API floor is the larger of the highest occupied seat and the headcount.
  const drawerSeatedFloor = $derived(editingTable ? Math.max(getOcc(editingTable.id).highestSeat ?? 0, drawerOccupied) : 0);

  // Grouped guests for the layout editor, only while it is open: its capacity
  // floor needs them, and the page otherwise ignores every SSE guest event.
  let tableGuests = $derived(editMode ? groupGuestsByTable($guestList) : {});

  let prevGuestDrawerOpen = $state(false);
  let prevTableDrawerOpen = $state(false);
  // Only a save makes the loaded layout/occupancy stale; a plain open/close did not.
  let drawerSaved = $state(false);
  $effect(() => {
    const guestOpen = $isDrawerOpen;
    const tableOpen = showDrawer;
    const tableSaved = drawerSaved;
    if ((prevGuestDrawerOpen && !guestOpen) || (prevTableDrawerOpen && !tableOpen && tableSaved)) {
      drawerSaved = false;
      loadData().catch((e: any) => addToast(e.message ?? 'Failed to reload tables', 'error'));
    }
    prevGuestDrawerOpen = guestOpen;
    prevTableDrawerOpen = tableOpen;
  });

  async function loadData() {
    const forWid = wid;
    const [layout, rawOcc] = await Promise.all([getLayout(forWid), getOccupancy(forWid)]);
    // A newer wid already reloaded: do not publish this wedding's rows for it.
    if (forWid !== wid) return;
    tables = layout.tables ?? [];
    publishTables(forWid);
    // A refresh that lands before the user types a capacity adopts the server's:
    // otherwise the stale open-time value trips the seated floor and blocks Save.
    if (editingTable && formCapacity === formBaseline.capacity) {
      const fresh = tables.find(t => t.id === editingTable?.id);
      if (fresh) {
        formCapacity = fresh.capacity;
        formBaseline = { ...formBaseline, capacity: fresh.capacity };
      }
    }
    elements = layout.elements ?? [];
    hallWidth = layout.hallWidth ?? 860;
    hallHeight = layout.hallHeight ?? 1000;
    tablesError = null;
    const occMap: Record<string, TableOccupancy> = {};
    for (const o of rawOcc) {
      const table = tables.find(t => t.id === o.TableID);
      const capacity = table?.capacity ?? 0;
      occMap[o.TableID] = {
        tableId: o.TableID,
        tableName: table?.name ?? '',
        occupied: o.Pax,
        capacity,
        highestSeat: o.HighestSeat ?? 0,
        percentage: capacity > 0 ? Math.round((o.Pax / capacity) * 100) : 0
      };
    }
    occupancy = occMap;
  }

  // Another device changed a table or the layout: reload, but not while the
  // layout editor or the drawer save holds state (the effect re-runs after).
  let lastTablesRevision = $tablesRevision;
  $effect(() => {
    const rev = $tablesRevision;
    if (rev === lastTablesRevision || editMode || saving) return;
    lastTablesRevision = rev;
    loadData().catch((e: any) => addToast(e.message ?? 'Failed to reload tables', 'error'));
  });

  // ponytail: previously the modal's live preview; no longer rendered

  let wid = $derived(page.params.wid ?? '');

  // Seated pax per table from the SSE-backed guest list, so a seat move on
  // another device updates the cards without a reload (same as the dashboard).
  let livePax = $derived.by(() => {
    const map: Record<string, number> = {};
    for (const g of $guestList) if (g.tableId) map[g.tableId] = (map[g.tableId] ?? 0) + g.pax;
    return map;
  });
  let liveHighestSeat = $derived.by(() => {
    const map: Record<string, number> = {};
    for (const [tableId, guests] of Object.entries(groupGuestsByTable($guestList))) {
      map[tableId] = highestOccupiedSeat(guests);
    }
    return map;
  });
  // Ready, even if empty, means the store is authoritative: a stale snapshot
  // must not leak a deleted guest or an outdated seat into the floor.
  let guestListSeeded = $derived($guestLoadState === 'ready');

  function getOcc(tableId: string): { occupied: number; percentage: number; highestSeat: number } {
    const occ = occupancy[tableId];
    const capacity = occ?.capacity ?? 0;
    // A cold or failed guest seed leaves the store not ready: trust the snapshot.
    const highestSeat = guestListSeeded ? (liveHighestSeat[tableId] ?? 0) : (occ?.highestSeat ?? 0);
    const occupied = guestListSeeded ? (livePax[tableId] ?? 0) : (occ?.occupied ?? 0);
    return { occupied, percentage: capacity > 0 ? Math.round((occupied / capacity) * 100) : 0, highestSeat };
  }

  function openCreate() {
    if (tables.length >= LIMITS.maxLayoutTables) {
      addToast(`Table limit reached (max ${LIMITS.maxLayoutTables})`, 'error');
      return;
    }
    editingTable = null;
    formName = '';
    formCapacity = 10;
    formVip = false;
    formBaseline = { name: formName, isVip: formVip, capacity: formCapacity };
    showDrawer = true;
  }

  function openEdit(table: BanquetTable) {
    // Focus the trigger first: the menu item goes away in the same flush, and the
    // drawer's trapFocus would capture the removed item as its return target.
    menuReturnFocus?.focus();
    contextMenu = null;
    editingTable = table;
    formName = table.name;
    formCapacity = table.capacity;
    formVip = table.isVip;
    formBaseline = { name: formName, isVip: formVip, capacity: formCapacity };
    showDrawer = true;
    // Best-effort floor refresh; the save reads fresh coordinates itself.
    loadData().catch(() => {});
  }

  function closeDrawer() {
    showDrawer = false;
    editingTable = null;
  }

  async function handleSave() {
    // A route switch mid-save must not write this form into the new wedding.
    const forWid = wid;
    saving = true;
    // The drawer may close (nulling editingTable) while the request is in flight.
    const id = editingTable?.id;
    try {
      let target: BanquetTable | null = null;
      if (id) {
        // Another device may have moved the table: read before writing so the save
        // cannot put stale x/y/degree over it.
        try {
          await loadData();
        } catch {
          addToast('Could not refresh the table; save cancelled. Retry.', 'error');
          return;
        }
        if (forWid !== wid) return;
        target = tables.find(t => t.id === id) ?? null;
        if (!target) {
          addToast('Table no longer exists', 'error');
          closeDrawer();
          return;
        }
      }
      const pos = defaultSlot(tables);
      // Untouched fields keep the refreshed server values, not the ones the
      // drawer was opened with.
      const name = formName !== formBaseline.name ? formName : (target?.name ?? formName);
      const isVip = formVip !== formBaseline.isVip ? formVip : (target ? target.isVip : formVip);
      const capacity = formCapacity !== formBaseline.capacity ? formCapacity : (target?.capacity ?? formCapacity);
      const data: TableCreateData = {
        name: name || nextTableName(tables),
        capacity,
        x: target ? target.x : pos.x,
        y: target ? target.y : pos.y,
        degree: target ? target.degree : 0,
        isVip,
      };
      if (target) {
        const updated = await updateTable(forWid, target.id, data);
        if (forWid !== wid) return;
        tables = tables.map(t => t.id === updated.id ? updated : t);
        publishTables(forWid);
        addToast('Table updated', 'success');
      } else {
        const created = await createTable(forWid, data);
        if (forWid !== wid) return;
        tables = [...tables, created];
        publishTables(forWid);
        addToast('Table created', 'success');
      }
      drawerSaved = true;
      closeDrawer();
    } catch (e: any) {
      addToast(isNetworkError(e) ? 'Tables need a connection to save' : (e.message ?? 'Save failed'), 'error');
    } finally {
      saving = false;
    }
  }

  function requestDelete(table: BanquetTable) {
    // Restore focus to the trigger before the confirm dialog takes over.
    menuReturnFocus?.focus();
    contextMenu = null;
    deleteTarget = table;
    showDeleteConfirm = true;
  }

  async function confirmDelete() {
    const target = deleteTarget;
    if (!target) return;
    showDeleteConfirm = false;
    await handleDelete(target);
    // A dialog reopened for the same table while this ran must keep its target.
    if (!showDeleteConfirm) deleteTarget = null;
  }

  async function handleDelete(table: BanquetTable) {
    // The delete belongs to the wedding it started in, as does the list it updates.
    const forWid = wid;
    try {
      await deleteTable(forWid, table.id);
      if (forWid !== wid) return;
      tables = tables.filter(t => t.id !== table.id);
      publishTables(forWid);
      addToast(`Table ${table.name} deleted`, 'info');
    } catch (e: any) {
      addToast(e.message ?? 'Delete failed', 'error');
    }
  }

  function handleCtx(e: MouseEvent, table: BanquetTable) {
    e.preventDefault();
    menuReturnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    let { clientX: x, clientY: y } = e;
    // Keyboard activation (Enter/Space on the trigger) reports (0,0): anchor
    // the menu to the trigger instead of the top-left corner.
    if (x === 0 && y === 0 && e.currentTarget instanceof Element) {
      const r = e.currentTarget.getBoundingClientRect();
      x = r.left;
      y = r.bottom;
    }
    contextMenu = { x, y, table };
  }

  function menuKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') { e.stopPropagation(); contextMenu = null; }
    // Tab leaves the menu entirely instead of walking behind the overlay.
    else if (e.key === 'Tab') contextMenu = null;
    else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const items = [...(contextMenuEl?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
      if (!items.length) return;
      const i = items.indexOf(document.activeElement as HTMLElement);
      const next = e.key === 'ArrowDown' ? (i + 1) % items.length : (i <= 0 ? items.length - 1 : i - 1);
      items[next]?.focus();
    }
  }

  // Keyboard path: focus the first item on open, restore the trigger on close
  // unless a dialog (drawer/confirm) took over focus.
  $effect(() => {
    if (contextMenu) {
      contextMenuEl?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
    } else if (menuReturnFocus) {
      if (!document.querySelector('[role="dialog"]')) menuReturnFocus.focus();
      menuReturnFocus = null;
    }
  });

  function getMenuStyle(x: number, y: number): string {
    const vw = typeof window !== 'undefined' ? window.innerWidth : 1024;
    const vh = typeof window !== 'undefined' ? window.innerHeight : 768;
    const left = x + menuWidth > vw ? x - menuWidth : x;
    const top = y + menuHeight > vh ? y - menuHeight : y;
    return `left: ${Math.max(0, left)}px; top: ${Math.max(0, top)}px;`;
  }

  async function handleSaveLayout(editTables: BanquetTable[], editElements: HallElement[], hw: number, hh: number, knownElementIds: string[] | undefined) {
    // The save and every write after it belong to the wedding it started in.
    const forWid = wid;
    try {
      await saveLayout(forWid, {
        hallWidth: hw,
        hallHeight: hh,
        tables: editTables.map(t => ({ id: t.id, x: t.x, y: t.y, degree: t.degree, capacity: t.capacity, isVip: t.isVip })),
        elements: editElements,
        knownElementIds,
      });
    } catch (e: any) {
      if (forWid !== wid) return;
      addToast(e.message ?? 'Save failed', 'error');
      return;
    }
    if (forWid !== wid) return;
    addToast('Layout saved', 'success');
    // The layout is already saved: a refresh failure must not read as a failed save.
    try {
      await loadData();
    } catch (e: any) {
      if (forWid !== wid) return;
      addToast('Layout saved; refresh failed', 'error');
    }
    if (forWid !== wid) return;
    // After the reload: leaving edit mode first shows the stale layout.
    editMode = false;
  }

  function handleCancelEdit() {
    editMode = false;
  }

  async function retry() {
    // A stale rejection must not replace the new wedding's tables with the error panel.
    const forWid = wid;
    loading = true;
    tablesError = null;
    try {
      await loadData();
    } catch (e: any) {
      if (forWid !== wid) return;
      tablesError = e.message ?? 'Failed to load tables';
      addToast(tablesError ?? 'Failed to load tables', 'error');
    } finally {
      if (forWid === wid) loading = false;
    }
  }

  // The route can change without remounting this page; clear the previous
  // wedding's drawer, menu and delete target before reloading.
  $effect(() => {
    if (!wid) return;
    editMode = false;
    showDrawer = false;
    editingTable = null;
    contextMenu = null;
    showDeleteConfirm = false;
    deleteTarget = null;
    formBaseline = { name: '', isVip: false, capacity: 0 };
    retry();
  });
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Tables` : 'Tables – WeddingDB'}</title></svelte:head>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<!-- svelte-ignore a11y_click_events_have_key_events -->
<div class="p-4 sm:p-7 max-w-[1400px]" onclick={() => contextMenu = null}>
  <div class="flex items-center justify-between mb-6">
    <div>
      <h1 class="text-xl font-bold text-gray-900" style="letter-spacing: -0.02em;">Banquet Tables</h1>
      <p class="text-sm text-gray-500 mt-0.5">Overview of all {(tables ?? []).length} tables</p>
    </div>
    <div class="flex items-center gap-1.5 sm:gap-2">
      <!-- Edit mode ends only through the HallMap Save/Cancel, which guard unsaved edits; a table change would reset them. -->
      {#if !editMode}
        <button onclick={() => editMode = true} class="px-2.5 sm:px-4 py-1.5 sm:py-2.5 min-h-11 border border-black/[0.06] bg-white/90 rounded-xl text-xs sm:text-sm font-semibold hover:bg-gray-50 transition-colors flex items-center gap-1.5 sm:gap-2">
          <Map class="w-3.5 h-3.5 sm:w-4 sm:h-4" /> <span class="hidden sm:inline">Edit Layout</span><span class="sm:hidden">Layout</span>
        </button>
        <button onclick={openCreate} class="px-2.5 sm:px-4 py-1.5 sm:py-2.5 min-h-11 bg-red text-white rounded-xl text-xs sm:text-sm font-semibold hover:bg-red-light transition-colors flex items-center gap-1.5 sm:gap-2">
          <Plus class="w-3.5 h-3.5 sm:w-4 sm:h-4" /> <span class="hidden sm:inline">Add Table</span><span class="sm:hidden">Add</span>
        </button>
      {/if}
      <button onclick={() => goto(`/${wid}/seating`)} class="px-2.5 sm:px-4 py-1.5 sm:py-2.5 min-h-11 border border-black/[0.06] bg-white/90 rounded-xl text-xs sm:text-sm font-semibold hover:bg-gray-50 transition-colors flex items-center gap-1.5 sm:gap-2">
        <Users class="w-3.5 h-3.5 sm:w-4 sm:h-4" /> <span class="hidden sm:inline">Manage Seating</span><span class="sm:hidden">Seating</span>
      </button>
    </div>
  </div>

  {#if editMode}
    <div class="mb-4 rounded-2xl overflow-hidden border border-gray-200 flex flex-col" style="height: 600px;">
      <HallMap
        mode="edit"
        {tables}
        {elements}
        {hallWidth}
        {hallHeight}
        {tableGuests}
        onSaveLayout={handleSaveLayout}
        onCancelEdit={handleCancelEdit}
      />
    </div>
  {/if}

  {#if loading}
    <div class="grid {gridCols} gap-4">
      {#each Array(8) as _, i}
        <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-5 flex flex-col items-center gap-3 animate-pulse">
          <div class="w-14 h-14 bg-gray-100 rounded-full"></div>
          <div class="text-center space-y-1.5">
            <div class="h-4 bg-gray-100 rounded w-16 mx-auto"></div>
            <div class="h-3 bg-gray-100 rounded w-20 mx-auto"></div>
          </div>
        </div>
      {/each}
    </div>
  {:else if tablesError}
    <div class="flex flex-col items-center justify-center py-20 text-center">
      <div class="w-16 h-16 bg-red-50 rounded-full flex items-center justify-center mb-4">
        <AlertCircle class="w-8 h-8 text-red" />
      </div>
      <p class="text-red font-medium">Failed to load tables</p>
      <p class="text-sm text-gray-500 mt-1 mb-4">{tablesError}</p>
      <button onclick={() => retry()} class="px-4 py-2 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors">
        Retry
      </button>
    </div>
  {:else if (tables ?? []).length === 0}
    <div class="flex flex-col items-center justify-center py-20 text-center">
      <div class="w-16 h-16 bg-gray-100 rounded-full flex items-center justify-center mb-4">
        <Users class="w-8 h-8 text-gray-500" />
      </div>
      <p class="text-gray-500 font-medium">No tables yet</p>
      <p class="text-sm text-gray-500 mt-1 mb-4">Add your first banquet table to get started.</p>
      {#if !editMode}
        <button onclick={openCreate} class="px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors flex items-center gap-2">
          <Plus class="w-4 h-4" /> Add Table
        </button>
      {/if}
    </div>
  {:else}
    <div class="grid {gridCols} gap-4">
      {#each sortedTables as table (table.id)}
        {@const occ = getOcc(table.id)}
        <!-- svelte-ignore a11y_no_static_element_interactions -->
        <div
          oncontextmenu={(e) => { if (!editMode) handleCtx(e, table); }}
          class="relative group"
        >
          <!-- Three-dot menu, a sibling of the card button: a button cannot nest another -->
          {#if !editMode}
            <button
              onclick={(e) => { e.stopPropagation(); handleCtx(e, table); }}
              class="absolute top-2 right-2 z-10 p-1.5 rounded-lg opacity-100 sm:opacity-0 sm:group-hover:opacity-100 focus-visible:opacity-100 hover:bg-gray-100 transition-all"
              aria-label="Table options"
            >
              <MoreVertical class="w-4 h-4 text-gray-500" />
            </button>
          {/if}

          <button
            type="button"
            onclick={() => goto(`/${wid}/seating?table=${table.id}`)}
            class={cn(
              "w-full bg-white/90 backdrop-blur-xl border rounded-2xl p-3 sm:p-5 flex flex-col items-center gap-2 sm:gap-3 transition-all cursor-pointer",
              table.isVip ? "border-gold-200 hover:border-gold hover:shadow-lg hover:-translate-y-0.5" : "border-black/[0.06] hover:border-gold/30 hover:shadow-lg hover:-translate-y-0.5"
            )}
          >
            <!-- Occupancy Ring -->
            <div class="relative">
              <svg class="w-11 h-11 sm:w-14 sm:h-14" viewBox="0 0 56 56">
                <circle cx="28" cy="28" r={RING_R} fill="none" stroke="#F3F4F6" stroke-width="5" />
                <circle
                  cx="28" cy="28" r={RING_R}
                  fill="none"
                  stroke={occ.percentage >= 90 ? '#A11217' : occ.percentage >= 60 ? '#D4AF37' : '#059669'}
                  stroke-width="5"
                  stroke-dasharray={RING_CIRCUM}
                  stroke-dashoffset={RING_CIRCUM * (1 - occ.percentage / 100)}
                  stroke-linecap="round"
                  class="transition-all duration-700"
                  style="transform: rotate(-90deg); transform-origin: center;"
                />
                <text x="28" y="28" text-anchor="middle" dominant-baseline="central"
                  class="font-bold text-gray-800 group-hover:text-red transition-colors"
                  font-size="15"
                >{tableName(table.id, tables, 'Unnamed table')}</text>
              </svg>
            </div>

            <div class="text-center">
              <div class="font-semibold text-xs sm:text-sm text-gray-800">{tableName(table.id, tables, 'Unnamed table')}</div>
              <div class="text-xs sm:text-xs text-gray-500">{occ.occupied}/{table.capacity} seats</div>
            </div>

            {#if table.isVip}
              <span class="inline-flex items-center gap-1 px-2 py-0.5 bg-gold-50 text-gold-ink border border-gold-200 rounded-full text-[11px] font-bold">
                <Star class="w-3 h-3 fill-gold" /> VIP
              </span>
            {/if}
          </button>
        </div>
      {/each}
    </div>
  {/if}
</div>

<!-- Context Menu -->
{#if contextMenu}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <div class="fixed inset-0 z-[599]" onclick={() => contextMenu = null} role="presentation"></div>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <div bind:this={contextMenuEl} role="menu" aria-label="Table actions" tabindex="-1" onclick={(e) => e.stopPropagation()}
    class="fixed z-[600] bg-white/95 backdrop-blur-xl border border-black/[0.06] rounded-xl shadow-xl py-1.5 min-w-[180px]"
    style={getMenuStyle(contextMenu.x, contextMenu.y)} onkeydown={menuKeydown}>
    <button type="button" role="menuitem" class="w-full flex items-center gap-2.5 px-4 py-2 text-sm text-gray-700 hover:bg-gray-50" onclick={() => openEdit(contextMenu!.table)}>
      <Pencil class="w-4 h-4" /> Edit
    </button>
    <hr class="my-1 border-gray-100" />
    <button type="button" role="menuitem" class="w-full flex items-center gap-2.5 px-4 py-2 text-sm text-red hover:bg-red-50" onclick={() => requestDelete(contextMenu!.table)}>
      <Trash2 class="w-4 h-4" /> Delete
    </button>
  </div>
{/if}

<ConfirmDialog
  open={showDeleteConfirm}
  title="Delete Table"
  message={`Delete table ${deleteTarget?.name ?? ''}? Guests seated at this table will be unassigned. This cannot be undone.`}
  confirmLabel="Delete"
  cancelLabel="Cancel"
  variant="danger"
  onConfirm={confirmDelete}
  onCancel={() => { showDeleteConfirm = false; deleteTarget = null; }}
/>

<!-- Add/Edit Drawer -->
{#if showDrawer}
  <TableDrawer
    title={editingTable ? 'Edit Table' : 'Add Table'}
    bind:name={formName}
    bind:capacity={formCapacity}
    bind:isVip={formVip}
    occupied={drawerOccupied}
    seatedFloor={drawerSeatedFloor}
    {saving}
    startEditing={!editingTable}
    dirty={formName !== formBaseline.name || formCapacity !== formBaseline.capacity || formVip !== formBaseline.isVip}
    onSave={handleSave}
    onClose={closeDrawer}
  />
{/if}
