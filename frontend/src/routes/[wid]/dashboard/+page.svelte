<script lang="ts">
  import { getOccupancy } from '#lib/api/dashboard.ts';
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { addToast } from '#lib/stores/index.ts';
  import { page } from '$app/state';
  import { guestList, guestLoadState, tablesRevision } from '#lib/stores/guestEvents.ts';
  import Users from 'lucide-svelte/icons/users';
import UserCheck from 'lucide-svelte/icons/user-check';
import Clock from 'lucide-svelte/icons/clock';
import XCircle from 'lucide-svelte/icons/x-circle';
import CheckCircle from 'lucide-svelte/icons/check-circle';
import TrendingUp from 'lucide-svelte/icons/trending-up';
import ArrowUpRight from 'lucide-svelte/icons/arrow-up-right';
import ArrowDownRight from 'lucide-svelte/icons/arrow-down-right';
import LayoutGrid from 'lucide-svelte/icons/layout-grid';
import Monitor from 'lucide-svelte/icons/monitor';
import Copy from 'lucide-svelte/icons/copy';
import ExternalLink from 'lucide-svelte/icons/external-link';
  import dayjs from 'dayjs';
  import relativeTime from 'dayjs/plugin/relativeTime';
  import type { TableOccupancy, ActivityItem, Guest } from '#lib/types/index.ts';
  import { getActivityTimestamp } from '#lib/utils/activity.ts';
  import { copyText } from '#lib/utils/clipboard.ts';
  import NumberTicker from '#lib/components/ui/NumberTicker.svelte';

  dayjs.extend(relativeTime);

  let wid = $derived(page.params.wid ?? '');
  let occupancy: TableOccupancy[] = $state([]);
  let loading = $state(true);
  let loaded = $state(false);
  let loadFailed = $state(false);

  // Names and capacities come from the last load; the bars re-derive from the
  // SSE-backed guestList so a seating change on another device moves them.
  let occupancyRows = $derived.by(() =>
    occupancy.map(t => {
      // Cold load or a failed guest seed leaves the store not ready: trust the
      // fetched pax. A ready, empty list is authoritative, not a fallback.
      const occupied = $guestLoadState === 'ready'
        ? $guestList.filter(g => g.tableId === t.tableId).reduce((s, g) => s + g.pax, 0)
        : t.occupied;
      return { ...t, occupied, percentage: t.capacity > 0 ? Math.round((occupied / t.capacity) * 100) : 0 };
    })
  );

  // Derive stats from the SSE-backed guestList store — updates in real time.
  let stats = $derived.by(() => {
    const guests = $guestList;
    const confirmedPax = guests.filter(g => g.rsvp === 'confirmed').reduce((s, g) => s + g.pax, 0);
    const pendingPax = guests.filter(g => g.rsvp === 'pending').reduce((s, g) => s + g.pax, 0);
    const declinedPax = guests.filter(g => g.rsvp === 'declined').reduce((s, g) => s + g.pax, 0);
    const checkedInPax = guests.filter(g => g.checkedIn).reduce((s, g) => s + g.pax, 0);
    const totalPax = guests.reduce((s, g) => s + g.pax, 0);
    return {
      totalGuests: guests.length,
      confirmedGuests: confirmedPax,
      pendingRsvp: pendingPax,
      declined: declinedPax,
      checkedIn: checkedInPax,
      totalPax,
      checkInRate: confirmedPax > 0 ? Math.round((checkedInPax / confirmedPax) * 100) : 0
    };
  });

  // Recent activity derived from the SSE-backed guestList store — updates in real time.
  const RSVP_LABELS: Record<string, string> = {
    confirmed: 'Confirmed', pending: 'Pending', declined: 'Declined', no_response: 'No response',
  };
  let activity = $derived.by((): ActivityItem[] => {
    const recent = [...$guestList]
      .sort((a, b) => getActivityTimestamp(b).getTime() - getActivityTimestamp(a).getTime())
      .slice(0, 8);
    return recent.map((g: Guest) => ({
      id: g.id,
      type: g.checkedIn ? 'check_in' as const : 'rsvp_update' as const,
      message: g.checkedIn ? 'checked in' : `RSVP: ${RSVP_LABELS[g.rsvp] ?? g.rsvp}`,
      guestName: g.name,
      timestamp: getActivityTimestamp(g),
      icon: g.checkedIn ? 'check-circle' : 'user-check'
    }));
  });
  let totalPax = $derived(stats.totalPax || 1);
  let confirmedPct = $derived(stats.confirmedGuests / totalPax);
  let pendingPct = $derived(stats.pendingRsvp / totalPax);
  let declinedPct = $derived(stats.declined / totalPax);
  const DONUT_R = 40;
  const DONUT_CIRCUM = 2 * Math.PI * DONUT_R;

  async function loadDashboard() {
    const forWid = wid;
    loaded = false;
    occupancy = [];
    loading = true;
    loadFailed = false;
    try {
      const rows = await getOccupancy(forWid);
      if (forWid !== wid) return;
      occupancy = rows;
      loaded = true;
    } catch (e: any) {
      if (forWid !== wid) return;
      loadFailed = true;
      addToast(e?.message ?? 'Failed to load dashboard data', 'error');
    } finally {
      if (forWid === wid) loading = false;
    }
  }

  $effect(() => {
    if (wid) void loadDashboard();
  });

  // A table rename or capacity change elsewhere must refresh the occupancy rows.
  let lastTablesRev: number | undefined;
  $effect(() => {
    const rev = $tablesRevision;
    if (lastTablesRev === undefined) lastTablesRev = rev;
    else if (rev > lastTablesRev) {
      lastTablesRev = rev;
      if (wid) void loadDashboard();
    }
  });

  const activityIcons: Record<string, typeof CheckCircle> = {
    'check-circle': CheckCircle,
    'user-check': UserCheck,
    'mail': Clock,
    'user-x': XCircle,
    'arrow-right-circle': TrendingUp,
  };
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Dashboard` : 'Dashboard – WeddingDB'}</title></svelte:head>

<div class="p-4 sm:p-7 space-y-4 sm:space-y-6 max-w-[1400px]">

  <h1 class="sr-only">Dashboard</h1>
  {#if loading}
    <div class="text-center text-gray-500 py-16 text-sm">Loading dashboard…</div>
  {:else if loaded}
    <!-- Kiosk Quick Access -->
    <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-4 sm:p-5 flex items-center justify-between gap-4 shadow-sm">
      <div class="flex items-center gap-3">
        <div class="w-10 h-10 sm:w-12 sm:h-12 rounded-xl bg-red flex items-center justify-center flex-shrink-0">
          <Monitor class="w-5 h-5 sm:w-6 sm:h-6 text-white" />
        </div>
        <div>
          <h2 class="text-sm font-bold text-gray-900">Guest Kiosk</h2>
          <p class="text-xs text-gray-500">Share this with guests to find their seats</p>
        </div>
      </div>
      <div class="flex items-center gap-2">
        <button
          onclick={async () => {
            const url = `${window.location.origin}/kiosk/${wid}`;
            if (await copyText(url)) addToast('Kiosk link copied!', 'success');
            else addToast('Failed to copy', 'error');
          }}
          class="px-3 py-2 sm:px-4 sm:py-2.5 bg-white/90 border border-black/[0.06] hover:bg-gray-50 text-gray-700 rounded-xl text-xs sm:text-sm font-semibold transition-colors flex items-center gap-1.5 min-h-[44px]"
        >
          <Copy class="w-3.5 h-3.5" /> Copy Link
        </button>
        <a
          href="/kiosk/{wid}"
          target="_blank"
          class="px-3 py-2 sm:px-4 sm:py-2.5 bg-red hover:bg-red-light text-white rounded-xl text-xs sm:text-sm font-semibold transition-colors flex items-center gap-1.5 min-h-[44px]"
        >
          <ExternalLink class="w-3.5 h-3.5" /> Open Kiosk
        </a>
      </div>
    </div>

    <!-- Stats -->
    <!-- auto-fit instead of lg:grid-cols-6: the 260px sidebar is in-flow on iPad,
         so viewport breakpoints would squeeze 6 cards into ~100px each. 12rem floor =
         card padding + icon + gap + number width, so tracks only appear when they fit. -->
    <div class="grid grid-cols-2 sm:grid-cols-[repeat(auto-fit,minmax(12rem,1fr))] gap-4">
      {#each [
        { label: 'Confirmed', value: stats.confirmedGuests, icon: UserCheck, color: 'bg-red-50 text-red' },
        { label: 'Pending', value: stats.pendingRsvp, icon: Clock, color: 'bg-gold-50 text-gold-ink' },
        { label: 'Declined', value: stats.declined, icon: XCircle, color: 'bg-gray-100 text-gray-600' },
        { label: 'Checked In', value: stats.checkedIn, icon: CheckCircle, color: 'bg-emerald-50 text-emerald-600' },
        { label: 'Total Guests', value: stats.totalPax, icon: Users, color: 'bg-blue-50 text-blue-600' },
        { label: 'Check-in Rate', value: stats.checkInRate, icon: TrendingUp, color: 'bg-emerald-50 text-emerald-600' }
      ] as card}
        <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-3 sm:p-5 flex items-start gap-3 sm:gap-4 hover:shadow-md transition-[box-shadow] duration-300" style="transition-timing-function: cubic-bezier(0.2, 0.8, 0.2, 1);">
          <div class="w-10 h-10 sm:w-12 sm:h-12 rounded-xl {card.color} flex items-center justify-center flex-shrink-0">
            <card.icon class="w-5 h-5 sm:w-6 sm:h-6" />
          </div>
          <div class="flex-1 min-w-0">
            <div class="text-[0.8125rem] text-gray-500 font-medium">{card.label}</div>
            {#if card.label === 'Check-in Rate'}
            <div class="text-[1.75rem] font-extrabold text-gray-900 leading-tight tabular-nums" style="letter-spacing: -0.02em;"><NumberTicker value={card.value} />%</div>
            {:else}
            <div class="text-[1.75rem] font-extrabold text-gray-900 leading-tight tabular-nums" style="letter-spacing: -0.02em;"><NumberTicker value={card.value} /></div>
            {/if}
          </div>
        </div>
      {/each}
    </div>

    <div class="grid grid-cols-1 lg:grid-cols-3 gap-5">
      <!-- RSVP Donut -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-6 shadow-sm">
        <h2 class="text-base font-bold text-gray-800 mb-5" style="letter-spacing: -0.01em;">RSVP Status</h2>
      <div class="relative w-40 h-40 mx-auto mb-5">
        <svg viewBox="0 0 100 100" class="w-full h-full -rotate-90">
          <circle cx="50" cy="50" r={DONUT_R} fill="none" stroke="#E5E7EB" stroke-width="10" />
          {#if confirmedPct > 0}
            <circle cx="50" cy="50" r={DONUT_R} fill="none" stroke="#059669" stroke-width="10"
              stroke-dasharray="{DONUT_CIRCUM * confirmedPct} {DONUT_CIRCUM * (1 - confirmedPct)}"
              stroke-linecap="round" />
          {/if}
          {#if pendingPct > 0}
            <circle cx="50" cy="50" r={DONUT_R} fill="none" stroke="#D97706" stroke-width="10"
              stroke-dasharray="{DONUT_CIRCUM * pendingPct} {DONUT_CIRCUM * (1 - pendingPct)}"
              stroke-dashoffset={-DONUT_CIRCUM * confirmedPct}
              stroke-linecap="round" />
          {/if}
          {#if declinedPct > 0}
            <circle cx="50" cy="50" r={DONUT_R} fill="none" stroke="#A11217" stroke-width="10"
              stroke-dasharray="{DONUT_CIRCUM * declinedPct} {DONUT_CIRCUM * (1 - declinedPct)}"
              stroke-dashoffset={-DONUT_CIRCUM * (confirmedPct + pendingPct)}
              stroke-linecap="round" />
          {/if}
        </svg>
      </div>
        <div class="flex justify-center gap-5 flex-wrap text-sm">
          <div class="flex items-center gap-2"><span class="w-2.5 h-2.5 rounded-full bg-emerald-500"></span> Confirmed ({stats.confirmedGuests})</div>
          <div class="flex items-center gap-2"><span class="w-2.5 h-2.5 rounded-full bg-amber-500"></span> Pending ({stats.pendingRsvp})</div>
          <div class="flex items-center gap-2"><span class="w-2.5 h-2.5 rounded-full bg-red"></span> Declined ({stats.declined})</div>
        </div>
      </div>

      <!-- Table Occupancy -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-6 shadow-sm">
        <h2 class="text-base font-bold text-gray-800 mb-5" style="letter-spacing: -0.01em;">Table Occupancy</h2>
        <div class="space-y-3">
          {#each occupancyRows as t}
            <div class="flex items-center gap-3">
              <span class="w-20 text-right text-xs font-semibold text-gray-700 truncate">{t.tableName}</span>
              <div class="flex-1 h-2.5 bg-gray-100 rounded-full overflow-hidden">
                <div
                  class="h-full rounded-full transition-all duration-500"
                  style="width: {t.percentage}%; background: {t.percentage >= 90 ? '#A11217' : t.percentage >= 60 ? '#D4AF37' : '#059669'}"
                ></div>
              </div>
              <span class="w-10 text-xs font-semibold text-gray-600">{t.percentage}%</span>
            </div>
          {:else}
            <p class="text-sm text-gray-500">No tables yet. <a href="/{wid}/seating" class="text-red font-medium hover:underline">Set up seating</a>.</p>
          {/each}
        </div>
      </div>

      <!-- Recent Activity (derived from SSE-backed guestList; updates live) -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-6 shadow-sm">
        <h2 class="text-base font-bold text-gray-800 mb-5" style="letter-spacing: -0.01em;">Recent Activity</h2>
        <div class="space-y-4">
          {#each activity as item (item.id)}
            {@const Icon = activityIcons[item.icon] || CheckCircle}
            <div class="flex items-start gap-3">
              <div class="w-8 h-8 rounded-lg bg-gray-50 flex items-center justify-center flex-shrink-0 mt-0.5">
                <Icon class="w-4 h-4 text-gray-500" />
              </div>
              <div class="flex-1 min-w-0">
                <p class="text-sm text-gray-700">
                  <span class="font-semibold">{item.guestName}</span>
                  {item.message}
                </p>
                <time class="text-xs text-gray-500">{dayjs(item.timestamp).fromNow()}</time>
              </div>
            </div>
          {:else}
            <p class="text-sm text-gray-500">No activity yet.</p>
          {/each}
        </div>
      </div>
    </div>
  {:else if loadFailed}
    <div class="text-center py-16">
      <p class="text-sm text-gray-600 mb-3">Could not load dashboard data.</p>
      <button onclick={loadDashboard} class="px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors">Retry</button>
    </div>
  {:else}
    <div class="text-center text-gray-500 py-16 text-sm">No data available</div>
  {/if}
</div>
