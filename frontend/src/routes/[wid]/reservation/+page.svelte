<script lang="ts">
  import { page } from '$app/state';
  let wid = $derived(page.params.wid ?? '');
  import { addToast } from '#lib/stores/index.ts';
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { goto, beforeNavigate } from '$app/navigation';
  import { onMount } from 'svelte';
  import { cn } from '#lib/utils/index.ts';
  import CheckCircle2 from 'lucide-svelte/icons/check-circle-2';
import AlertCircle from 'lucide-svelte/icons/alert-circle';
  import { createGuest } from '#lib/api/guests.ts';
  import { guestList, tablesRevision } from '#lib/stores/guestEvents.ts';
  import { listTables } from '#lib/api/tables.ts';
  import { getLayout } from '#lib/api/layout.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { tableName } from '#lib/utils/tableName.ts';
  import { DIETARY_OPTIONS } from '#lib/utils/dietary.ts';
  import { reservationSchema as schema, seatSelectionError, closestEmptySeats, seatOccupant, tableHeadcount, reservationDirty, type ReservationForm as FormData } from '#lib/utils/reservation.ts';
  import type { BanquetTable, Guest, HallElement } from '#lib/types/index.ts';
  import HallMap from '#lib/components/seating/HallMap.svelte';

  let apiTables = $state<BanquetTable[]>([]);
  // Seeded by the [wid] layout over SSE, so a seat taken elsewhere shows here.
  let apiGuests = $derived([...$guestList]);
  let elements = $state<HallElement[]>([]);
  let hallWidth = $state(860);
  let hallHeight = $state(1000);
  let errored = $state(false);

  async function loadData() {
    const forWid = wid;
    try {
      const [tablesRes, layout] = await Promise.all([listTables(forWid), getLayout(forWid)]);
      // A newer route already reloaded: keep the old wedding off this form.
      if (forWid !== wid) return;
      apiTables = tablesRes;
      elements = layout.elements;
      hallWidth = layout.hallWidth;
      hallHeight = layout.hallHeight;
    } catch {
      if (forWid !== wid) return;
      errored = true;
      addToast('Failed to load data', 'error');
    }
  }

  $effect(() => {
    if (!wid) return;
    errored = false;
    apiTables = [];
    elements = [];
    form.tableId = null;
    form.seatNumbers = [];
    void loadData();
  });

  let tableGuests = $derived.by(() => {
    const obj: Record<string, Guest[]> = {};
    for (const g of apiGuests) {
      if (g.tableId === null) continue;
      const key = String(g.tableId);
      if (!obj[key]) obj[key] = [];
      obj[key].push(g);
    }
    return obj;
  });

  function findClosestEmptySeats(tableId: string, count: number): number[] {
    const table = apiTables.find(t => t.id === tableId);
    if (!table) return [];
    const occupied = new Set(
      apiGuests
        .filter(g => g.tableId === tableId && g.seatNumber !== null)
        .flatMap(g => Array.from({ length: g.pax }, (_, i) => g.seatNumber! + i))
    );
    return closestEmptySeats(table.capacity, occupied, count, tableHeadcount(apiGuests, tableId));
  }

  function handleSeatClick(tableId: string, seatNum: number, guest: Guest | null) {
    if (guest) return;
    const sameTable = form.tableId === tableId;
    // Dropping a pick is always allowed; adding one must fit the headcount,
    // since the server caps the table by total pax, seated or not.
    if (!(sameTable && isSeatSelected(seatNum))) {
      const table = apiTables.find(t => t.id === tableId);
      const headcount = tableHeadcount(apiGuests, tableId);
      // The Pax box is bound live and can be empty: clamp it, or the sum is NaN
      // and a full table never reports it.
      if (table && headcount + clampPax(form.pax) > table.capacity) {
        addToast(`Table is full: ${headcount} of ${table.capacity} pax already on it`, 'error');
        return;
      }
    }
    if (sameTable) {
      toggleSeat(seatNum);
    } else {
      form.tableId = tableId;
      form.seatNumbers = [seatNum];
    }
  }

  function handleTableClick(id: string) {
    const pax = clampPax(form.pax);
    const headcount = tableHeadcount(apiGuests, id);
    const table = apiTables.find(t => t.id === id);
    if (table && headcount + pax > table.capacity) {
      addToast(`Table is full: ${headcount} of ${table.capacity} pax already on it`, 'error');
      return;
    }
    form.tableId = id;
    form.seatNumbers = findClosestEmptySeats(id, pax);
  }

  const INITIAL_FORM: FormData = {
    name: '',
    email: '',
    pax: 1,
    rsvp: 'pending',
    tableId: null,
    seatNumbers: [],
    dietary: [],
    notes: '',
    isVip: false,
  };

  let form = $state<FormData>({ ...INITIAL_FORM });
  // Set once the guest is created: the page navigates away with no prompt.
  let saved = $state(false);

  function isDirty(): boolean {
    return reservationDirty(form, INITIAL_FORM);
  }

  beforeNavigate((nav) => {
    if (isSubmitting || saved || !isDirty()) return;
    if (!confirm('Discard unsaved reservation?')) nav.cancel();
  });

  // Reload/close: beforeNavigate only sees in-app navigation.
  onMount(() => {
    const warn = (e: BeforeUnloadEvent) => {
      if (!isSubmitting && !saved && isDirty()) e.preventDefault();
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  });

  let errors = $state<Record<string, string>>({});
  let errorAnnouncement = $state('');
  let isSubmitting = $state(false);

  // Another device changed a table or the layout: refresh the map, but never
  // while the form is being submitted. The effect re-runs once it settles.
  let lastTablesRevision = $tablesRevision;
  $effect(() => {
    const rev = $tablesRevision;
    if (rev === lastTablesRevision || isSubmitting) return;
    lastTablesRevision = rev;
    void loadData();
  });

  function getSeatGuestLocal(tableId: string, seatNum: number): Guest | undefined {
    return seatOccupant(apiGuests, tableId, seatNum);
  }

  function isSeatAvailable(seatNum: number): boolean {
    if (!form.tableId) return false;
    return getSeatGuestLocal(form.tableId, seatNum) === undefined;
  }

  function isSeatSelected(seatNum: number): boolean {
    return form.seatNumbers?.includes(seatNum) ?? false;
  }

  function toggleSeat(seatNum: number) {
    if (!isSeatAvailable(seatNum) && !isSeatSelected(seatNum)) return;
    const current = form.seatNumbers ?? [];
    if (isSeatSelected(seatNum)) {
      form.seatNumbers = current.filter(s => s !== seatNum);
    } else {
      if (current.length >= form.pax) return; // max pax seats
      // Keep picks contiguous: a seat that is not max+1 restarts the run,
      // otherwise scattered picks would silently collapse server-side
      // (only the first seat of the run is sent).
      const max = current.length ? Math.max(...current) : 0;
      if (current.length > 0 && seatNum !== max + 1) {
        form.seatNumbers = [seatNum];
      } else {
        form.seatNumbers = [...current, seatNum].sort((a, b) => a - b);
      }
    }
  }

  // Reset seat selection when table or pax changes
  function onTableChange(tableId: string | null) {
    form.tableId = tableId;
    form.seatNumbers = tableId ? findClosestEmptySeats(tableId, form.pax) : [];
  }

  function onPaxChange(pax: number) {
    form.pax = pax;
    if (form.tableId) {
      // Re-select closest empty seats for new pax
      form.seatNumbers = findClosestEmptySeats(form.tableId, pax);
    } else if (form.seatNumbers && form.seatNumbers.length > pax) {
      form.seatNumbers = form.seatNumbers.slice(0, pax);
    }
  }

  // The Pax box is bound live, so it can hold an empty or half-typed value;
  // clamp only once the value is committed, never while the user types.
  function clampPax(value: unknown): number {
    const n = Math.trunc(Number(value));
    if (!Number.isFinite(n)) return 1;
    return Math.min(LIMITS.guestPax, Math.max(1, n));
  }

  function validate() {
    // The API rejects a whitespace-only name and stores a padded one verbatim;
    // trim here so validation, submit and the toast all see the same value.
    form.name = form.name.trim();
    form.pax = clampPax(form.pax);
    const fieldErrors: Record<string, string> = {};
    const result = schema.safeParse(form);
    if (!result.success) {
      for (const issue of result.error.issues) {
        const field = issue.path[0] as string;
        if (!fieldErrors[field]) fieldErrors[field] = issue.message;
      }
    }
    const seatError = seatSelectionError(form);
    if (seatError) fieldErrors.seatNumbers = seatError;
    // The store is live: someone may have taken a shown seat since it was picked.
    else if (form.tableId && form.seatNumbers?.some(seat => getSeatGuestLocal(form.tableId!, seat))) {
      fieldErrors.seatNumbers = 'Seat(s) now taken; pick again';
    }
    // Capacity counts every pax on the table, seated or not, so seats alone
    // can look free while the server answers "table is full".
    const table = form.tableId ? apiTables.find(t => t.id === form.tableId) : undefined;
    if (table) {
      const headcount = tableHeadcount(apiGuests, form.tableId!);
      const party = form.seatNumbers?.length || form.pax;
      if (headcount + party > table.capacity) {
        fieldErrors.seatNumbers = `Table is full: ${headcount} of ${table.capacity} pax already on it, no room for ${party}`;
      }
    }
    errors = fieldErrors;
    errorAnnouncement = Object.values(fieldErrors)[0] ?? '';
    return Object.keys(fieldErrors).length === 0;
  }

  function toggleDietary(id: string) {
    form.dietary = form.dietary?.includes(id)
      ? form.dietary.filter(d => d !== id)
      : [...(form.dietary ?? []), id];
  }

  async function handleSubmit() {
    if (!validate()) {
      // Announce and move focus to the first invalid field for keyboard and
      // screen-reader users; the red text alone is easy to miss.
      const firstId = errors.name ? 'name' : errors.email ? 'email' : errors.pax ? 'pax' : errors.seatNumbers ? 'table' : null;
      if (firstId) document.getElementById(firstId)?.focus();
      return;
    }
    isSubmitting = true;
    try {
        const firstSeat = form.seatNumbers?.[0] ?? null;

      const { status } = await createGuest(wid, {
        name: form.name,
        email: form.email || undefined,
        // The typed headcount is the guest's pax. Seats only have to cover it
        // (seatSelectionError), so sending the seat count would rewrite it.
        pax: form.pax,
        rsvp: form.rsvp,
        tableId: form.tableId,
        seatNum: firstSeat,
        notes: form.notes ?? '',
        dietary: form.dietary ?? [],
        isVip: form.isVip ?? false,
      });
      
      if (status === 'queued') addToast(`Reservation for ${form.name} queued offline; not saved yet`, 'info');
      else addToast(`Reservation for ${form.name} saved successfully`, 'success');
      saved = true;
      goto(`/${wid}/guests`);
    } catch (e) {
      addToast(e instanceof Error ? e.message : 'Failed to save reservation', 'error');
    } finally {
      isSubmitting = false;
    }
  }
</script>

  <svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Reservation` : 'Reservation – WeddingDB'}</title></svelte:head>


<div class="flex flex-col sm:flex-row flex-1 min-h-0 min-w-0">
  {#if errored}
    <div class="p-4 border-b border-black/[0.06]">
      <p class="text-sm text-gray-600 mb-2">Could not load the hall map.</p>
      <button
        class="px-4 py-2 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors"
        onclick={() => { errored = false; void loadData(); }}
      >Retry</button>
    </div>
  {/if}
  <!-- Left: Hall Map (hidden on mobile, shown on desktop) -->
  <div class="hidden sm:flex flex-1 min-w-0 min-h-0 flex-col relative">
    {#if apiTables.length > 0}
      <HallMap
        tables={apiTables}
        {elements}
        {hallWidth}
        {hallHeight}
        tableGuests={tableGuests}
        selectedTableId={form.tableId}
        onTableClick={handleTableClick}
        onSeatClick={handleSeatClick}
      />
    {/if}
  </div>

  <!-- Right: Form -->
  <div class="flex-1 min-w-0 min-h-0 sm:w-full sm:max-w-lg bg-white/90 backdrop-blur-xl sm:border-l border-black/[0.06] overflow-y-auto">
    <div class="p-6">
      <div class="mb-6">
        <h1 class="text-xl font-bold text-gray-900">New Reservation</h1>
        <p class="text-sm text-gray-500 mt-0.5">Add a new guest reservation</p>
      </div>

      <form onsubmit={(e) => { e.preventDefault(); handleSubmit(); }} class="space-y-5">
        <div class="sr-only" role="alert" aria-live="assertive">{errorAnnouncement}</div>
        <!-- Name -->
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label for="name" class="block text-sm font-semibold text-gray-700 mb-1.5">Full Name *</label>
            <input
              id="name"
              type="text"
              bind:value={form.name}
              maxlength={LIMITS.name}
              aria-invalid={errors.name ? 'true' : undefined}
              aria-describedby={errors.name ? 'name-error' : undefined}
              class={cn("w-full px-4 py-2.5 border rounded-xl text-sm bg-white outline-none transition-all",
                errors.name ? "border-red focus:ring-2 focus:ring-red/15" : "border-gray-200 focus:border-gold focus:ring-2 focus:ring-gold/15"
              )}
              placeholder="Guest name"
            />
            {#if errors.name}
              <p id="name-error" class="mt-1 text-xs text-red flex items-center gap-1"><AlertCircle class="w-3 h-3" />{errors.name}</p>
            {/if}
          </div>
        </div>

        <!-- Email + Pax -->
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label for="email" class="block text-sm font-semibold text-gray-700 mb-1.5">Email</label>
            <input
              id="email"
              type="email"
              bind:value={form.email}
              maxlength={LIMITS.email}
              aria-invalid={errors.email ? 'true' : undefined}
              aria-describedby={errors.email ? 'email-error' : undefined}
              class={cn("w-full px-4 py-2.5 border rounded-xl text-sm bg-white outline-none transition-all",
                errors.email ? "border-red focus:ring-2 focus:ring-red/15" : "border-gray-200 focus:border-gold focus:ring-2 focus:ring-gold/15"
              )}
              placeholder="Optional"
            />
            {#if errors.email}
              <p id="email-error" class="mt-1 text-xs text-red flex items-center gap-1"><AlertCircle class="w-3 h-3" />{errors.email}</p>
            {/if}
          </div>
          <div>
            <label for="pax" class="block text-sm font-semibold text-gray-700 mb-1.5">Pax *</label>
            <input
              id="pax"
              type="number"
              min="1"
              max={LIMITS.guestPax}
              bind:value={form.pax}
              oninput={(e) => {
                // Leave the box as typed; only a usable value re-picks seats.
                const n = Number(e.currentTarget.value);
                if (Number.isInteger(n) && n >= 1) onPaxChange(Math.min(n, LIMITS.guestPax));
              }}
              onblur={() => { form.pax = clampPax(form.pax); }}
              aria-invalid={errors.pax ? 'true' : undefined}
              aria-describedby={errors.pax ? 'pax-error' : undefined}
              class={cn("w-full px-4 py-2.5 border rounded-xl text-sm bg-white outline-none transition-all",
                errors.pax ? "border-red focus:ring-2 focus:ring-red/15" : "border-gray-200 focus:border-gold focus:ring-2 focus:ring-gold/15"
              )}
            />
            {#if errors.pax}
              <p id="pax-error" class="mt-1 text-xs text-red flex items-center gap-1"><AlertCircle class="w-3 h-3" />{errors.pax}</p>
            {/if}
          </div>
        </div>

        <!-- Table Assignment -->
        <div>
          <label for="table" class="block text-sm font-semibold text-gray-700 mb-1.5">Assign Table</label>
          <select
            id="table"
            value={form.tableId ?? ''}
            onchange={(e) => onTableChange(e.currentTarget.value || null)}
            class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-gold focus:ring-2 focus:ring-gold/15 outline-none transition-all"
          >
            <option value="">No table (unassigned)</option>
            {#each apiTables as t}
              {@const tg = tableGuests[String(t.id)] ?? []}
              {@const occ = { occupied: tg.reduce((sum, g) => sum + g.pax, 0), capacity: t.capacity }}
              <option value={t.id}>
                {tableName(t.id, apiTables, 'Unnamed table')} {t.isVip ? '★' : ''} – {occ.occupied}/{occ.capacity} seats
              </option>
            {/each}
          </select>
          {#if apiTables.length === 0 && !errored}
            <p class="mt-1.5 text-xs text-gray-500">
              No tables yet. <a href="/{wid}/tables" class="text-red font-medium hover:underline">Add tables</a>.
            </p>
          {/if}
        </div>

        <!-- Seat info (from map selection) -->
        {#if form.tableId && form.seatNumbers && form.seatNumbers.length > 0}
          <div class="bg-gold-50 border border-gold/30 rounded-xl p-3 text-sm">
            <span class="font-semibold text-gray-700">Selected seats:</span>
            <span class="text-gold-ink font-medium">{form.seatNumbers.join(', ')}</span>
            <span class="text-gray-500 ml-1">({form.seatNumbers.length} of {form.pax})</span>
          </div>
        {/if}

        {#if errors.seatNumbers}
          <p class="text-xs text-red flex items-center gap-1" role="alert"><AlertCircle class="w-3 h-3" />{errors.seatNumbers}</p>
        {/if}

        <!-- RSVP -->
        <div>
          <!-- svelte-ignore a11y_label_has_associated_control -->
          <label class="block text-sm font-semibold text-gray-700 mb-2">RSVP Status *</label>
          <div class="flex gap-3 flex-wrap sm:flex-nowrap">
            {#each [
              { value: 'confirmed', label: 'Confirmed', color: 'emerald' },
              { value: 'pending', label: 'Pending', color: 'gold' },
              { value: 'declined', label: 'Declined', color: 'red' },
            ] as opt}
              <button
                type="button"
                aria-pressed={form.rsvp === opt.value}
                onclick={() => form.rsvp = opt.value as FormData['rsvp']}
                class={cn(
                  "flex-1 py-2.5 rounded-xl text-sm font-semibold border-2 transition-all",
                  form.rsvp === opt.value
                    ? opt.color === 'emerald' ? "bg-emerald-50 border-emerald-400 text-emerald-700" :
                      opt.color === 'gold' ? "bg-gold-50 border-gold text-gold-ink" :
                      "bg-red-50 border-red text-red"
                    : "bg-white border-gray-200 text-gray-600 hover:border-gray-300"
                )}
              >
                {opt.label}
              </button>
            {/each}
          </div>
        </div>

        <!-- Dietary -->
        <div>
          <!-- svelte-ignore a11y_label_has_associated_control -->
          <label class="block text-sm font-semibold text-gray-700 mb-2">Dietary Restrictions</label>
          <div class="flex flex-wrap gap-2">
            {#each DIETARY_OPTIONS as opt}
              <button
                type="button"
                aria-pressed={form.dietary?.includes(opt.id) ?? false}
                onclick={() => toggleDietary(opt.id)}
                class={cn(
                  "px-3.5 py-2 rounded-xl text-sm font-medium border transition-all",
                  form.dietary?.includes(opt.id)
                    ? "bg-gold-50 border-gold text-gold-ink"
                    : "bg-white border-gray-200 text-gray-600 hover:border-gray-300"
                )}
              >
                {opt.label}
              </button>
            {/each}
          </div>
        </div>

        <!-- VIP -->
        <div class="flex items-center gap-3">
          <label class="relative inline-flex items-center cursor-pointer">
            <input type="checkbox" aria-label="VIP Guest" bind:checked={form.isVip} class="sr-only peer" />
            <div class="w-11 h-6 bg-gray-200 rounded-full peer peer-checked:bg-gold transition-colors after:content-[''] after:absolute after:top-0.5 after:left-[2px] after:bg-white after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:after:translate-x-full"></div>
          </label>
          <span class="text-sm font-semibold text-gray-700">VIP Guest</span>
        </div>

        <!-- Notes -->
        <div>
          <label for="notes" class="block text-sm font-semibold text-gray-700 mb-1.5">Notes</label>
          <textarea
            id="notes"
            bind:value={form.notes}
            maxlength={LIMITS.guestNotes}
            rows="3"
            class="w-full px-4 py-3 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all resize-none min-h-[80px]"
            placeholder="Any special requirements or notes..."
          ></textarea>
        </div>

        <!-- Submit -->
        <div class="flex gap-3 pt-2">
          <button
            type="submit"
            disabled={isSubmitting}
            class="flex-1 py-3 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50 disabled:cursor-not-allowed flex items-center justify-center gap-2"
          >
            {#if isSubmitting}
              <div class="w-4 h-4 border-2 border-white/30 border-t-white rounded-full animate-spin"></div>
              Saving...
            {:else}
              <CheckCircle2 class="w-4 h-4" /> Save Reservation
            {/if}
          </button>
          <button type="button" onclick={() => goto(`/${wid}/guests`)} class="px-6 py-3 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors">
            Cancel
          </button>
        </div>
      </form>
    </div>
  </div>
</div>
