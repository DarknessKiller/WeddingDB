<script module lang="ts">
  // Mirrors backend/internal/handlers/upload.go and sanitizeURL in wedding.go,
  // so an upload is refused before the bytes are sent and a pasted URL cannot
  // break out of the CSS preview.
  const MAX_UPLOAD_FILE_BYTES = 5 * 1024 * 1024;
  const IMAGE_EXTENSIONS = ['.jpg', '.jpeg', '.png', '.gif', '.webp', '.svg'];

  /** The server's size cap and extension allowlist; null when the file passes. */
  export function uploadError(file: { name: string; size: number }): string | null {
    if (file.size > MAX_UPLOAD_FILE_BYTES) return 'File too large (max 5 MiB)';
    const ext = file.name.slice(file.name.lastIndexOf('.')).toLowerCase();
    if (!IMAGE_EXTENSIONS.includes(ext)) return 'File type not allowed. Use JPG, PNG, GIF, WebP, or SVG';
    return null;
  }

  /** The server's sanitizeURL: http(s) or / ./ paths, no CSS-breaking characters. */
  export function sanitizeImageUrl(value: string): string {
    const s = value.trim();
    if (!s || s.startsWith('//')) return '';
    const allowed = s.startsWith('https://') || s.startsWith('http://') || s.startsWith('/') || s.startsWith('./');
    if (!allowed) return '';
    // A backslash, whitespace, parenthesis or quote ends an unquoted CSS url() early.
    if (/[()"';}{\\ \t\r\n]/.test(s)) return '';
    return s;
  }
</script>

<script lang="ts">
  import Upload from 'lucide-svelte/icons/upload';
import X from 'lucide-svelte/icons/x';
import Move from 'lucide-svelte/icons/move';
import Maximize2 from 'lucide-svelte/icons/maximize-2';
  import { uploadFile } from '#lib/api/client.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { addToast } from '#lib/stores/index.ts';

  let {
    value = $bindable(''),
    size = $bindable('cover'),
    posX = $bindable('50%'),
    posY = $bindable('50%'),
    blur = $bindable(0),
    label = 'Image',
    accept = '.jpg,.jpeg,.png,.gif,.webp,.svg',
    showBlur = false,
    aspect = 'video',
  }: {
    value: string;
    size: string;
    posX: string;
    posY: string;
    blur?: number;
    label: string;
    accept?: string;
    showBlur?: boolean;
    aspect?: string;
  } = $props();
  const uid = $props.id();

  // A stored 0 must stay 0: only an unparsable value falls back to the centre.
  function percent(v: string) {
    const n = Number.parseInt(v, 10);
    return Number.isNaN(n) ? 50 : n;
  }

  let uploading = $state(false);

  // Only a URL the server would accept reaches the preview and the saved value.
  let safeUrl = $derived(sanitizeImageUrl(value));

  async function handleFile(e: Event) {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    const invalid = uploadError(file);
    if (invalid) {
      addToast(invalid, 'error');
      input.value = '';
      return;
    }
    uploading = true;
    try {
      const result = await uploadFile(file);
      value = result.url;
      addToast(`${label} uploaded. Press Save Settings to apply.`, 'success');
    } catch (err: any) {
      addToast(err.message || 'Upload failed', 'error');
    } finally {
      uploading = false;
      input.value = '';
    }
  }

  function handleUrl(e: Event) {
    const input = e.target as HTMLInputElement;
    const raw = input.value.trim();
    const url = sanitizeImageUrl(raw);
    if (raw && !url) {
      addToast('Image URL must be http(s) or a / path, with no spaces, quotes, parentheses or braces', 'error');
      return;
    }
    value = url;
  }

  function clear() {
    value = '';
    size = 'cover';
    posX = '50%';
    posY = '50%';
    blur = 0;
  }
</script>

<div class="space-y-3">
  <!-- Current image + controls -->
  {#if value}
    <div class="relative rounded-xl overflow-hidden border border-gray-200">
      <!-- Preview -->
      <div class="relative {aspect === 'square' ? 'aspect-square' : aspect === 'portrait' ? 'aspect-[9/16]' : 'aspect-video'} overflow-hidden bg-gray-100">
        {#if aspect === 'square'}
          <img src={safeUrl} alt={label} class="absolute inset-0 w-full h-full object-cover" style={`object-position: ${posX} ${posY};`} />
        {:else}
          <div
            class="absolute inset-0 bg-cover bg-no-repeat transition-all duration-300"
            style={`${safeUrl ? `background-image: url("${safeUrl}"); ` : ''}background-size: ${size}; background-position: ${posX} ${posY}; filter: blur(${blur}px); transform: scale(${blur > 0 ? 1.1 : 1});`}
          ></div>
        {/if}
        <!-- Remove button -->
        <button onclick={clear} class="absolute top-2 right-2 p-1.5 bg-white/90 rounded-lg hover:bg-white transition-colors shadow-sm z-10" aria-label="Remove image">
          <X class="w-4 h-4 text-gray-600" />
        </button>
      </div>

      <!-- Controls -->
      <div class="p-3 bg-gray-50 space-y-3">
        <!-- Size -->
        <div>
          <label class="flex items-center gap-1.5 text-xs font-medium text-gray-600 mb-1">
            <Maximize2 class="w-3 h-3" /> Size
          </label>
          <div class="flex gap-1">
            {#each ['cover', 'contain', 'auto'] as opt}
              <button
                onclick={() => size = opt}
                class="flex-1 px-2 py-1.5 text-xs font-medium rounded-lg border transition-colors {size === opt ? 'bg-red text-white border-red' : 'bg-white text-gray-600 border-gray-200 hover:bg-gray-50'}"
              >
                {opt}
              </button>
            {/each}
          </div>
        </div>

        <!-- Position -->
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label for="{uid}-posx" class="flex items-center justify-between text-xs font-medium text-gray-600 mb-1">
              <span class="flex items-center gap-1"><Move class="w-3 h-3" /> Position X</span>
              <span class="text-gray-500">{posX}</span>
            </label>
            <input id="{uid}-posx" type="range" min="0" max="100" step="1" value={percent(posX)}
              oninput={(e) => posX = `${(e.target as HTMLInputElement).value}%`}
              class="w-full h-1.5 bg-gray-200 rounded-lg appearance-none cursor-pointer accent-red" />
          </div>
          <div>
            <label for="{uid}-posy" class="flex items-center justify-between text-xs font-medium text-gray-600 mb-1">
              <span class="flex items-center gap-1"><Move class="w-3 h-3" /> Position Y</span>
              <span class="text-gray-500">{posY}</span>
            </label>
            <input id="{uid}-posy" type="range" min="0" max="100" step="1" value={percent(posY)}
              oninput={(e) => posY = `${(e.target as HTMLInputElement).value}%`}
              class="w-full h-1.5 bg-gray-200 rounded-lg appearance-none cursor-pointer accent-red" />
          </div>
        </div>

        <!-- Blur -->
        {#if showBlur}
          <div>
            <label for="{uid}-blur" class="flex items-center justify-between text-xs font-medium text-gray-600 mb-1">
              <span>Blur</span>
              <span class="text-gray-500">{blur}px</span>
            </label>
            <input id="{uid}-blur" type="range" min="0" max="20" step="1" bind:value={blur}
              class="w-full h-1.5 bg-gray-200 rounded-lg appearance-none cursor-pointer accent-red" />
          </div>
        {/if}
      </div>
    </div>
  {:else}
    <!-- Upload area -->
    <input id="{uid}-upload" type="file" {accept} class="sr-only peer" onchange={handleFile} />
    <label for="{uid}-upload" class="flex flex-col items-center justify-center h-32 border-2 border-dashed border-gray-200 rounded-xl cursor-pointer hover:border-red/50 hover:bg-red-50/30 transition-colors peer-focus-visible:ring-2 peer-focus-visible:ring-red">
      {#if uploading}
        <div class="w-6 h-6 border-2 border-red/30 border-t-red rounded-full animate-spin mb-2"></div>
        <span class="text-xs text-gray-500">Uploading...</span>
      {:else}
        <Upload class="w-6 h-6 text-gray-500 mb-2" />
        <span class="text-xs text-gray-500">Click to upload {label}</span>
        <span class="text-xs text-gray-500 mt-0.5">or paste a URL below</span>
      {/if}
    </label>

    <!-- URL input fallback -->
    <div class="relative">
      <input
        type="url"
        aria-label="Image URL"
        maxlength={LIMITS.url}
        onchange={handleUrl}
        placeholder="Or paste image URL..."
        class="w-full px-3 py-2 border border-gray-200 rounded-lg text-xs bg-white focus:border-red focus:ring-1 focus:ring-red/15 outline-none transition-all"
      />
    </div>
  {/if}
</div>
