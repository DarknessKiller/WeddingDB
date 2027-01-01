<script lang="ts">
  import { tick } from 'svelte';
  import type { Guest, BanquetTable, RSVPStatus } from '#lib/types/index.ts';
  import { trapFocus, registerEscape } from '#lib/utils/focus.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import X from 'lucide-svelte/icons/x';
import Mail from 'lucide-svelte/icons/mail';
import Utensils from 'lucide-svelte/icons/utensils';
import StickyNote from 'lucide-svelte/icons/sticky-note';
import Banknote from 'lucide-svelte/icons/banknote';
import Gift from 'lucide-svelte/icons/gift';
import Pencil from 'lucide-svelte/icons/pencil';
import Check from 'lucide-svelte/icons/check';
import UserCheck from 'lucide-svelte/icons/user-check';
import CheckCircle2 from 'lucide-svelte/icons/check-circle-2';
import ArrowUpDown from 'lucide-svelte/icons/arrow-up-down';
  import Badge from './Badge.svelte';
  import ConfirmDialog from './ConfirmDialog.svelte';
  import CheckInModal from './CheckInModal.svelte';
  import { getInitials, cn } from '#lib/utils/index.ts';
  import { formatSeatRange } from '#lib/utils/seat.ts';
  import { guestPatch } from '#lib/utils/guestPatch.ts';
  import { guestFormErrors } from '#lib/utils/reservation.ts';
  import { tableName as tableLabel } from '#lib/utils/tableName.ts';
  import { DIETARY_OPTIONS, dietaryId, dietaryLabel } from '#lib/utils/dietary.ts';
  import { addToast } from '#lib/stores/index.ts';
  import { weddingId } from '#lib/stores/weddingId.ts';
  import { guestMap } from '#lib/stores/guestEvents.ts';
  import { updateGuest, createGuest, checkInGuest, checkOutGuest, unassignSeat, getGuest, ConflictError } from '#lib/api/guests.ts';
  import { toGuest } from '#lib/utils/guestTransform.ts';
  import { get } from 'svelte/store';
  import { onMount } from 'svelte';
  import { fade } from 'svelte/transition';
  import { slideOut as drawerSlideOut } from '#lib/utils/motion.ts';

  // Exit: WAAPI slide continuing from the panel's current (possibly mid-drag) transform.
  function outfade(node: HTMLElement) {
    return drawerSlideOut(node, { dir: 'y', duration: 300 });
  }

  let { guest, tables = [], onClose, startEditing = false, createMode = false, showSeatNumbers = false }: { guest?: Guest; tables?: BanquetTable[]; onClose: () => void; startEditing?: boolean; createMode?: boolean; showSeatNumbers?: boolean } = $props();

  onMount(() => registerEscape(requestClose));

  let tableName = $derived(tableLabel(guest?.tableId, tables, 'Table'));

  let editing = $state(false);
  $effect(() => { editing = startEditing || createMode; });
  let saving = $state(false);
  let checkingIn = $state(false);
  let checkingOut = $state(false);

  let localGuest = $state<Guest>();
  $effect(() => { localGuest = guest; });

  let showUnassignConfirm = $state(false);
  let showCheckInModal = $state(false);
  let confirmDiscard = $state(false);

  async function refreshGuest() {
    if (!guest?.id) return;
    const wid = get(weddingId);
    try {
      const fresh = await getGuest(wid, guest.id);
      // Build updated guest without mutating the prop directly
      localGuest = toGuest(fresh);
    } catch {}
  }

  let dragY = $state(0);
  let panelEl = $state<HTMLElement>();
  let editBtnEl = $state<HTMLButtonElement>();
  let checkInBtnEl = $state<HTMLButtonElement>();
  let checkOutBtnEl = $state<HTMLButtonElement>();
  let dragging = $state(false);
  let pendingDrag = $state(false);
  let startY = $state(0);
  // Velocity tracking: last 3 samples for averaging
  const velSamples: { y: number; t: number }[] = [];
  const DISMISS_THRESHOLD = 100;
  const VELOCITY_THRESHOLD = 0.5; // px/ms — a moderate flick
  const RUBBER_BAND = 0.4;
  const DRAG_THRESHOLD = 8; // px before committing to drawer drag vs scroll

  function rubberband(delta: number): number {
    // Progressive resistance: the further you drag, the less it follows
    return (delta * RUBBER_BAND);
  }

  function projectVelocity(velocity: number): number {
    // Apple's exponential decay projection: v/1000 * d/(1-d), d≈0.998
    const d = 0.998;
    return (velocity / 1000) * d / (1 - d);
  }

  function getScrollableBody(panel: EventTarget | null): HTMLElement | null {
    if (panel instanceof HTMLElement) {
      return panel.querySelector('.drawer-body');
    }
    return null;
  }

  function onTouchStart(e: TouchEvent) {
    if (window.innerWidth >= 640) return;
    const panel = e.currentTarget;
    const scroller = getScrollableBody(panel);
    // If inner content is scrolled, don't hijack the gesture
    if (scroller && scroller.scrollTop > 0) return;
    // Interrupt: read current computed transform to avoid snap-back stutter
    if (panel instanceof HTMLElement) {
      const cs = getComputedStyle(panel);
      const match = cs.transform.match(/matrix.*\((.+)\)/);
      if (match) {
        const m = match[1].split(', ');
        const currentY = parseFloat(m[5]) || 0;
        startY = e.touches[0].clientY - currentY;
      } else {
        startY = e.touches[0].clientY;
      }
    } else {
      startY = e.touches[0].clientY;
    }
    velSamples.length = 0;
    velSamples.push({ y: e.touches[0].clientY, t: performance.now() });
    // Don't commit yet — wait for gesture intent
    pendingDrag = true;
    dragging = false;
  }

  function onTouchMove(e: TouchEvent) {
    if (!pendingDrag && !dragging) return;
    const panel = e.currentTarget;
    const scroller = getScrollableBody(panel);
    // If inner content is scrolled mid-gesture, bail
    if (scroller && scroller.scrollTop > 0) {
      pendingDrag = false;
      dragging = false;
      return;
    }
    // During pending phase: only commit to drag after 8px vertical movement
    if (pendingDrag && !dragging) {
      const dy = e.touches[0].clientY - startY;
      if (dy <= DRAG_THRESHOLD) return; // let browser scroll
      pendingDrag = false;
      dragging = true;
    }
    const raw = e.touches[0].clientY - startY;
    // Rubber-band: apply progressive dampening for downward drag
    dragY = raw > 0 ? rubberband(raw) : raw;
    // Track velocity (keep last 3 samples)
    const now = performance.now();
    velSamples.push({ y: e.touches[0].clientY, t: now });
    if (velSamples.length > 3) velSamples.shift();
  }

  function onTouchEnd() {
    if (!dragging && !pendingDrag) return;
    pendingDrag = false;
    dragging = false;
    // Calculate release velocity from recent samples
    let velocity = 0;
    if (velSamples.length >= 2) {
      const last = velSamples[velSamples.length - 1];
      const first = velSamples[0];
      const dt = last.t - first.t;
      if (dt > 0) velocity = (last.y - first.y) / dt;
    }
    // Project where the gesture is heading
    const projected = dragY + projectVelocity(velocity) * 16;
    // Dismiss if: past threshold OR fast flick downward
    if (projected > DISMISS_THRESHOLD || velocity > VELOCITY_THRESHOLD) {
      requestClose();
    } else {
      // Snap back: let CSS transition handle it by resetting dragY next frame
      requestAnimationFrame(() => { dragY = 0; });
    }
  }

  let form = $state({
    name: '',
    email: '',
    pax: 1,
    rsvp: 'pending' as RSVPStatus,
    isVip: false,
    notes: '',
    dietary: [] as string[],
    angbaoAmt: '',
    giftItem: '',
  });
  // The form as it was when this guest opened it: what closing would discard.
  let formStart = { ...form };
  // Errors show after the first save attempt, then track each keystroke.
  let triedSave = $state(false);
  let errors = $derived(triedSave ? guestFormErrors(form) : {});

  // Reset the form when the drawer switches guest or enters edit mode. An SSE
  // upsert replaces the guest object mid-edit, and that must not wipe typed fields.
  // formBase is what the form started from, so a save patches only what this user edited.
  let formKey: { id: string | undefined; editing: boolean } | undefined;
  let formBase: Guest | undefined;
  $effect(() => {
    if (!guest) return;
    if (formKey?.id === guest.id && formKey.editing === editing) return;
    formKey = { id: guest.id, editing };
    formBase = { ...guest };
    triedSave = false;
    form.name = guest.name;
    form.email = guest.email ?? '';
    form.pax = guest.pax;
    form.rsvp = guest.rsvp;
    form.isVip = guest.isVip;
    form.notes = guest.notes;
    form.dietary = guest.dietaryRequirements.map(dietaryId);
    form.angbaoAmt = guest.angbaoAmount != null ? String(guest.angbaoAmount) : '';
    form.giftItem = guest.giftItem ?? '';
    formStart = { ...form };
  });

  // Leaving the form unmounts the focused Save button: focus the Edit button,
  // which remounts with !editing, so Shift+Tab stays inside the trap.
  async function exitEditing() {
    editing = false;
    await tick();
    editBtnEl?.focus();
  }

  // A disabled or unmounted focused button drops focus to <body>, outside the trap.
  function keepFocus() {
    if (panelEl && !panelEl.contains(document.activeElement)) panelEl.focus();
  }

  async function save() {
    triedSave = true;
    if (Object.keys(guestFormErrors(form)).length) {
      // Move focus to the first invalid field: the red text alone is easy to miss.
      await tick();
      panelEl?.querySelector<HTMLElement>('.drawer-body [aria-invalid="true"]')?.focus();
      return;
    }
    saving = true;
    let closed = false;
    try {
      const wid = get(weddingId);
      if (createMode) {
        // RM 0 is a real amount: only an empty field is null.
        const angbaoAmt = form.angbaoAmt === '' || form.angbaoAmt == null ? null : Number(form.angbaoAmt);
        const { guest: created, status } = await createGuest(wid, {
          name: form.name, email: form.email || undefined,
          pax: form.pax, rsvp: form.rsvp, isVip: form.isVip, notes: form.notes,
          dietary: form.dietary, angbaoAmt,
          giftItem: form.giftItem || null,
        });
        // A queued create is not on the server yet: do not claim it was created.
        if (status === 'queued') addToast(`${created.name} create queued offline; not saved yet`, 'info');
        else addToast(`${created.name} created`, 'success');
        onClose();
        closed = true;
      } else {
        const patch = guestPatch(formBase ?? guest!, form);
        if (!Object.keys(patch).length) {
          // Nothing changed: no PUT and no GET, just leave edit mode.
          await exitEditing();
          addToast('No changes', 'info');
          return;
        }
        const { guest: updated, status } = await updateGuest(wid, guest!.id, patch);
        // updateGuest already wrote the row to the store, which refreshes `guest`.
        if (updated) {
          Object.assign(form, {
            angbaoAmt: updated.angbaoAmt != null ? String(updated.angbaoAmt) : '',
            giftItem: updated.giftItem ?? '',
          });
        }
        await exitEditing();
        if (status === 'queued') addToast('Guest update queued offline; not saved yet', 'info');
        else addToast('Guest updated', 'success');
        // A queued write's GET would show the old server row over the queued state.
        if (status !== 'queued') await refreshGuest();
      }
    } catch (e: any) {
      addToast(e.message ?? 'Save failed', 'error');
    } finally {
      saving = false;
      // The create path already closed the drawer: trapFocus restores its trigger.
      if (!closed) keepFocus();
    }
  }

  // Any user close path: an edited form asks before dropping the edits.
  function requestClose() {
    if (editing && JSON.stringify(form) !== JSON.stringify(formStart)) {
      // Snap back under the dialog: "Keep editing" must not leave the drawer dragged open.
      dragY = 0;
      confirmDiscard = true;
    } else onClose();
  }

  async function handleCheckIn(notes: string) {
    if (!guest) return;
    // The prop can clear while the request runs; keep this guest.
    const target = guest;
    checkingIn = true;
    const wid = get(weddingId);
    try {
      const status = await checkInGuest(wid, target.id, notes);
      // Notes and the check-in state come from the server row or the offline
      // patch, already written to the store with its own guards.
      localGuest = get(guestMap).get(target.id);
      showCheckInModal = false;
      if (status === 'queued') addToast(`${target.name} check-in queued offline; not checked in yet`, 'info');
      else addToast(`${target.name} checked in`, 'success');
    } catch (e: any) {
      if (e instanceof ConflictError) {
        showCheckInModal = false;
        addToast(`${target.name} was already checked in`, 'info');
      } else {
        addToast(e.message ?? 'Check-in failed', 'error');
      }
    } finally {
      checkingIn = false;
      await tick();
      if (checkOutBtnEl) checkOutBtnEl.focus();
      else keepFocus();
    }
  }

  async function handleCheckOut() {
    if (!guest || checkingOut) return;
    // Close is allowed mid-request and nulls the prop; keep this guest.
    const target = guest;
    const wid = get(weddingId);
    checkingOut = true;
    try {
      const status = await checkOutGuest(wid, target.id);
      // checkOutGuest patched the store unless a newer row already landed.
      localGuest = get(guestMap).get(target.id);
      if (status === 'queued') addToast(`${target.name} check-out queued offline; not checked out yet`, 'info');
      else addToast(`${target.name} checked out`, 'success');
      // A queued write's GET would show the old server row over the queued state.
      if (status !== 'queued') await refreshGuest();
    } catch (e: any) {
      addToast(e.message ?? 'Check-out failed', 'error');
    } finally {
      checkingOut = false;
      await tick();
      if (checkInBtnEl) checkInBtnEl.focus();
      else keepFocus();
    }
  }

  async function handleUnassign() {
    if (!guest || !localGuest?.tableId) return;
    showUnassignConfirm = true;
  }

  async function confirmUnassign() {
    if (!guest) return;
    showUnassignConfirm = false;
    // The drawer can close while the request runs; keep this guest.
    const target = guest;
    const wid = get(weddingId);
    try {
      const status = await unassignSeat(wid, target.id);
      // unassignSeat patched the store unless a newer row already landed.
      localGuest = get(guestMap).get(target.id);
      if (status === 'queued') addToast(`${target.name} unassign queued offline; not unassigned yet`, 'info');
      else addToast(`${target.name} unassigned from table`, 'success');
    } catch (e: any) {
      addToast(e.message ?? 'Unassign failed', 'error');
    }
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="drawer-overlay" onclick={requestClose} role="presentation">
  <div class="drawer-backdrop" style="opacity: {dragging ? Math.max(0, 1 - dragY / 400) : 1}" aria-hidden="true" transition:fade={{ duration: 250 }}></div>
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <div class="drawer-panel" role="dialog" aria-modal="true" aria-labelledby="drawer-title" onclick={(e) => e.stopPropagation()}
    bind:this={panelEl}
    use:trapFocus
    tabindex="-1"
    ontouchstart={onTouchStart}
    ontouchmove={onTouchMove}
    ontouchend={onTouchEnd}
    out={outfade}
    style="transform: translateY({dragY}px); transition: {dragging ? 'none' : 'transform 300ms cubic-bezier(0.2, 0.8, 0.2, 1)'}"
  >
    <div class="drawer-pill flex sm:hidden" onclick={requestClose} role="presentation">
      <div class="drawer-pill-bar"></div>
    </div>
    <div class="drawer-header">
      <h2 id="drawer-title" class="drawer-title">{createMode ? 'New Guest' : editing ? 'Edit Guest' : 'Guest Details'}</h2>
      <div class="drawer-actions">
        {#if !editing}
          <button onclick={async () => {
            editing = true;
            // The button unmounts; focus must not fall to <body> outside the trap.
            await tick();
            panelEl?.querySelector<HTMLInputElement>('.drawer-body input, .drawer-body textarea, .drawer-body select')?.focus();
          }} bind:this={editBtnEl} class="drawer-icon-btn flex" aria-label="Edit">
            <Pencil class="w-5 h-5" />
          </button>
        {/if}
        <button onclick={requestClose} class="drawer-icon-btn flex" aria-label="Close">
          <X class="w-5 h-5" />
        </button>
      </div>
    </div>

    <div class="drawer-body" class:drawer-body-view={!editing && localGuest}>
      {#if editing}
        <div class="form-grid">
          <div class="form-field">
            <label for="guest-name" class="form-label">Name</label>
            <input id="guest-name" bind:value={form.name} maxlength={LIMITS.name} required aria-invalid={!!errors.name} aria-describedby={errors.name ? 'guest-name-error' : undefined} class="form-input" />
            {#if errors.name}<p id="guest-name-error" role="alert" class="text-xs text-red-600 mt-1">{errors.name[0]}</p>{/if}
          </div>
          <div class="form-field">
            <label for="guest-email" class="form-label">Email</label>
            <input id="guest-email" type="email" bind:value={form.email} maxlength={LIMITS.email} aria-invalid={!!errors.email} aria-describedby={errors.email ? 'guest-email-error' : undefined} class="form-input" />
            {#if errors.email}<p id="guest-email-error" role="alert" class="text-xs text-red-600 mt-1">{errors.email[0]}</p>{/if}
          </div>
          <div class="form-row-2">
            <div class="form-field">
              <label for="guest-pax" class="form-label">Pax</label>
              <input id="guest-pax" type="number" min="1" max={LIMITS.guestPax} step="1" bind:value={form.pax} aria-invalid={!!errors.pax} aria-describedby={errors.pax ? 'guest-pax-error' : undefined} class="form-input" />
              {#if errors.pax}<p id="guest-pax-error" role="alert" class="text-xs text-red-600 mt-1">{errors.pax[0]}</p>{/if}
            </div>
            <div class="form-field">
              <label for="guest-rsvp" class="form-label">RSVP</label>
              <select id="guest-rsvp" bind:value={form.rsvp} class="form-input">
                <option value="confirmed">Confirmed</option>
                <option value="pending">Pending</option>
                <option value="declined">Declined</option>
                <option value="no_response">No Response</option>
              </select>
            </div>
          </div>
          <div class="form-field">
            <label class="form-check-label">
              <input type="checkbox" bind:checked={form.isVip} class="rounded" /> VIP Guest
            </label>
          </div>
          <div class="form-field">
            <label for="guest-notes" class="form-label">Notes</label>
            <textarea id="guest-notes" bind:value={form.notes} maxlength={LIMITS.guestNotes} rows="2" class="form-input form-textarea"></textarea>
          </div>
          <div class="form-field">
            <div class="form-label">Dietary</div>
            <div class="dietary-chips">
              {#each DIETARY_OPTIONS as opt}
                <button type="button"
                  aria-pressed={form.dietary.includes(opt.id)}
                  onclick={() => { form.dietary = form.dietary.includes(opt.id) ? form.dietary.filter(d => d !== opt.id) : [...form.dietary, opt.id]; }}
                  class={cn("dietary-chip", form.dietary.includes(opt.id) ? "dietary-chip-active" : "")}
                >{opt.label}</button>
              {/each}
            </div>
          </div>
          <div class="form-field">
            <label for="guest-angbao" class="form-label">Angbao Amount (RM)</label>
            <input id="guest-angbao" type="number" min="0" max={LIMITS.angbaoAmt} step="1" bind:value={form.angbaoAmt} placeholder="0" aria-invalid={!!errors.angbaoAmt} aria-describedby={errors.angbaoAmt ? 'guest-angbao-error' : undefined} class="form-input" />
            {#if errors.angbaoAmt}<p id="guest-angbao-error" role="alert" class="text-xs text-red-600 mt-1">{errors.angbaoAmt[0]}</p>{/if}
          </div>
          <div class="form-field">
            <label for="guest-gift" class="form-label">Gift Item</label>
            <input id="guest-gift" bind:value={form.giftItem} maxlength={LIMITS.giftItem} placeholder="e.g. Kitchenware set" class="form-input" />
          </div>
        </div>
      {:else if localGuest}
        <!-- View Mode — compact for mobile -->
        <div class="guest-hero">
          <div class={cn(
            "guest-avatar-lg",
            localGuest.checkedIn ? "avatar-checked" : localGuest.isVip ? "avatar-vip" : "avatar-default"
          )}>
            {getInitials(localGuest.name)}
          </div>
          <div class="min-w-0">
            <h3 class="guest-name-lg">{#if localGuest.isVip}<span class="text-gold">★</span>{/if} {localGuest.name}</h3>
            <div class="flex items-center gap-2 mt-0.5">
              <Badge status={localGuest.rsvp} />
              {#if localGuest.pax > 1}
                <span class="text-xs text-gray-500">{localGuest.pax} pax</span>
              {/if}
            </div>
          </div>
        </div>

        <div class="info-rows">
          {#if localGuest.email}
            <div class="info-row">
              <Mail class="info-icon" />
              <span class="truncate">{localGuest.email}</span>
            </div>
          {/if}
        </div>

        <div class="detail-grid">
          <div class="detail-card">
            <div class="detail-label">Table</div>
            <div class="detail-value">{tableName}</div>
          </div>
          {#if showSeatNumbers}
            <div class="detail-card">
              <div class="detail-label">Seat{localGuest.pax > 1 ? 's' : ''}</div>
              <div class="detail-value">{formatSeatRange(localGuest.seatNumber, localGuest.pax)}</div>
            </div>
          {/if}
          <div class="detail-card">
            <div class="detail-label">Party Size</div>
            <div class="detail-value">{localGuest.pax}</div>
          </div>
          <div class="detail-card">
            <div class="detail-label">Checked In</div>
            <div class="detail-value {localGuest.checkedIn ? 'text-emerald-600' : 'text-gray-500'}">
              {localGuest.checkedIn ? '✓' : '—'}
            </div>
          </div>
        </div>

        {#if localGuest.isVip}
          <div class="vip-banner">⭐ VIP Guest</div>
        {/if}

        {#if localGuest.dietaryRequirements.length > 0}
          <div class="compact-section">
            <div class="section-header">
              <Utensils class="section-icon" />
              Dietary
            </div>
            <div class="chip-group">
              {#each localGuest.dietaryRequirements as req}
                <span class="dietary-tag">{dietaryLabel(req)}</span>
              {/each}
            </div>
          </div>
        {/if}

        {#if localGuest.notes}
          <div class="compact-section">
            <div class="section-header">
              <StickyNote class="section-icon" />
              Notes
            </div>
            <p class="notes-text">{localGuest.notes}</p>
          </div>
        {/if}

        {#if localGuest.angbaoAmount != null || localGuest.giftItem}
          <div class="compact-section">
            <div class="section-header">Gift Details</div>
            <div class="gift-card">
              {#if localGuest.angbaoAmount != null}
                <div class="gift-row">
                  <Banknote class="gift-icon text-emerald-600" />
                  <span class="gift-label">Angbao:</span>
                  <span class="gift-value text-emerald-700">RM {localGuest.angbaoAmount}</span>
                </div>
              {/if}
              {#if localGuest.giftItem}
                <div class="gift-row">
                  <Gift class="gift-icon text-gold" />
                  <span class="gift-label">Gift:</span>
                  <span class="gift-value text-gold-ink">{localGuest.giftItem}</span>
                </div>
              {/if}
            </div>
          </div>
        {/if}

        <div class="pt-1 pb-3 sm:pb-4">
          {#if localGuest.checkedIn}
            <button onclick={handleCheckOut} disabled={checkingOut} bind:this={checkOutBtnEl} class="w-full py-2.5 sm:py-3 bg-emerald-50 text-emerald-700 rounded-xl text-sm font-semibold border border-emerald-200 hover:bg-emerald-100 transition-colors flex items-center justify-center gap-2 disabled:opacity-50">
              <CheckCircle2 class="w-4 h-4" /> Checked In — Tap to Check Out
            </button>
          {:else}
            <button onclick={() => showCheckInModal = true} bind:this={checkInBtnEl} class="w-full py-2.5 sm:py-3 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors flex items-center justify-center gap-2">
              <UserCheck class="w-4 h-4" /> Check In
            </button>
          {/if}
          {#if localGuest.tableId}
            <button onclick={handleUnassign} class="w-full py-2.5 sm:py-3 bg-white text-gray-600 rounded-xl text-sm font-semibold border border-gray-200 hover:bg-gray-50 transition-colors flex items-center justify-center gap-2 mt-2">
              <ArrowUpDown class="w-4 h-4" /> Unassign Table
            </button>
          {/if}
        </div>
      {/if}
    </div>

    {#if editing}
      <div class="drawer-footer flex">
        <button onclick={save} disabled={saving}
          class="w-full py-3 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors flex items-center justify-center gap-2">
          <Check class="w-4 h-4" /> {saving ? 'Saving...' : 'Save'}
        </button>
      </div>
    {/if}
  </div>
</div>

<ConfirmDialog
  open={confirmDiscard}
  title="Discard unsaved changes?"
  message="Your edits to this guest will be lost."
  confirmLabel="Discard"
  cancelLabel="Keep editing"
  variant="warning"
  onConfirm={() => { confirmDiscard = false; onClose(); }}
  onCancel={() => confirmDiscard = false}
/>

<ConfirmDialog
  open={showUnassignConfirm}
  title="Unassign Table"
  message={`Remove ${guest?.name ?? 'this guest'} from their table? They will no longer have an assigned seat.`}
  confirmLabel="Unassign"
  cancelLabel="Cancel"
  variant="warning"
  onConfirm={confirmUnassign}
  onCancel={() => showUnassignConfirm = false}
/>

{#if showCheckInModal && guest}
  <CheckInModal
    guestName={guest.name}
    loading={checkingIn}
    onConfirm={handleCheckIn}
    onClose={() => showCheckInModal = false}
  />
{/if}

<style>
  @import './drawer.css';

  /* View mode */
  .drawer-body-view {
    gap: 0.75rem;
  }

  @media (min-width: 640px) {
    .drawer-body-view { gap: 1rem; }
  }

  .guest-hero {
    display: flex;
    align-items: center;
    gap: 0.875rem;
  }

  .guest-avatar-lg {
    width: 3rem;
    height: 3rem;
    border-radius: 50%;
    display: flex;
    align-items: center;
    justify-content: center;
    font-weight: 700;
    font-size: 0.9375rem;
    flex-shrink: 0;
  }

  @media (min-width: 640px) {
    .guest-avatar-lg { width: 3.5rem; height: 3.5rem; font-size: 1rem; }
  }

  .avatar-default { background: #FDEAEA; color: #A11217; border: 2px solid #FAC5C5; }
  .avatar-vip { background: #FDF8E8; color: var(--color-gold-ink); border: 2px solid #E8CC6E; }
  .avatar-checked { background: #ECFDF5; color: #047857; border: 2px solid #A7F3D0; }

  .guest-name-lg {
    font-size: 1.125rem;
    font-weight: 700;
    color: #111827;
    letter-spacing: -0.01em;
  }

  @media (min-width: 640px) {
    .guest-name-lg { font-size: 1.25rem; }
  }

  .info-rows {
    display: flex;
    flex-direction: column;
    gap: 0.375rem;
  }

  .info-row {
    display: flex;
    align-items: center;
    gap: 0.625rem;
    font-size: 0.8125rem;
    color: #4b5563;
  }

  .info-icon {
    width: 0.875rem;
    height: 0.875rem;
    color: #6b7280;
    flex-shrink: 0;
  }

  .detail-grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.5rem;
  }

  @media (min-width: 640px) {
    .detail-grid { gap: 0.75rem; }
  }

  .detail-card {
    background: rgba(249, 250, 251, 0.8);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    border: 1px solid rgba(0, 0, 0, 0.04);
    border-radius: 0.75rem;
    padding: 0.75rem;
    text-align: center;
    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.04);
  }

  @media (min-width: 640px) {
    .detail-card { padding: 1rem; }
  }

  .detail-label {
    font-size: 0.625rem;
    color: #6b7280;
    font-weight: 500;
    margin-bottom: 0.125rem;
  }

  .detail-value {
    font-size: 1.25rem;
    font-weight: 700;
    color: #111827;
    letter-spacing: -0.02em;
  }

  @media (min-width: 640px) {
    .detail-value { font-size: 1.5rem; }
  }

  .vip-banner {
    background: #FDF8E8;
    border: 1px solid rgba(212, 175, 55, 0.3);
    border-radius: 0.75rem;
    padding: 0.75rem;
    text-align: center;
    font-weight: 700;
    font-size: 0.8125rem;
    color: var(--color-gold-ink);
  }

  .compact-section {
    display: flex;
    flex-direction: column;
    gap: 0.375rem;
  }

  .section-header {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    font-size: 0.8125rem;
    font-weight: 600;
    color: #374151;
  }

  .section-icon {
    width: 0.875rem;
    height: 0.875rem;
    color: #6b7280;
  }

  .chip-group {
    display: flex;
    flex-wrap: wrap;
    gap: 0.375rem;
  }

  .dietary-tag {
    padding: 0.25rem 0.625rem;
    background: #FFFBEB;
    color: #B45309;
    border-radius: 9999px;
    font-size: 0.6875rem;
    font-weight: 500;
    border: 1px solid #FDE68A;
  }

  .notes-text {
    font-size: 0.8125rem;
    color: #4b5563;
    background: rgba(249, 250, 251, 0.8);
    border: 1px solid rgba(0, 0, 0, 0.04);
    border-radius: 0.75rem;
    padding: 0.75rem;
    line-height: 1.5;
  }

  .gift-card {
    background: #FDF8E8;
    border: 1px solid rgba(212, 175, 55, 0.2);
    border-radius: 0.75rem;
    padding: 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.375rem;
  }

  .gift-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.5rem;
    font-size: 0.8125rem;
  }

  .gift-icon { width: 0.875rem; height: 0.875rem; flex-shrink: 0; }
  .gift-label { color: #6b7280; }
  .gift-value { font-weight: 700; min-width: 0; overflow-wrap: anywhere; }

  /* Edit mode */
  .form-textarea {
    resize: none;
    min-height: 3rem;
  }

  .form-row-2 {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.75rem;
  }

  .dietary-chips {
    display: flex;
    flex-wrap: wrap;
    gap: 0.375rem;
  }

  .dietary-chip {
    padding: 0.3125rem 0.625rem;
    border-radius: 0.5rem;
    font-size: 0.6875rem;
    font-weight: 500;
    border: 1.5px solid rgba(0, 0, 0, 0.08);
    color: #4b5563;
    background: white;
    transition: border-color 150ms ease, color 150ms ease, background 150ms ease, transform 100ms ease;
  }

  .dietary-chip:active { transform: scale(0.95); }

  .dietary-chip-active {
    background: #FDF8E8;
    border-color: #D4AF37;
    color: var(--color-gold-ink);
  }
</style>
