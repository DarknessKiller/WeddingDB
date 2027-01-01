<script lang="ts">
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import { addToast, showSeatNumbers, setShowSeatNumbers } from '#lib/stores/index.ts';
  import { page } from '$app/state';
  import { getWedding, updateKioskSettings, type Wedding, type KioskSettings } from '#lib/api/weddings.ts';
  import Monitor from 'lucide-svelte/icons/monitor';
import Save from 'lucide-svelte/icons/save';
import Loader2 from 'lucide-svelte/icons/loader-2';
import ExternalLink from 'lucide-svelte/icons/external-link';
import Copy from 'lucide-svelte/icons/copy';
import Image from 'lucide-svelte/icons/image';
import Type from 'lucide-svelte/icons/type';
import FileText from 'lucide-svelte/icons/file-text';
import Upload from 'lucide-svelte/icons/upload';
import MapPin from 'lucide-svelte/icons/map-pin';
  import ImageEditor from '#lib/components/ui/ImageEditor.svelte';
  import { uploadFile } from '#lib/api/client.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { changedFields } from '#lib/utils/changedFields.ts';
  import { copyText } from '#lib/utils/clipboard.ts';
  import { beforeNavigate } from '$app/navigation';
  import { onMount } from 'svelte';

  let wid = $derived(page.params.wid ?? '');
  let wedding = $state<Wedding | null>(null);
  let loading = $state(true);
  let loadError = $state(false);
  let saving = $state(false);

  let kioskDescription = $state('');
  let kioskLogoUrl = $state('');
  let kioskBackgroundUrl = $state('');
  let kioskBackgroundBlur = $state(0);
  let kioskBackgroundSize = $state('cover');
  let kioskBackgroundPosX = $state('50%');
  let kioskBackgroundPosY = $state('50%');
  let kioskLogoSize = $state('contain');
  let kioskLogoPosX = $state('50%');
  let kioskLogoPosY = $state('50%');
  let kioskIdleResetSeconds = $state(0);
  let weddingNameEdit = $state('');
  let venueName = $state('');
  let venueAddress = $state('');

  // Form values as loaded or last saved; Save sends only fields that differ.
  let loadedKiosk: ReturnType<typeof kioskPayload> | null = null;

  async function loadSettings() {
    const forWid = wid;
    try {
      const loaded = await getWedding(forWid);
      if (forWid !== wid) return;
      wedding = loaded;
      if (wedding) {
        weddingNameEdit = wedding?.name ?? '';
        venueName = wedding.venueName ?? '';
        venueAddress = wedding.venueAddress ?? '';
        kioskDescription = wedding.kioskDescription ?? '';
        kioskLogoUrl = wedding.kioskLogoUrl ?? '';
        kioskBackgroundUrl = wedding.kioskBackgroundUrl ?? '';
        kioskBackgroundBlur = wedding.kioskBackgroundBlur ?? 0;
        kioskBackgroundSize = wedding.kioskBackgroundSize || 'cover';
        kioskBackgroundPosX = wedding.kioskBackgroundPosX || '50%';
        kioskBackgroundPosY = wedding.kioskBackgroundPosY || '50%';
        kioskLogoSize = wedding.kioskLogoSize || 'contain';
        kioskLogoPosX = wedding.kioskLogoPosX || '50%';
        kioskLogoPosY = wedding.kioskLogoPosY || '50%';
        setShowSeatNumbers(wedding.id, wedding.showSeatNumbers ?? false);
        kioskIdleResetSeconds = wedding.kioskIdleResetSeconds ?? 0;
        loadedKiosk = kioskPayload();
      }
    } catch {
      if (forWid === wid) {
        loadError = true;
        addToast('Failed to load settings', 'error');
      }
    } finally {
      if (forWid === wid) loading = false;
    }
  }

  $effect(() => {
    if (!wid) return;
    loading = true;
    loadError = false;
    void loadSettings();
  });

  function kioskPayload() {
    return {
      venueName, venueAddress, kioskDescription, kioskLogoUrl,
      kioskBackgroundUrl, kioskBackgroundBlur, kioskBackgroundSize,
      kioskBackgroundPosX, kioskBackgroundPosY, kioskLogoSize,
      kioskLogoPosX, kioskLogoPosY,
      kioskIdleResetSeconds,
    };
  }

  let togglingSeats = $state(false);
  async function toggleSeatNumbers() {
    if (!wedding || togglingSeats) return;
    // The toggle belongs to the wedding that started it, as does its revert.
    const forWid = wid;
    const targetWid = wedding.id;
    const next = !$showSeatNumbers;
    setShowSeatNumbers(targetWid, next);
    togglingSeats = true;
    try {
      await updateKioskSettings(targetWid, { showSeatNumbers: next }); // omitted fields stay unchanged, so unsaved form edits are not sent
    } catch (e: any) {
      if (forWid !== wid) return;
      setShowSeatNumbers(targetWid, !next);
      addToast(e.message ?? 'Failed to save', 'error');
    } finally {
      togglingSeats = false;
    }
  }
  async function handleSave() {
    if (!wedding) return;
    // A route switch mid-save must not write this wedding's result into the new one.
    const forWid = wid;
    const targetWid = wedding.id;
    const name = weddingNameEdit.trim();
    if (!name) {
      addToast('Wedding name is required', 'error');
      return;
    }
    saving = true;
    try {
      const sent = kioskPayload();
      const updated = await updateKioskSettings(targetWid, {
        ...(name !== wedding.name ? { name } : {}),
        // showSeatNumbers is saved by its toggle only.
        ...(loadedKiosk ? changedFields(sent, loadedKiosk) : sent),
      });
      if (forWid !== wid) return;
      loadedKiosk = sent;
      wedding = updated;
      weddingTitle.set(updated.name ?? '');
      weddingNameEdit = updated.name;
      addToast('Kiosk settings saved', 'success');
    } catch (e: any) {
      if (forWid !== wid) return;
      addToast(e.message ?? 'Failed to save', 'error');
    } finally {
      saving = false;
    }
  }

  async function copyKioskLink() {
    if (!wedding) return;
    const url = `${window.location.origin}/kiosk/${wedding.id}`;
    if (await copyText(url)) addToast('Kiosk link copied!', 'success');
    else addToast('Failed to copy', 'error');
  }

  // Unsaved name/form edits would be discarded silently on navigation.
  function hasUnsavedChanges() {
    if (!wedding || !loadedKiosk) return false;
    if (weddingNameEdit.trim() !== (wedding.name ?? '')) return true;
    return Object.keys(changedFields(kioskPayload(), loadedKiosk)).length > 0;
  }

  beforeNavigate((nav) => {
    if (saving || !hasUnsavedChanges()) return;
    if (!confirm('Discard unsaved kiosk settings?')) nav.cancel();
  });

  // Reload/close: beforeNavigate only sees in-app navigation.
  onMount(() => {
    const warn = (e: BeforeUnloadEvent) => { if (hasUnsavedChanges()) e.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  });
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Settings` : 'Settings – WeddingDB'}</title></svelte:head>


<div class="p-4 sm:p-7 max-w-2xl mx-auto">
  <h1 class="text-xl font-bold text-gray-900 mb-6" style="letter-spacing: -0.02em;">Settings</h1>

  {#if loading}
    <div class="space-y-4">
      {#each Array(2) as _}
        <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-6 animate-pulse">
          <div class="h-5 bg-gray-100 rounded w-40 mb-4"></div>
          <div class="space-y-3">
            <div class="h-10 bg-gray-100 rounded-xl"></div>
            <div class="h-20 bg-gray-100 rounded-xl"></div>
          </div>
        </div>
      {/each}
    </div>
  {:else if loadError || !wedding}
    <div class="flex flex-col items-center justify-center py-20 text-center">
      <p class="text-red font-medium">Failed to load settings</p>
      <button onclick={() => { loading = true; loadError = false; void loadSettings(); }} class="mt-4 min-h-11 px-4 py-2 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors">
        Retry
      </button>
    </div>
  {:else}
    <div class="space-y-6">
      <!-- Kiosk Quick Access -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-5 shadow-sm">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex items-center gap-3">
            <div class="w-10 h-10 rounded-xl bg-red flex items-center justify-center text-white"><Monitor class="w-5 h-5" /></div>
            <div>
              <h3 class="font-semibold text-gray-900 text-sm">Kiosk Mode</h3>
              <p class="text-xs text-gray-500">Guest seat-finding kiosk screen</p>
            </div>
          </div>
          <div class="flex gap-2">
            <button onclick={copyKioskLink} class="min-h-11 px-3 py-2 text-xs font-semibold bg-gray-100 hover:bg-gray-200 text-gray-700 rounded-xl transition-colors flex items-center gap-1.5">
              <Copy class="w-3.5 h-3.5" /> Copy Link
            </button>
            <a href="/kiosk/{wedding ? wedding.id : ''}" target="_blank"
              class="min-h-11 px-3 py-2 text-xs font-semibold bg-red text-white rounded-xl hover:bg-red-light transition-colors flex items-center gap-1.5">
              <ExternalLink class="w-3.5 h-3.5" /> Preview
            </a>
          </div>
        </div>
      </div>

      <!-- Kiosk Customization -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-5 sm:p-6 shadow-sm">
        <h3 class="font-bold text-gray-900 mb-5" style="letter-spacing: -0.01em;">Kiosk Display Settings</h3>

        <div class="space-y-5">
          <!-- Wedding Name -->
          <div>
            <label for="wedding-name" class="flex items-center gap-1.5 text-sm font-semibold text-gray-700 mb-1.5">
              <Type class="w-4 h-4 text-gray-500" /> Wedding Name
            </label>
            <input id="wedding-name" type="text" bind:value={weddingNameEdit}
              placeholder="e.g. Sarah & John's Wedding" required maxlength={LIMITS.name}
              class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-red focus:ring-2 focus:ring-red/15 outline-none transition-all" />
            <p class="text-xs text-gray-500 mt-1">Name displayed in the kiosk header</p>
          </div>

          <!-- Venue Name -->
          <div>
            <label for="venue-name" class="flex items-center gap-1.5 text-sm font-semibold text-gray-700 mb-1.5">
              <MapPin class="w-4 h-4 text-gray-500" /> Venue Name
            </label>
            <input id="venue-name" type="text" bind:value={venueName}
              placeholder="e.g. Grand Ballroom" maxlength={LIMITS.venueName}
              class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-red focus:ring-2 focus:ring-red/15 outline-none transition-all" />
            <p class="text-xs text-gray-500 mt-1">Name of the venue or hall</p>
          </div>

          <!-- Venue Address -->
          <div>
            <label for="venue-address" class="flex items-center gap-1.5 text-sm font-semibold text-gray-700 mb-1.5">
              <MapPin class="w-4 h-4 text-gray-500" /> Venue Address
            </label>
            <input id="venue-address" type="text" bind:value={venueAddress}
              placeholder="e.g. 123 Main Street, City" maxlength={LIMITS.venueAddress}
              class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-red focus:ring-2 focus:ring-red/15 outline-none transition-all" />
            <p class="text-xs text-gray-500 mt-1">Address shown on the kiosk screen</p>
          </div>

          <!-- Description -->
          <div>
            <label for="kiosk-desc" class="flex items-center gap-1.5 text-sm font-semibold text-gray-700 mb-1.5">
              <FileText class="w-4 h-4 text-gray-500" /> Description
            </label>
            <textarea id="kiosk-desc" bind:value={kioskDescription} maxlength={LIMITS.kioskDescription} rows="2"
              placeholder="e.g. Enter your name to find your table and seat"
              class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-red focus:ring-2 focus:ring-red/15 outline-none transition-all resize-none"></textarea>
          </div>

          <!-- Logo -->
          <div>
            <!-- svelte-ignore a11y_label_has_associated_control -->
            <label class="text-sm font-semibold text-gray-700 mb-1.5 block">Logo</label>
            <ImageEditor
              bind:value={kioskLogoUrl}
              bind:size={kioskLogoSize}
              bind:posX={kioskLogoPosX}
              bind:posY={kioskLogoPosY}
              label="Logo"
              aspect="square"
            />
          </div>

          <!-- Background -->
          <div>
            <!-- svelte-ignore a11y_label_has_associated_control -->
            <label class="text-sm font-semibold text-gray-700 mb-1.5 block">Background Image</label>
            <ImageEditor
              bind:value={kioskBackgroundUrl}
              bind:size={kioskBackgroundSize}
              bind:posX={kioskBackgroundPosX}
              bind:posY={kioskBackgroundPosY}
              bind:blur={kioskBackgroundBlur}
              showBlur
              label="Background"
            />
          </div>
          <!-- Idle reset -->
          <div class="pt-2 border-t border-gray-100">
            <label for="kiosk-idle-reset" class="text-sm font-semibold text-gray-700 mb-1.5 block">Auto-reset after inactivity</label>
            <select id="kiosk-idle-reset" bind:value={kioskIdleResetSeconds}
              class="w-full px-4 py-2.5 border border-gray-200 rounded-xl text-sm bg-white focus:border-red focus:ring-2 focus:ring-red/15 outline-none transition-all">
              <option value={0}>Off</option>
              <option value={120}>2 minutes</option>
              <option value={300}>5 minutes</option>
              <option value={600}>10 minutes</option>
            </select>
            <p class="text-xs text-gray-500 mt-1">Clears the search and any guest name from the kiosk. Off by default.</p>
          </div>
        </div>

        <!-- Save -->
        <div class="mt-6 flex justify-end">
          <button onclick={handleSave} disabled={saving}
            class="px-5 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50 flex items-center gap-2">
            {#if saving}
              <Loader2 class="w-4 h-4 text-white animate-spin" /> Saving...
            {:else}
              <Save class="w-4 h-4" /> Save Settings
            {/if}
          </button>
        </div>
      </div>

      <!-- Seat Numbers Toggle -->
      <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-5 shadow-sm">
        <div class="flex items-center justify-between py-1">
          <div>
            <p class="text-sm font-semibold text-gray-900">Show Seat Numbers</p>
            <p class="text-xs text-gray-500">Display individual seat numbers on the kiosk, check-in, and admin screens</p>
          </div>
          <button onclick={toggleSeatNumbers}
            disabled={togglingSeats}
            aria-label="Toggle seat numbers"
            role="switch"
            aria-checked={$showSeatNumbers}
            class="relative inline-flex h-6 w-11 items-center rounded-full transition-colors {$showSeatNumbers ? 'bg-deep-red' : 'bg-gray-200'}">
            <span class="inline-block h-4 w-4 transform rounded-full bg-white transition-transform {$showSeatNumbers ? 'translate-x-6' : 'translate-x-1'}"></span>
          </button>
        </div>
      </div>
    </div>
  {/if}
</div>
