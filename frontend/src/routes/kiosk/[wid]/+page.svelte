<script lang="ts">
  import HallMap from '#lib/components/seating/HallMap.svelte';
  import { publicListGuests, isKioskRefusal } from '#lib/api/public.ts';
  import { getPublicLayout } from '#lib/api/layout.ts';
  import { withTimeout, useCachedFallback } from '#lib/api/client.ts';
  import { cacheGuests, cacheLayout, loadCachedGuests, loadCachedLayout, removeKioskCache } from '#lib/offline/queue.ts';
  import { rankGuests } from '#lib/utils/guestSearch.ts';
  import { cn, getInitials } from '#lib/utils/index.ts';
  import { formatSeatRange, formatPartySize } from '#lib/utils/seat.ts';
  import { tableName } from '#lib/utils/tableName.ts';
  import { parseWeddingDate } from '#lib/utils/date.ts';
  import Maximize from 'lucide-svelte/icons/maximize';
import Minimize from 'lucide-svelte/icons/minimize';
import Monitor from 'lucide-svelte/icons/monitor';
import Search from 'lucide-svelte/icons/search';
import ArrowLeft from 'lucide-svelte/icons/arrow-left';
import MapPin from 'lucide-svelte/icons/map-pin';
import Users from 'lucide-svelte/icons/users';
import Star from 'lucide-svelte/icons/star';
import X from 'lucide-svelte/icons/x';
  import { onMount, onDestroy, tick } from 'svelte';
  import { fade, fly } from 'svelte/transition';
  import { page } from '$app/state';
  import { setWeddingId } from '#lib/stores/weddingId.ts';
  import { showSeatNumbers, setShowSeatNumbers } from '#lib/stores/index.ts';
  import type { Guest, BanquetTable, HallElement, HallLayoutData } from '#lib/types/index.ts';

  let guestsLoading = $state(true);
  let guestsError = $state(false);
  let guestsLoaded = $state(false);
  let layoutLoading = $state(true);
  let layoutError = $state(false);
  let layoutLoaded = $state(false);
  // Latest layout load: an aborted or replaced one must not report an error or
  // clear the loading state of the load that took its place.
  let layoutRequest = 0;
  // A poll must not replace a layout fetch still running: the 15s poll equals
  // the fetch timeout, so on a slow link the layout would never settle.
  let layoutInFlight = false;
  // A load skipped because one was in flight: rerun once the current one settles,
  // so a guest pick that needs the layout is not dropped.
  let layoutStale = false;
  async function loadLayout() {
    if (layoutInFlight) {
      layoutStale = true;
      return; // skip while a fetch is still in flight
    }
    layoutInFlight = true;
    const req = ++layoutRequest;
    const signal = pageAbort.signal;
    const wid = page.params.wid ?? '';
    // Polls must not flip the loaded layout back to loading.
    if (!layoutLoaded) layoutLoading = true;
    try {
      const l = await getPublicLayout(wid, { signal });
      if (signal.aborted || req !== layoutRequest) return;
      tables = l.tables; elements = l.elements; hallWidth = l.hallWidth; hallHeight = l.hallHeight;
      layoutLoaded = true; layoutError = false;
      cacheLayout(wid, l);
    } catch (e) {
      if (signal.aborted || req !== layoutRequest) return;
      // Offline: the cached layout still maps the cached guest list to table names.
      // The stale chip (layoutError && layoutLoaded) marks it as cached.
      if (!layoutLoaded && useCachedFallback(true, e)) {
        const cached = loadCachedLayout<HallLayoutData>(wid);
        if (cached) {
          tables = cached.tables; elements = cached.elements; hallWidth = cached.hallWidth; hallHeight = cached.hallHeight;
          layoutLoaded = true;
        }
      }
      layoutError = true;
    }
    finally {
      if (req === layoutRequest) layoutInFlight = false;
      if (!signal.aborted && req === layoutRequest) layoutLoading = false;
      // Not after onDestroy aborted the page: that would fetch post-unmount.
      if (req === layoutRequest && layoutStale && !signal.aborted) {
        layoutStale = false;
        loadLayout();
      }
    }
  }
  function retry() {
    guestsError = false; layoutError = false; // show the loading state instead of a dead-looking error
    // Kill the hung fetch first: loadGuests is a no-op while one is in flight.
    // Clear the guard here too — the aborted fetch's finally has not run yet.
    pageAbort.abort();
    pageAbort = new AbortController();
    guestsRequest++; // retire the in-flight load's finally block
    layoutRequest++; // retire the in-flight layout load's finally block
    guestsInFlight = false;
    layoutInFlight = false;
    loadGuests(pageAbort.signal); loadLayout(); loadKioskConfig();
  }
  let query = $state('');
  let searchInput = $state<HTMLInputElement>();
  let allGuests = $state<Guest[]>([]);
  let results = $derived(rankGuests(allGuests, query));
  let showingCachedGuests = $state(false);
  let kioskIdleResetSeconds = $state(0);
  let tables = $state<BanquetTable[]>([]);
  let elements = $state<HallElement[]>([]);
  let hallWidth = $state(860);
  let hallHeight = $state(1000);
  let selectedGuest = $state<Guest | null>(null);
  let isFullscreen = $state(false);
  // AbortController tied to the page lifecycle: aborted on destroy so slow
  // responses (e.g. network handoff) cannot stack after navigation/refresh.
  let pageAbort = new AbortController();

  // Guest list polling: kiosks run for hours, so re-fetch every 15s. A seat
  // assigned after the last poll must not read as unseated for long.
  let pollTimer: ReturnType<typeof setInterval> | undefined;
  let guestsInFlight = false;
  // Token identifying the newest loadGuests call. A superseded call (retry
  // aborted it) must not clear the flags of the one that replaced it.
  let guestsRequest = 0;
  async function loadGuests(signal?: AbortSignal) {
    if (guestsInFlight) return; // skip while a fetch is still in flight
    guestsInFlight = true;
    // Only the first load (or one after a failure with no cached list) shows
    // the loading copy; a 15s poll must not replace a no-match result.
    guestsLoading = !guestsLoaded;
    const req = ++guestsRequest;
    const wid = page.params.wid ?? '';
    try {
      allGuests = await publicListGuests({ signal, wid });
      if (req !== guestsRequest) return;
      cacheGuests(wid, allGuests);
      showingCachedGuests = false;
      guestsLoaded = true;
      guestsError = false;
      reconcileSelectedGuest();
    } catch (e) {
      if (signal?.aborted || req !== guestsRequest) return; // cancelled; not a load failure
      guestsError = true;
      // A refusal (rights removed, deleted wedding) means the kiosk must stop
      // showing this guest list at all — cached names included.
      if (isKioskRefusal(e)) {
        allGuests = [];
        selectedGuest = null;
        guestsLoaded = false;
        showingCachedGuests = false;
        // The stored copy outlives the in-memory clears: a later network
        // failure would restore this refused wedding's names from it.
        removeKioskCache(wid);
        return;
      }
      showingCachedGuests = guestsLoaded || showingCachedGuests;
      // Only a network failure may fall back to cache. A 403 (rights removed),
      // 404 or 410 is a server refusal, not offline: showing cached names would
      // keep rendering a wedding the server just denied.
      if (!allGuests.length && useCachedFallback(true, e)) {
        const cached = loadCachedGuests<Guest>(wid);
        if (cached?.length) {
          allGuests = cached;
          showingCachedGuests = true;
          reconcileSelectedGuest();
        }
      }
    } finally {
      if (req === guestsRequest) { guestsInFlight = false; guestsLoading = false; }
    }
  }

  // A poll can move or delete the selected guest; keep the sheet on current data.
  function reconcileSelectedGuest() {
    const current = selectedGuest;
    if (!current) return;
    const fresh = allGuests.find(g => g.id === current.id);
    if (fresh) {
      selectedGuest = fresh;
      return;
    }
    // Vanished from the list: drop back to search without stealing focus.
    selectedGuest = null;
    query = '';
    sheetCollapsed = false;
    sheetY = 0;
  }

  // Refetched with the guest poll so a settings change reaches the kiosk
  // without a reload.
  async function loadKioskConfig() {
    const wid = page.params.wid ?? '';
    const res = await fetch(`/api/public/weddings/${wid}/kiosk`, { signal: withTimeout(15_000, pageAbort.signal) })
      .catch(() => null);
    // A refusal clears the guest list, so drop this wedding's branding too.
    if (res && [403, 404, 410].includes(res.status)) {
      kioskDescription = DEFAULT_DESCRIPTION;
      kioskLogoUrl = '';
      kioskBackgroundUrl = '';
      weddingName = '';
      weddingDate = '';
      venueName = '';
      venueAddress = '';
      return;
    }
    const data = res?.ok ? await res.json().catch(() => null) : null;
    if (!data) return;
    // Apply the server value even when it's an empty string — only
    // undefined (field absent) means "keep the default".
    if (data.kioskDescription !== undefined) kioskDescription = data.kioskDescription;
    if (data.kioskLogoUrl !== undefined) kioskLogoUrl = data.kioskLogoUrl ?? '';
    if (data.kioskBackgroundUrl !== undefined) kioskBackgroundUrl = data.kioskBackgroundUrl ?? '';
    if (data.kioskBackgroundSize) kioskBackgroundSize = data.kioskBackgroundSize;
    if (data.kioskBackgroundPosX) kioskBackgroundPosX = data.kioskBackgroundPosX;
    if (data.kioskBackgroundPosY) kioskBackgroundPosY = data.kioskBackgroundPosY;
    if (data.kioskBackgroundBlur !== undefined) kioskBackgroundBlur = data.kioskBackgroundBlur;
    if (data.kioskLogoSize) kioskLogoSize = data.kioskLogoSize;
    if (data.kioskLogoPosX) kioskLogoPosX = data.kioskLogoPosX;
    if (data.kioskLogoPosY) kioskLogoPosY = data.kioskLogoPosY;
    if (data.showSeatNumbers !== undefined) setShowSeatNumbers(wid, data.showSeatNumbers);
    const nextIdleReset = data.kioskIdleResetSeconds ?? 0;
    if (nextIdleReset !== kioskIdleResetSeconds) {
      kioskIdleResetSeconds = nextIdleReset;
      armIdleReset();
    }
    if (data.date) weddingDate = data.date;
    if (data.name) weddingName = data.name;
    venueName = data.venueName ?? '';
    venueAddress = data.venueAddress ?? '';
  }

  function onKioskVisible() {
    if (document.visibilityState !== 'visible') return;
    // A hidden or throttled tab missed polls: refresh guests as well as config.
    loadKioskConfig();
    loadGuests(pageAbort.signal);
  }

  // Kiosk customization
  const DEFAULT_DESCRIPTION = '请输入姓名查找桌号与座位 / Enter your name to find your table and seat';
  let kioskDescription = $state(DEFAULT_DESCRIPTION);
  let kioskLogoUrl = $state('');
  let kioskBackgroundUrl = $state('');
  let kioskBackgroundSize = $state('cover');
  let kioskBackgroundPosX = $state('center');
  let kioskBackgroundPosY = $state('center');
  let kioskBackgroundBlur = $state(0);
  let kioskLogoSize = $state('cover');
  let kioskLogoPosX = $state('50%');
  let kioskLogoPosY = $state('50%');
  let weddingDate = $state<string>('');
  let weddingName = $state('');
  let venueName = $state('');
  let venueAddress = $state('');

  // Bottom sheet drag state
  let sheetY = $state(0);
  let sheetDragging = $state(false);
  let sheetStartY = $state(0);
  let sheetVelocity = $state(0);
  let sheetLastY = $state(0);
  let sheetLastTime = $state(0);
  let sheetAnimFrame = $state(0);
  let prefersReducedMotion = $state(false);
  let mqHandler: ((e: MediaQueryListEvent) => void) | null = null;
  // Keep the MediaQueryList returned by onMount: matchMedia returns a new
  // object per call, so removeEventListener must run on the same instance.
  let reducedMotionMq: MediaQueryList | null = null;

  // Sheet collapsed state (peek mode)
  let sheetCollapsed = $state(false);
  let handleMoved = false;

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

  let selectedTable = $derived(selectedGuest?.tableId ? tables.find(t => t.id === selectedGuest!.tableId) ?? null : null);
  // A table created after the last layout poll has no name yet: blank, never its id.
  let selectedTableName = $derived(selectedTable?.name.trim() ?? '');
  let hasValidTable = $derived(selectedGuest?.tableId != null && selectedTable !== null);
  // Seated, but the loaded layout does not hold that table yet: unknown, not unseated.
  let seatTableMissing = $derived(selectedGuest?.tableId != null && selectedTable === null);
  // "Table " prefix for the badge, skipped when the name already carries it.
  function withTablePrefix(name: string) {
    return /^table\b/i.test(name) ? name : `Table ${name}`;
  }
  let selectedTableLabel = $derived(selectedTableName ? withTablePrefix(selectedTableName) : 'Table');
  // The card header already prints "TABLE", so the value drops the word.
  let selectedTableValue = $derived(selectedTableName.replace(/^table\s+/i, '') || 'your table');
  // An invalid stored date renders nothing rather than today's date.
  let weddingDateText = $derived(formatWeddingDate(weddingDate));

  let idleTimer: ReturnType<typeof setTimeout> | undefined;
  function armIdleReset() {
    if (idleTimer) clearTimeout(idleTimer);
    if (kioskIdleResetSeconds <= 0) return;
    idleTimer = setTimeout(() => { backToSearch(); armIdleReset(); }, kioskIdleResetSeconds * 1000);
  }
  function onKioskActivity() { armIdleReset(); }
  function clearSearch() { query = ''; }

  function onFullscreenChange() { isFullscreen = !!document.fullscreenElement; }

  onMount(() => {
    reducedMotionMq = window.matchMedia('(prefers-reduced-motion: reduce)');
    prefersReducedMotion = reducedMotionMq.matches;
    mqHandler = (e: MediaQueryListEvent) => prefersReducedMotion = e.matches;
    reducedMotionMq.addEventListener('change', mqHandler);

    const wid = page.params.wid ?? '';
    if (wid) setWeddingId(wid);
    loadGuests(pageAbort.signal);
    pollTimer = setInterval(() => { loadGuests(pageAbort.signal); loadKioskConfig(); loadLayout(); }, 15_000);
    loadLayout();
    loadKioskConfig();
    document.addEventListener('pointerdown', onKioskActivity, { passive: true });
    document.addEventListener('keydown', onKioskActivity);
    document.addEventListener('visibilitychange', onKioskVisible);
    // Escape or a browser gesture can leave fullscreen without the button.
    document.addEventListener('fullscreenchange', onFullscreenChange);
  });

  onDestroy(() => {
    if (pollTimer) clearInterval(pollTimer);
    document.removeEventListener('pointerdown', onKioskActivity);
    document.removeEventListener('keydown', onKioskActivity);
    if (idleTimer) clearTimeout(idleTimer);
    if (sheetAnimFrame) cancelAnimationFrame(sheetAnimFrame);
    pageAbort.abort(); // cancel any in-flight initial fetches
    pageAbort = new AbortController(); // fresh controller if component remounts
    document.removeEventListener('visibilitychange', onKioskVisible);
    document.removeEventListener('fullscreenchange', onFullscreenChange);
    if (reducedMotionMq && mqHandler) {
      reducedMotionMq.removeEventListener('change', mqHandler);
    }
    reducedMotionMq = null;
    mqHandler = null;
  });

  function toggleFullscreen() {
    if (!document.fullscreenElement) {
      // A denied request leaves fullscreenElement null: report what actually happened.
      document.documentElement.requestFullscreen()
        .then(() => { isFullscreen = !!document.fullscreenElement; })
        .catch(() => { isFullscreen = false; });
    } else {
      document.exitFullscreen().finally(() => { isFullscreen = !!document.fullscreenElement; });
    }
  }

  function selectGuest(guest: Guest) {
    selectedGuest = guest;
    query = '';
    sheetCollapsed = false;
    sheetY = 0;
    sheetVelocity = 0;
    // Seated since the last poll: the layout is older than the guest list, so
    // fetch it now instead of showing the guest as unseated.
    if (guest.tableId != null && !tables.some(t => t.id === guest.tableId)) loadLayout();
  }

  async function backToSearch() {
    selectedGuest = null;
    query = '';
    sheetCollapsed = false;
    sheetY = 0;
    await tick();
    searchInput?.focus();
  }
  function formatDate(d: Date) {
    return d.toLocaleDateString('en-US', { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' });
  }

  function formatWeddingDate(dateStr: string) {
    const d = parseWeddingDate(dateStr);
    return d ? formatDate(d) : '';
  }

  const SPRING_EASE = 'cubic-bezier(0.2, 0.8, 0.2, 1)';

  function onSheetPointerDown(e: PointerEvent) {
    e.stopPropagation();
    handleMoved = false;
    sheetDragging = true;
    sheetStartY = e.clientY - sheetY;
    sheetLastY = e.clientY;
    sheetLastTime = performance.now();
    sheetVelocity = 0;
    if (sheetAnimFrame) cancelAnimationFrame(sheetAnimFrame);
    sheetAnimFrame = 0;
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
  }

  function onSheetPointerMove(e: PointerEvent) {
    if (!sheetDragging) return;
    if (Math.abs(e.clientY - (sheetStartY + sheetY)) > 3) handleMoved = true;
    const now = performance.now();
    const dt = now - sheetLastTime;
    const dy = e.clientY - sheetLastY;
    if (dt > 0) sheetVelocity = dy / dt * 16;
    sheetLastY = e.clientY;
    sheetLastTime = now;

    const raw = e.clientY - sheetStartY;
    if (raw > 0) {
      sheetY = raw * 0.4;
    } else {
      sheetY = raw;
    }
  }

  function onSheetPointerUp(e: PointerEvent) {
    // The handle sits inside the map view: do not let its pointerup reach
    // onMapPointerUp, whose swipe start may be stale from an earlier touch.
    e.stopPropagation();
    if (!sheetDragging) return;
    sheetDragging = false;

    const sheetEl = document.querySelector('.bottom-sheet');
    const sheetH = sheetEl ? sheetEl.getBoundingClientRect().height : 200;
    const collapseThreshold = sheetH * 0.35;

    const projected = sheetY + sheetVelocity * 8;

    if (sheetCollapsed) {
      if (projected < -30 || sheetVelocity < -2) {
        sheetCollapsed = false;
        animateSheetTo(0);
      } else {
        animateSheetTo(0);
      }
    } else {
      if (projected > collapseThreshold || sheetVelocity > 2) {
        sheetCollapsed = true;
        animateSheetTo(0);
      } else {
        animateSheetTo(0);
      }
    }
  }

  // Critically damped spring solver (Apple's damping=1.0, response=0.3s)
  const SPRING_RESPONSE = 0.3;

  function animateSheetTo(target: number, initialVelocity = sheetVelocity) {
    if (sheetAnimFrame) cancelAnimationFrame(sheetAnimFrame);
    if (prefersReducedMotion) { sheetAnimFrame = 0; sheetY = target; sheetVelocity = 0; return; }

    const start = sheetY;
    const v0 = initialVelocity;
    // Spring coefficient from response time: ω₀ = 2π / (response * √(1 - ζ²))
    // For ζ=1 (critically damped): ω₀ = 2π / response, but simpler closed form:
    // x(t) = (A + Bt) * e^(-ω₀t) where ω₀ = 4π / response
    const omega = 4 * Math.PI / SPRING_RESPONSE;
    const startTime = performance.now();

    function tick() {
      const elapsed = (performance.now() - startTime) / 1000;
      const decay = Math.exp(-omega * elapsed);
      // Critically damped: x(t) = (x0 + (v0/ω + x0)*ω*t) * e^(-ωt)
      const displacement = start - target;
      const coefficient = v0 * 1000 / 16 + omega * displacement;
      sheetY = target + (displacement + coefficient * elapsed) * decay;
      const velocity = (coefficient - omega * (displacement + coefficient * elapsed)) * decay;
      // Check convergence (velocity near zero and close to target)
      if (Math.abs(sheetY - target) < 0.5 && Math.abs(velocity) < 1) {
        sheetAnimFrame = 0;
        sheetY = target;
        sheetVelocity = 0;
        return;
      }
      if (elapsed < 2) { // safety: max 2s
        sheetAnimFrame = requestAnimationFrame(tick);
      } else {
        sheetAnimFrame = 0;
        sheetY = target;
        sheetVelocity = 0;
      }
    }
    sheetAnimFrame = requestAnimationFrame(tick);
  }

  let swipeStartX = $state(0);
  let swipeStartYMap = $state(0);

  function onMapPointerDown(e: PointerEvent) {
    swipeStartX = e.clientX;
    swipeStartYMap = e.clientY;
  }

  function onMapPointerUp(e: PointerEvent) {
    const dx = e.clientX - swipeStartX;
    const dy = e.clientY - swipeStartYMap;
    if (dx > 80 && Math.abs(dy) < 60 && swipeStartX < 60) {
      backToSearch();
    }
  }
</script>

<svelte:head>
  <title>{weddingName ? `${weddingName} – Kiosk` : 'Kiosk – WeddingDB'}</title>
  <meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover" />
  <meta name="apple-mobile-web-app-capable" content="yes" />
  <meta name="apple-mobile-web-app-status-bar-style" content="black-translucent" />
</svelte:head>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<main class="kiosk-root" class:reduced-motion={prefersReducedMotion}>
  <!-- Top Bar — translucent material, Apple-style -->
  <header class="top-bar">
    <div class="top-bar-inner">
      <div class="top-bar-left">
        {#if selectedGuest}
          <button
            class="back-btn"
            onclick={backToSearch}
            aria-label="返回搜索 / Back to search"
          >
            <ArrowLeft class="icon-sm" />
          </button>
        {:else}
          <div class="top-bar-brand">
            <Monitor class="icon-sm text-red" />
            <span class="top-bar-wedding-name text-align-left">{weddingName || 'Wedding'}</span>
          </div>
        {/if}
      </div>

      <!-- Center: always show kiosk title -->
      <div class="top-bar-center">
        {#if selectedGuest}
          <span class="top-bar-wedding-name">{weddingName || 'Wedding'}</span>
        {/if}
      </div>

      <div class="top-bar-right">
        {#if showingCachedGuests || (guestsError && guestsLoaded) || (layoutError && layoutLoaded)}
          <span class="offline-chip" title="显示上次保存的宾客名单 / Showing the last saved guest list"><span lang="zh">旧数据</span> / Stale data</span>
          <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button>
        {/if}
        <button class="icon-btn" onclick={toggleFullscreen} aria-label="切换全屏 / Toggle fullscreen">
          {#if isFullscreen}
            <Minimize class="icon-sm" />
          {:else}
            <Maximize class="icon-sm" />
          {/if}
        </button>
      </div>
    </div>
  </header>

  <!-- Content area -->
  {#if selectedGuest}
    <!-- Map View -->
    <div
      class="map-view"
      in:fly={{ x: 40, duration: 250, delay: 100, easing: (t) => 1 - Math.pow(1 - t, 3) }}
      out:fade={{ duration: 150 }}
      onpointerdown={onMapPointerDown}
      onpointerup={onMapPointerUp}
    >
      <HallMap
        tables={tables}
        {elements}
        {hallWidth}
        {hallHeight}
        selectedTableId={selectedGuest.tableId}
        tableGuests={tableGuests}
        dark={false}
        legendPosition="top-left"
      />

      <!-- Bottom Sheet — translucent material with drag -->
      {#if layoutLoading && !layoutLoaded}
        <div class="bottom-sheet sheet-content" role="status"><span lang="zh">座位加载中…</span> / Loading seating…</div>
      {:else if layoutError && !layoutLoaded}
        <div class="bottom-sheet sheet-content" role="alert"><span lang="zh">座位信息加载失败。</span> / Seating could not load. <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button></div>
      {:else if (layoutLoading || layoutError) && !hasValidTable}
        <div class="bottom-sheet sheet-content" role="status"><span lang="zh">座位信息已过期。</span> / Seating is not current. <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button></div>
      {:else if hasValidTable}
        <div
          class="bottom-sheet"
          class:sheet-dragging={sheetDragging}
          class:sheet-collapsed={sheetCollapsed}
          style="transform: translateY({sheetY}px); transition: {sheetDragging || sheetAnimFrame || prefersReducedMotion ? 'none' : `transform 350ms ${SPRING_EASE}`};"
        >
          <button type="button" class="sheet-handle" aria-label="展开或收起座位详情 / Toggle seating details" aria-expanded={!sheetCollapsed}
            onpointerdown={onSheetPointerDown} onpointermove={onSheetPointerMove} onpointerup={onSheetPointerUp}
            onpointercancel={(e) => { e.stopPropagation(); sheetDragging = false; animateSheetTo(0, 0); }}
            onclick={() => { if (!handleMoved) sheetCollapsed = !sheetCollapsed; }}>
            <span class="handle-bar"></span>
          </button>

          <div class="sheet-content">
            <div class="guest-header">
              <div class={cn(
                "avatar-circle",
                selectedGuest.isVip ? "avatar-vip" : "avatar-default"
              )}>
                {getInitials(selectedGuest.name)}
              </div>
              <div class="guest-info">
                <div class="guest-name-row">
                  <span class="guest-name" lang="zh">{selectedGuest.name}</span>
                  {#if selectedGuest.isVip}
                    <Star class="icon-xs text-gold fill-gold" />
                  {/if}
                </div>
                <div class="guest-meta-row">
                  <span class="guest-table-badge">{selectedTableLabel}</span>
                </div>
              </div>
            </div>

            {#if !sheetCollapsed}
              <div class="seat-display" in:fly={{ y: 12, duration: 200 }}>
                <div class="seat-block">
                  <div class="seat-label"><span lang="zh">餐桌</span> Table</div>
                  <div class="seat-value seat-value-large seat-value-accent">{selectedTableValue}</div>
                  {#if selectedTable?.isVip}
                    <span class="vip-tag">★ VIP</span>
                  {/if}
                </div>
                {#if $showSeatNumbers}
                  <div class="seat-divider"></div>
                  <div class="seat-block">
                    <div class="seat-label"><span lang="zh">座位</span> Seats</div>
                    <div class="seat-value seat-value-large">{formatSeatRange(selectedGuest.seatNumber, selectedGuest.pax, false)}</div>
                  </div>
                {/if}
                <div class="seat-divider"></div>
                <div class="seat-block">
                  <div class="seat-label"><span lang="zh">人数</span> Guests</div>
                  <div class="seat-value seat-value-large">{selectedGuest.pax}</div>
                </div>
              </div>

              <div class="sheet-hint">
                <MapPin class="icon-xs" />
                <span><span lang="zh">请在图上查找高亮的餐桌。</span> Look for the highlighted table on the map</span>
              </div>
            {/if}
          </div>
        </div>
      {:else if seatTableMissing}
        <div class="bottom-sheet sheet-content" role="status">
          <span lang="zh">座位信息更新中，请咨询接待台。</span> / Seating is updating. Please ask the reception desk.
          <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button>
        </div>
      {:else}
        <div class="bottom-sheet" style="transform: translateY({sheetY}px);">
          <button type="button" class="sheet-handle" aria-label="展开或收起座位详情 / Toggle seating details" aria-expanded={!sheetCollapsed}
            onpointerdown={onSheetPointerDown} onpointermove={onSheetPointerMove} onpointerup={onSheetPointerUp}
            onpointercancel={(e) => { e.stopPropagation(); sheetDragging = false; animateSheetTo(0, 0); }}
            onclick={() => { if (!handleMoved) sheetCollapsed = !sheetCollapsed; }}>
            <span class="handle-bar"></span>
          </button>
          <div class="sheet-content sheet-empty" hidden={sheetCollapsed}>
            <MapPin class="icon-lg text-gray-500" />
            <h3 class="font-bold text-gray-900 mb-1"><span lang="zh">未安排座位</span> / No Seat Assigned</h3>
            <p class="text-sm text-gray-500"><span lang="zh">请前往接待台查询座位。</span> / Please see the reception desk for seating.</p>
          </div>
        </div>
      {/if}
    </div>

  {:else}
    <!-- Search View -->
    <div class="search-view" in:fade={{ duration: 250 }}>
      {#if kioskBackgroundUrl}
        <div class="search-bg" style={`background-image: url(${kioskBackgroundUrl}); background-size: ${kioskBackgroundSize}; background-position: ${kioskBackgroundPosX} ${kioskBackgroundPosY}; filter: blur(${kioskBackgroundBlur}px); transform: scale(${kioskBackgroundBlur > 0 ? 1.1 : 1.05});`}></div>
        <div class="search-bg-overlay"></div>
      {/if}

      <div class="search-content">
        <div class="search-hero">
          {#if kioskLogoUrl}
            <img src={kioskLogoUrl} alt="Logo" class="hero-logo" width="112" height="112" loading="eager" decoding="async" style={`object-fit: ${kioskLogoSize}; object-position: ${kioskLogoPosX} ${kioskLogoPosY};`} />
          {:else}
            <div class="hero-icon">囍</div>
          {/if}
          <h1 class="hero-title">{weddingName || 'Wedding'}</h1>
          {#if weddingDateText}
            <p class="hero-date">{weddingDateText}</p>
          {/if}
          {#if venueName || venueAddress}
            <div class="hero-venue">
              <MapPin class="icon-sm hero-venue-icon" />
              <div class="hero-venue-text">
                {#if venueName}
                  <span class="hero-venue-name">{venueName}</span>
                {/if}
                {#if venueAddress}
                  <span class="hero-venue-address">{venueAddress}</span>
                {/if}
              </div>
            </div>
          {/if}
          {#if kioskDescription}
            <p class="hero-subtitle">{kioskDescription}</p>
          {/if}
        </div>

        <!-- Search Input — large touch target -->
        <div class="search-input-wrap">
          <Search class="search-icon" />
          <!-- svelte-ignore a11y_autofocus -->
          <input
            type="text"
            aria-label="搜索姓名 / Search your name"
            placeholder="输入姓名… / Type your name..."
            bind:value={query}
            class="search-input"
            bind:this={searchInput}
            autofocus
          />
          {#if query}
            <button class="search-clear" onclick={clearSearch} aria-label="清除搜索 / Clear search">
              <X class="icon-sm" />
            </button>
          {/if}
        </div>

        <!-- Results -->
        <p class="sr-only" role="status">{query.trim() ? `找到 ${results.length} 位宾客 / ${results.length} results` : ''}</p>
        {#if guestsLoading && !guestsLoaded && !allGuests.length}
          <p role="status"><span lang="zh">宾客加载中…</span> / Loading guests…</p>
        {:else if guestsError && !allGuests.length}
          <div class="empty-state" role="alert">
            <p class="font-medium"><span lang="zh">宾客名单加载失败</span> / Guest list could not load</p>
            <p class="text-sm mt-1 text-gray-500"><span lang="zh">请检查网络连接后重试。</span> Check the connection, then try again.</p>
            <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button>
          </div>
        {:else if results.length > 0}
          <div class="results-list">
            {#each results.slice(0, 8) as guest, i (guest.id)}
              <button
                class="result-card"
                style="animation-delay: {prefersReducedMotion ? '0ms' : `${i * 40}ms`}"
                onclick={() => selectGuest(guest)}
              >
                <div class={cn(
                  "result-avatar",
                  guest.isVip ? "avatar-vip" : "avatar-default"
                )}>
                  {getInitials(guest.name)}
                </div>
                <div class="result-info">
                  <div class="result-name-row">
                    <span class="result-name" lang="zh">{guest.name}</span>
                    {#if guest.isVip}
                      <Star class="icon-xs text-gold fill-gold" />
                    {/if}
                  </div>
                  <div class="result-meta">
                    {#if guest.tableId}
                      {@const label = tableName(guest.tableId, tables, '')}
                      <span class="meta-item"><MapPin class="icon-xs" />{label ? withTablePrefix(label) : '座位信息更新中 / Seating is updating'}</span>
                      {#if $showSeatNumbers}<span class="meta-item">{formatSeatRange(guest.seatNumber, guest.pax)}</span>{/if}
                      <span class="meta-item">{formatPartySize(guest.pax)}</span>
                    {:else}
                      <span class="meta-item text-gray-500"><span lang="zh">请咨询接待台</span> / Ask at the reception desk</span>
                    {/if}
                  </div>
                </div>
                <div class="result-chevron">
                  <svg class="icon-sm" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 5l7 7-7 7" /></svg>
                </div>
              </button>
            {/each}
            {#if results.length > 8}
              <p class="results-more"><span lang="zh">仅显示前 8 位，共 {results.length} 位；请输入更完整的姓名。</span> Showing 8 of {results.length}. Type more of your name.</p>
            {/if}
          </div>
        {:else if query.trim() && (guestsLoading || guestsError || showingCachedGuests)}
          <div class="empty-state" role="status">
            {guestsLoading ? '正在刷新宾客… / Refreshing guests…' : '已保存的宾客中无匹配。请刷新以查看当前宾客。 / No match in saved guests. Refresh to check current guests.'}
            <button class="retry-btn" onclick={retry}><span lang="zh">重试</span> / Retry</button>
          </div>
        {:else if query.trim().length > 0}
          <div class="empty-state">
            <Search class="icon-xl opacity-30" />
            <p class="font-medium"><span lang="zh">未找到宾客</span> / No guests found</p>
            <p class="text-sm mt-1 text-gray-500"><span lang="zh">请尝试输入更少的字母，或姓名的拼音。</span> Try fewer letters, or the pinyin of the name.</p>
          </div>
        {:else}
          <div class="empty-state">
            <Users class="icon-lg opacity-30" />
            <p class="text-sm text-gray-500"><span lang="zh">请输入姓名查找您的桌号。</span> Type your name to find your table</p>
          </div>
        {/if}
      </div>
    </div>
  {/if}
</main>

<style>
  /* ---------- Root ---------- */
  .kiosk-root {
    height: 100vh;
    height: 100dvh;
    overflow: hidden;
    background: linear-gradient(180deg, #FAF7F2 0%, #F5F0E8 50%, white 100%);
    color: #111827;
    display: flex;
    flex-direction: column;
    font-family: 'Inter', -apple-system, BlinkMacSystemFont, system-ui, sans-serif;
    -webkit-font-smoothing: antialiased;
    -webkit-tap-highlight-color: transparent;
  }

  .kiosk-root.reduced-motion * {
    animation-duration: 0.01ms !important;
    animation-iteration-count: 1 !important;
    transition-duration: 0.15s !important;
  }

  /* ---------- Top Bar ---------- */
  .top-bar {
    position: relative;
    z-index: 20;
    background: white;
    border-bottom: 1px solid #e5e7eb;
    flex-shrink: 0;
    padding-top: env(safe-area-inset-top, 0px);
  }

  .top-bar-inner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.75rem 1rem;
    gap: 0.75rem;
  }

  @media (min-width: 640px) {
    .top-bar-inner {
      padding: 0.875rem 2rem;
    }
  }

  .top-bar-left {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 0.5rem;
    min-width: 0;
  }

  .top-bar-center {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    min-width: 0;
  }

  .top-bar-wedding-name {
    font-weight: 700;
    font-size: 0.875rem;
    color: #111827;
    letter-spacing: -0.01em;
    text-align: center;
    overflow: hidden;
    overflow-wrap: anywhere;
    white-space: normal;
    max-width: 100%;
  }

  @media (min-width: 640px) {
    .top-bar-wedding-name {
      font-size: 1rem;
    }
  }

  .top-bar-right {
    flex-wrap: wrap;
    min-width: 0;
    flex: 1;
    display: flex;
    justify-content: flex-end;
  }
  .offline-chip {
    align-self: center;
    margin-right: 0.5rem;
    padding: 0.25rem 0.6rem;
    border-radius: 999px;
    background: rgba(161, 18, 23, 0.08);
    color: #A11217;
    font-size: 0.75rem;
    font-weight: 600;
    white-space: nowrap;
  }

  .top-bar-brand {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  /* ---------- Buttons ---------- */
  .back-btn, .icon-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 2.5rem;
    height: 2.5rem;
    border-radius: 0.75rem;
    background: rgba(0, 0, 0, 0.04);
    color: #4b5563;
    transition: background 100ms ease, transform 100ms ease, color 100ms ease;
    flex-shrink: 0;
    min-width: 44px;
    min-height: 44px;
  }

  .back-btn:active, .icon-btn:active {
    transform: scale(0.92);
    background: rgba(0, 0, 0, 0.08);
  }

  .back-btn:hover, .icon-btn:hover {
    background: rgba(0, 0, 0, 0.06);
    color: #111827;
  }

  /* ---------- Map View ---------- */
  .map-view {
    flex: 1;
    display: flex;
    flex-direction: column;
    position: relative;
    overflow: hidden;
  }

  /* ---------- Bottom Sheet ---------- */
  .bottom-sheet {
    position: absolute;
    bottom: 0;
    left: 0.5rem;
    right: 0.5rem;
    z-index: 30;
    background: rgba(255, 255, 255, 0.88);
    backdrop-filter: blur(16px) saturate(200%);
    -webkit-backdrop-filter: blur(16px) saturate(200%);
    border: 1px solid rgba(255, 255, 255, 0.6);
    padding-bottom: env(safe-area-inset-bottom, 0px);
    border-radius: 1.25rem 1.25rem 1rem 1rem;
    box-shadow:
      0 -4px 24px rgba(0, 0, 0, 0.08),
      0 -1px 4px rgba(0, 0, 0, 0.04),
      inset 0 1px 0 rgba(255, 255, 255, 0.9);
    overflow: hidden;
    max-height: 45vh;
    display: flex;
    flex-direction: column;
  }

  @media (min-width: 640px) {
    .bottom-sheet {
      left: auto;
      right: 1rem;
      bottom: 1rem;
      width: 22rem;
      max-height: none;
      max-width: calc(100% - 2rem);
      border-radius: 1.25rem;
    }
  }

  .sheet-dragging {
    transition: none !important;
  }

  .sheet-collapsed {
    max-height: 5.5rem;
    overflow: hidden;
    transition: max-height 350ms cubic-bezier(0.2, 0.8, 0.2, 1);
  }

  .sheet-collapsed .sheet-content {
    padding-bottom: 1rem;
  }

  .sheet-collapsed .guest-header {
    padding-bottom: 0;
    border-bottom: none;
  }

  .sheet-handle {
    width: 100%;
    min-height: 44px;
    flex-shrink: 0;
    align-items: center;
    display: flex;
    justify-content: center;
    padding: 0.5rem 0 0.25rem;
    cursor: grab;
    touch-action: none;
  }

  .sheet-handle:active {
    cursor: grabbing;
  }

  .handle-bar {
    width: 2.5rem;
    height: 0.25rem;
    border-radius: 9999px;
    background: rgba(0, 0, 0, 0.12);
  }

  .sheet-content {
    overflow-y: auto;
    min-height: 0;
    overflow-wrap: anywhere;
    padding: 0.25rem 1.25rem calc(1.25rem + env(safe-area-inset-bottom));
  }

  .sheet-empty {
    text-align: center;
    padding: 2rem 1.25rem;
  }

  /* ---------- Guest Header in Sheet ---------- */
  .guest-header {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    padding-bottom: 0.75rem;
    border-bottom: 1px solid rgba(0, 0, 0, 0.05);
  }

  .avatar-circle {
    width: 2.75rem;
    height: 2.75rem;
    border-radius: 50%;
    display: flex;
    align-items: center;
    justify-content: center;
    font-weight: 700;
    font-size: 0.875rem;
    flex-shrink: 0;
  }

  .avatar-default {
    background: #FDEAEA;
    color: #A11217;
    border: 2px solid #FAC5C5;
  }

  .avatar-vip {
    background: #FDF8E8;
    color: var(--color-gold-ink);
    border: 2px solid #E8CC6E;
  }

  .guest-info {
    flex: 1;
    min-width: 0;
  }

  .guest-name-row {
    display: flex;
    align-items: center;
    gap: 0.375rem;
  }

  .guest-name {
    font-weight: 600;
    color: #111827;
    overflow: hidden;
    overflow-wrap: anywhere;
    white-space: normal;
  }

  .guest-meta-row {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    margin-top: 0.125rem;
  }

  .guest-table-badge {
    font-size: 0.6875rem;
    font-weight: 700;
    color: #A11217;
    background: #FDEAEA;
    padding: 0.125rem 0.5rem;
    border-radius: 9999px;
    line-height: 1.4;
  }

  /* ---------- Seat Display ---------- */
  .seat-display {
    display: flex;
    align-items: stretch;
    justify-content: center;
    gap: 1.5rem;
    flex-wrap: wrap;
    row-gap: 1rem;
    padding: 1rem 0;
  }

  @media (min-width: 640px) {
    .seat-display {
      gap: 2rem;
    }
  }

  .seat-block {
    flex: 1 1 5rem;
    min-width: 0;
    text-align: center;
  }

  .seat-label {
    font-size: 0.625rem;
    text-transform: uppercase;
    letter-spacing: 0.08em;
    color: #6b7280;
    font-weight: 600;
    margin-bottom: 0.25rem;
  }

  .seat-value {
    overflow-wrap: anywhere;
    display: block;
    min-height: 2.75rem;
    font-size: 1.25rem;
    font-weight: 800;
    color: #111827;
    letter-spacing: -0.02em;
  }

  .seat-value-large {
    font-size: 2rem;
  }

  .seat-value-accent {
    color: #A11217;
  }

  .vip-tag {
    font-size: 0.625rem;
    color: var(--color-gold-ink);
    font-weight: 600;
  }

  .seat-divider {
    align-self: center;
    flex: 0 0 1px;
    width: 1px;
    height: 2.75rem;
    background: rgba(0, 0, 0, 0.08);
  }

  .sheet-hint {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 0.25rem;
    font-size: 0.6875rem;
    color: #6b7280;
    padding-top: 0.25rem;
  }

  /* ---------- Search View ---------- */
  .search-view {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    padding: 1.5rem;
    position: relative;
    overflow-y: auto;
    overflow-x: hidden;
    -webkit-overflow-scrolling: touch;
  }

  @media (min-width: 640px) {
    .search-view {
      padding: 2rem;
    }
  }

  .search-bg {
    position: fixed;
    inset: 0;
    transform: scale(1.05);
    pointer-events: none;
    z-index: 0;
  }

  /* Apple-style: backdrop-filter blur on overlay, not filter on bg image */
  .search-bg-overlay {
    position: fixed;
    inset: 0;
    background: rgba(255, 255, 255, 0.65);
    backdrop-filter: blur(24px) saturate(180%);
    -webkit-backdrop-filter: blur(24px) saturate(180%);
    pointer-events: none;
    z-index: 1;
  }

  .search-content {
    overflow-wrap: anywhere;
    width: 100%;
    max-width: 32rem;
    text-align: center;
    position: relative;
    z-index: 10;
    margin: auto 0;
    padding: 2rem 0;
  }

  /* ---------- Hero ---------- */
  /* Opaque surface keeps the small supporting text readable over any image. */
  .empty-state, .results-more { background: white; border-radius: 1rem; padding: 1rem; }
  .search-hero {
    margin-bottom: 2rem;
  }

  @media (min-width: 640px) {
    .search-hero {
      margin-bottom: 2.5rem;
    }
  }

  .hero-logo {
    width: 7rem;
    height: 7rem;
    margin: 0 auto 1rem;
    border-radius: 1.25rem;
    object-fit: cover;
    box-shadow: 0 8px 32px rgba(0, 0, 0, 0.12);
  }

  @media (min-width: 640px) {
    .hero-logo {
      width: 8rem;
      height: 8rem;
      margin-bottom: 1.5rem;
    }
  }

  .hero-icon {
    width: 7rem;
    height: 7rem;
    margin: 0 auto 1rem;
    border-radius: 1.25rem;
    background: #A11217;
    display: flex;
    align-items: center;
    justify-content: center;
    color: #D4AF37;
    font-size: 2.5rem;
    font-weight: 700;
    font-family: var(--font-serif);
    box-shadow: 0 8px 32px rgba(161, 18, 23, 0.3);
  }

  @media (min-width: 640px) {
    .hero-icon {
      width: 8rem;
      height: 8rem;
      font-size: 3rem;
      margin-bottom: 1.5rem;
    }
  }

  .hero-title {
    font-size: 1.875rem;
    font-weight: 800;
    color: #111827;
    letter-spacing: -0.025em;
    margin-bottom: 0.5rem;
  }

  @media (min-width: 640px) {
    .hero-title {
      font-size: 2.5rem;
    }
  }

  .hero-date {
    font-size: 0.875rem;
    font-weight: 500;
    color: #6b7280;
    letter-spacing: 0.04em;
    margin-bottom: 0.5rem;
    text-transform: uppercase;
  }

  @media (min-width: 640px) {
    .hero-date {
      font-size: 1rem;
      letter-spacing: 0.02em;
    }
  }

  .hero-subtitle {
    color: #6b7280;
    font-size: 0.9375rem;
  }

  .hero-venue {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 0.5rem;
    margin: 0.75rem auto 1rem;
    padding: 0.5rem 0.75rem;
    background: rgba(0, 0, 0, 0.03);
    border-radius: 0.5rem;
    max-width: 28rem;
  }

  .hero-venue-icon {
    color: #6b7280;
    flex-shrink: 0;
  }

  .hero-venue-text {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.125rem;
    min-width: 0;
  }

  .hero-venue-name {
    font-size: 0.8125rem;
    font-weight: 600;
    color: #374151;
    line-height: 1.3;
    text-align: center;
  }

  .hero-venue-address {
    font-size: 0.75rem;
    color: #6b7280;
    line-height: 1.4;
    text-align: center;
    overflow-wrap: break-word;
  }

  /* ---------- Search Input ---------- */
  .search-input-wrap {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    margin-bottom: 2rem;
    background: rgba(255, 255, 255, 0.9);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    border: 1.5px solid rgba(0, 0, 0, 0.08);
    border-radius: 1.25rem;
    padding: 0 1.25rem;
    transition: border-color 200ms ease, box-shadow 200ms ease;
  }

  .search-input-wrap:focus-within {
    border-color: #A11217;
    box-shadow: 0 0 0 3px rgba(161, 18, 23, 0.1), 0 4px 16px rgba(0, 0, 0, 0.06);
  }

  .search-input-wrap:active {
    transform: scale(0.98);
    transition: transform 100ms ease;
  }

  .search-icon {
    width: 1.25rem;
    height: 1.25rem;
    color: #6b7280;
    flex-shrink: 0;
  }
  .search-clear {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 44px;
    height: 44px;
    margin-right: -0.5rem;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: #6b7280;
    flex-shrink: 0;
  }
  .search-clear:hover,
  .search-clear:focus-visible {
    background: rgba(0, 0, 0, 0.05);
    color: #111827;
  }

  .search-input {
    flex: 1;
    border: none;
    background: transparent;
    padding: 1rem 0;
    font-size: 1.125rem;
    line-height: 1.5;
    color: #111827;
    outline: none;
    min-width: 0;
  }

  @media (min-width: 640px) {
    .search-input {
      font-size: 1.25rem;
    }
  }

  .search-input::placeholder {
    color: #6b7280;
  }

  /* ---------- Results ---------- */
  .results-list {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    text-align: left;
  }
  .results-more {
    margin: 0.25rem 0 0;
    font-size: 0.875rem;
    color: #6b7280;
    text-align: center;
  }

  .result-card {
    display: flex;
    align-items: center;
    gap: 1rem;
    background: rgba(255, 255, 255, 0.9);
    backdrop-filter: blur(8px);
    -webkit-backdrop-filter: blur(8px);
    border: 1px solid rgba(0, 0, 0, 0.06);
    border-radius: 1rem;
    padding: 1rem;
    text-align: left;
    width: 100%;
    transition: transform 150ms ease, border-color 150ms ease, box-shadow 150ms ease;
    box-shadow: 0 1px 3px rgba(0, 0, 0, 0.04);
    animation: resultEnter 350ms cubic-bezier(0.2, 0.8, 0.2, 1) both;
  }

  .result-card:active {
    transform: scale(0.96);
  }

  .result-card:hover {
    border-color: rgba(161, 18, 23, 0.2);
    box-shadow: 0 4px 12px rgba(0, 0, 0, 0.06);
  }

  @keyframes resultEnter {
    from {
      opacity: 0;
      transform: translateY(8px) scale(0.98);
    }
    to {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }

  .result-avatar {
    width: 3rem;
    height: 3rem;
    border-radius: 50%;
    display: flex;
    align-items: center;
    justify-content: center;
    font-weight: 700;
    font-size: 1rem;
    flex-shrink: 0;
  }

  .result-info {
    flex: 1;
    min-width: 0;
  }

  .result-name-row {
    display: flex;
    align-items: center;
    gap: 0.375rem;
  }

  .result-name {
    font-weight: 600;
    color: #111827;
    overflow: hidden;
    overflow-wrap: anywhere;
    white-space: normal;
    transition: color 150ms ease;
  }

  .result-card:hover .result-name {
    color: #A11217;
  }

  .result-meta {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    margin-top: 0.125rem;
    flex-wrap: wrap;
  }

  .meta-item {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    font-size: 0.8125rem;
    color: #6b7280;
  }

  .result-chevron {
    color: #d1d5db;
    flex-shrink: 0;
    transition: color 150ms ease, transform 150ms ease;
  }

  .result-card:hover .result-chevron {
    color: #A11217;
    transform: translateX(2px);
  }

  /* ---------- Empty State ---------- */
  .empty-state {
    text-align: center;
    padding: 2rem 1rem;
    color: #6b7280;
  }

  .retry-btn {
    display: block;
    min-height: 2.75rem;
    margin: 0.75rem auto 0;
    padding: 0.5rem 1.5rem;
    border: 0;
    border-radius: 0.75rem;
    background: #A11217;
    color: white;
    font-size: 0.9375rem;
    font-weight: 700;
    cursor: pointer;
  }
  .top-bar-right .retry-btn {
    min-height: 2.75rem;
    margin: 0;
    padding: 0.25rem 0.875rem;
    font-size: 0.8125rem;
  }


  /* ---------- Icon Sizes ---------- */
  :global(.icon-xs) {
    width: 0.875rem;
    height: 0.875rem;
    flex-shrink: 0;
  }

  :global(.icon-sm) {
    width: 1.125rem;
    height: 1.125rem;
    flex-shrink: 0;
  }

  :global(.icon-lg) {
    width: 2rem;
    height: 2rem;
    flex-shrink: 0;
    display: block;
    margin: 0 auto 0.75rem;
  }

  :global(.icon-xl) {
    width: 3rem;
    height: 3rem;
    flex-shrink: 0;
    display: block;
    margin: 0 auto 0.75rem;
  }

  /* ---------- Utility ---------- */
  .text-red { color: #A11217; }
  .fill-gold { fill: #D4AF37; }
  .text-gray-500 { color: #6b7280; }
  .font-bold { font-weight: 700; }
  .font-medium { font-weight: 500; }
  .mx-auto { margin-left: auto; margin-right: auto; }
  .mb-1 { margin-bottom: 0.25rem; }
  .mb-3 { margin-bottom: 0.75rem; }
  .mt-1 { margin-top: 0.25rem; }
  .opacity-30 { opacity: 0.3; }

  /* ---------- Reduced Motion ---------- */
  @media (prefers-reduced-motion: reduce) {
    .result-card {
      animation: none;
    }

    .search-input-wrap,
    .result-card,
    .back-btn,
    .icon-btn {
      transition: none;
      transform: none;
    }

    .result-card:active, .back-btn:active, .icon-btn:active, .search-input-wrap:active { transform: none; }

    .sheet-collapsed {
      transition: none;
    }

  }
</style>
