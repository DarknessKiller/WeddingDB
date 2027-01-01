<script lang="ts">
  import Plus from 'lucide-svelte/icons/plus';
import Trash2 from 'lucide-svelte/icons/trash-2';
import Save from 'lucide-svelte/icons/save';
import X from 'lucide-svelte/icons/x';
import RotateCw from 'lucide-svelte/icons/rotate-cw';
import Maximize2 from 'lucide-svelte/icons/maximize-2';
import Magnet from 'lucide-svelte/icons/magnet';
import ChevronsUp from 'lucide-svelte/icons/chevrons-up';
import ChevronsDown from 'lucide-svelte/icons/chevrons-down';
import Undo2 from 'lucide-svelte/icons/undo-2';
import Redo2 from 'lucide-svelte/icons/redo-2';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { clampHallSize, clampElementSize, HALL_MAX, HALL_MIN, ELEMENT_MAX, ELEMENT_MIN } from '#lib/utils/layout.ts';
  import { clampTableCapacity } from '#lib/utils/seat.ts';
import AlignStartVertical from 'lucide-svelte/icons/align-start-vertical';
import AlignCenterVertical from 'lucide-svelte/icons/align-center-vertical';
import AlignEndVertical from 'lucide-svelte/icons/align-end-vertical';
import AlignStartHorizontal from 'lucide-svelte/icons/align-start-horizontal';
import AlignCenterHorizontal from 'lucide-svelte/icons/align-center-horizontal';
import AlignEndHorizontal from 'lucide-svelte/icons/align-end-horizontal';
import AlignHorizontalDistributeCenter from 'lucide-svelte/icons/align-horizontal-distribute-center';
import AlignVerticalDistributeCenter from 'lucide-svelte/icons/align-vertical-distribute-center';
  import type { HallElement, ElementType } from '#lib/types/index.ts';

  type AlignOp = 'left' | 'centerX' | 'right' | 'top' | 'middle' | 'bottom' | 'distX' | 'distY';

  let {
    hallWidth,
    hallHeight,
    selectedId = null,
    isTableSelected = false,
    selectedItem = null,
    seatedPax = 0,
    snap = true,
    canUndo = false,
    canRedo = false,
    dirty = false,
    saving = false,
    onUndo,
    onRedo,
    onSave,
    onCancel,
    onDelete,
    selectedCount = 1,
    elementCount = 0,
    onAlign,
    onAddElement,
    onUpdateSelected,
    onWidthChange,
    onHeightChange,
    onSnapToggle,
    onReorder,
  }: {
    hallWidth: number;
    hallHeight: number;
    selectedId?: string | null;
    isTableSelected?: boolean;
    selectedItem?: any;
    seatedPax?: number;
    snap?: boolean;
    canUndo?: boolean;
    canRedo?: boolean;
    dirty?: boolean;
    saving?: boolean;
    onUndo?: () => void;
    onRedo?: () => void;
    onSave: () => void;
    onCancel: () => void;
    onDelete: (id: string) => void;
    selectedCount?: number;
    elementCount?: number;
    onAlign?: (op: AlignOp) => void;
    onAddElement: (el: HallElement) => void;
    onUpdateSelected: (props: Record<string, any>, commit?: boolean) => void;
    onWidthChange: (w: number) => void;
    onHeightChange: (h: number) => void;
    onSnapToggle?: () => void;
    onReorder?: (dir: 'front' | 'back') => void;
  } = $props();

  const defaults: Record<ElementType, { w: number; h: number; name: string }> = {
    stage: { w: 55, h: 6, name: 'Stage' },
    dj_counter: { w: 12, h: 5, name: 'DJ' },
    entrance: { w: 14, h: 4, name: 'Entrance' },
    tv: { w: 5, h: 3, name: 'TV' },
    walkway: { w: 2, h: 50, name: '' },
    box: { w: 25, h: 30, name: '' },
  };

  function addElement(type: ElementType) {
    const d = defaults[type];
    onAddElement({
      id: `new-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
      type,
      x: 50,
      y: 50,
      degree: 0,
      width: d.w,
      height: d.h,
      name: d.name,
      color: '',
      textColor: '',
      strokeColor: '',
      opacity: 1,
      zIndex: 10,
    });
  }

</script>

<div class="flex flex-wrap items-center gap-2 px-3 py-2 bg-white border-b border-gray-200 text-xs">
  <span class="font-semibold text-gray-500 mr-1">Add:</span>
  {#each (['stage', 'dj_counter', 'entrance', 'tv', 'walkway', 'box'] as ElementType[]) as type}
    <button
      onclick={() => addElement(type)}
      disabled={saving}
      class="px-2 py-1 min-h-11 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 font-medium transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
    >
      {type === 'dj_counter' ? 'DJ' : type.charAt(0).toUpperCase() + type.slice(1)}
    </button>
  {/each}

  <div class="flex items-center gap-1">
    <button
      onclick={() => onUndo?.()}
      disabled={!canUndo || saving}
      class="px-2 py-1 min-h-11 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 font-medium transition-colors flex items-center gap-1 disabled:opacity-40 disabled:cursor-not-allowed"
      title="Undo (Ctrl+Z)"
      aria-label="Undo"
    >
      <Undo2 class="w-3 h-3" />
    </button>
    <button
      onclick={() => onRedo?.()}
      disabled={!canRedo || saving}
      class="px-2 py-1 min-h-11 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 font-medium transition-colors flex items-center gap-1 disabled:opacity-40 disabled:cursor-not-allowed"
      title="Redo (Ctrl+Shift+Z)"
      aria-label="Redo"
    >
      <Redo2 class="w-3 h-3" />
    </button>
  </div>

  {#if elementCount > 0}
    <button
      onclick={() => onDelete(selectedId!)}
      disabled={saving}
      class="px-2 py-1 min-h-11 border border-red-200 text-red rounded-lg hover:bg-red-50 font-medium transition-colors flex items-center gap-1 disabled:opacity-40 disabled:cursor-not-allowed"
    >
      <Trash2 class="w-3 h-3" /> Delete{elementCount > 1 ? ` (${elementCount})` : ''}
    </button>
  {/if}

  {#if selectedId && !isTableSelected}
    <div class="flex items-center gap-1">
      <button
        onclick={() => onReorder?.('front')}
        disabled={saving}
        class="px-2 py-1 min-h-11 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 font-medium transition-colors flex items-center gap-1 disabled:opacity-40 disabled:cursor-not-allowed"
        title="Bring to front"
      >
        <ChevronsUp class="w-3 h-3" /> Front
      </button>
      <button
        onclick={() => onReorder?.('back')}
        disabled={saving}
        class="px-2 py-1 min-h-11 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 font-medium transition-colors flex items-center gap-1 disabled:opacity-40 disabled:cursor-not-allowed"
        title="Send to back"
      >
        <ChevronsDown class="w-3 h-3" /> Back
      </button>
    </div>
  {/if}

  {#if selectedCount > 1}
    <div class="flex items-center gap-0.5" role="group" aria-label="Align and distribute">
      <span class="text-gray-500 mr-1">{selectedCount} selected</span>
      <button disabled={saving} onclick={() => onAlign?.('left')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align left" aria-label="Align left">
        <AlignStartVertical class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('centerX')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align centres horizontally" aria-label="Align centres horizontally">
        <AlignCenterVertical class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('right')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align right" aria-label="Align right">
        <AlignEndVertical class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('top')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align top" aria-label="Align top">
        <AlignStartHorizontal class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('middle')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align centres vertically" aria-label="Align centres vertically">
        <AlignCenterHorizontal class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('bottom')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Align bottom" aria-label="Align bottom">
        <AlignEndHorizontal class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('distX')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Distribute horizontally" aria-label="Distribute horizontally">
        <AlignHorizontalDistributeCenter class="w-3.5 h-3.5" />
      </button>
      <button disabled={saving} onclick={() => onAlign?.('distY')} class="p-1 border border-gray-200 rounded-lg hover:bg-gray-50 text-gray-700 transition-colors disabled:opacity-40 disabled:cursor-not-allowed" title="Distribute vertically" aria-label="Distribute vertically">
        <AlignVerticalDistributeCenter class="w-3.5 h-3.5" />
      </button>
    </div>
  {/if}

  <button
    onclick={() => onSnapToggle?.()}
    class="px-2 py-1 min-h-11 border rounded-lg font-medium transition-colors flex items-center gap-1 {snap ? 'border-gold bg-gold/10 text-gray-800' : 'border-gray-200 text-gray-500 hover:bg-gray-50'}"
    title="Snap to grid"
    aria-pressed={snap}
  >
    <Magnet class="w-3 h-3" /> Snap
  </button>

  <!-- Hall size -->
  <div class="flex items-center gap-1 ml-auto">
    <label for="hall-w" class="text-gray-500">W</label>
    <input
      id="hall-w"
      type="number"
      value={hallWidth}
      onchange={(e) => {
        const v = clampHallSize(Number(e.currentTarget.value));
        e.currentTarget.value = String(v);
        onWidthChange(v);
      }}
      disabled={saving}
      class="w-16 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
      min={HALL_MIN}
      max={HALL_MAX}
    />
    <label for="hall-h" class="text-gray-500 ml-1">H</label>
    <input
      id="hall-h"
      type="number"
      value={hallHeight}
      onchange={(e) => {
        const v = clampHallSize(Number(e.currentTarget.value));
        e.currentTarget.value = String(v);
        onHeightChange(v);
      }}
      disabled={saving}
      class="w-16 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
      min={HALL_MIN}
      max={HALL_MAX}
    />
  </div>

  {#if dirty}
    <span class="px-2 py-1 rounded-lg bg-amber-50 text-amber-700 border border-amber-200 font-medium" role="status">
      Unsaved changes
    </span>
  {/if}

  <button
    onclick={onSave}
    disabled={saving || !dirty}
    class="px-3 py-1.5 bg-red text-white rounded-lg font-semibold hover:bg-red-light transition-colors disabled:opacity-50 flex items-center gap-1"
  >
    <Save class="w-3 h-3" /> {saving ? 'Saving...' : 'Save'}
  </button>
  <button
    onclick={onCancel}
    class="px-3 py-1.5 border border-gray-200 rounded-lg font-medium text-gray-700 hover:bg-gray-50 transition-colors flex items-center gap-1"
  >
    <X class="w-3 h-3" /> Cancel
  </button>
</div>

<!-- Selected item property editor -->
{#if selectedItem && selectedCount < 2}
  <div class="flex flex-wrap items-center gap-3 px-3 py-2 bg-gray-50 border-b border-gray-200 text-xs">
    <span class="font-semibold text-gray-500">
      {selectedItem.kind === 'table' ? `Table: ${selectedItem.name}` : `${selectedItem.type}`}
    </span>

    <!-- Degree (both tables and elements) -->
    <div class="flex items-center gap-1">
      <RotateCw class="w-3 h-3 text-gray-500" />
      <label for="sel-degree" class="text-gray-500">°</label>
      <input disabled={saving}
        id="sel-degree"
        type="number"
        value={selectedItem.degree ?? 0}
        onchange={(e) => {
          // Backend rejects degree > MaxLayoutDegree, which fails the whole save.
          const raw = Number(e.currentTarget.value);
          if (!Number.isFinite(raw)) return;
          const degree = ((raw % 360) + 360) % 360;
          e.currentTarget.value = String(degree);
          onUpdateSelected({ degree });
        }}
        class="w-14 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
        min="0"
        max="360"
        step="15"
      />
    </div>

    <!-- Width + Height (elements only) -->
    {#if selectedItem.kind === 'element'}
      <div class="flex items-center gap-1">
        <Maximize2 class="w-3 h-3 text-gray-500" />
        <label for="sel-w" class="text-gray-500">W</label>
        <input disabled={saving}
          id="sel-w"
          type="number"
          value={selectedItem.width ?? 10}
          onchange={(e) => {
            const input = e.currentTarget;
            const v = clampElementSize(Number(input.value));
            input.value = String(v);
            onUpdateSelected({ width: v });
          }}
          class="w-14 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
          min={ELEMENT_MIN}
          max={ELEMENT_MAX}
        />
        <label for="sel-h" class="text-gray-500 ml-1">H</label>
        <input disabled={saving}
          id="sel-h"
          type="number"
          value={selectedItem.height ?? 10}
          onchange={(e) => {
            const input = e.currentTarget;
            const v = clampElementSize(Number(input.value));
            input.value = String(v);
            onUpdateSelected({ height: v });
          }}
          class="w-14 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
          min={ELEMENT_MIN}
          max={ELEMENT_MAX}
        />
      </div>
      <!-- Label -->
      <div class="flex items-center gap-1">
        <label for="sel-name" class="text-gray-500">Name</label>
        <input disabled={saving}
          id="sel-name"
          type="text"
          value={selectedItem.name ?? ''}
          maxlength={LIMITS.name}
          oninput={(e) => onUpdateSelected({ name: e.currentTarget.value }, false)}
          onchange={(e) => onUpdateSelected({ name: e.currentTarget.value })}
          class="w-24 px-1.5 py-1 border border-gray-200 rounded-lg"
        />
      </div>
      <!-- Fill Color -->
      <div class="flex items-center gap-1">
        <label for="sel-color" class="text-gray-500">Fill</label>
        <input disabled={saving}
          id="sel-color"
          type="color"
          value={selectedItem.color || '#6B7280'}
          oninput={(e) => onUpdateSelected({ color: e.currentTarget.value }, false)}
          onchange={(e) => onUpdateSelected({ color: e.currentTarget.value })}
          class="w-7 h-7 border border-gray-200 rounded cursor-pointer"
        />
      </div>
      <!-- Stroke Color -->
      <div class="flex items-center gap-1">
        <label for="sel-stroke" class="text-gray-500">Outline</label>
        <input disabled={saving}
          id="sel-stroke"
          type="color"
          value={selectedItem.strokeColor || '#9CA3AF'}
          oninput={(e) => onUpdateSelected({ strokeColor: e.currentTarget.value }, false)}
          onchange={(e) => onUpdateSelected({ strokeColor: e.currentTarget.value })}
          class="w-7 h-7 border border-gray-200 rounded cursor-pointer"
        />
      </div>
      <!-- Text Color -->
      <div class="flex items-center gap-1">
        <label for="sel-text-color" class="text-gray-500">Text</label>
        <input disabled={saving}
          id="sel-text-color"
          type="color"
          value={selectedItem.textColor || '#374151'}
          oninput={(e) => onUpdateSelected({ textColor: e.currentTarget.value }, false)}
          onchange={(e) => onUpdateSelected({ textColor: e.currentTarget.value })}
          class="w-7 h-7 border border-gray-200 rounded cursor-pointer"
        />
      </div>
      <!-- Opacity -->
      <div class="flex items-center gap-1">
        <label for="sel-opacity" class="text-gray-500">α</label>
        <input disabled={saving}
          id="sel-opacity"
          type="range"
          min="0"
          max="1"
          step="0.05"
          value={selectedItem.opacity ?? 1}
          oninput={(e) => onUpdateSelected({ opacity: Number(e.currentTarget.value) }, false)}
          onchange={(e) => onUpdateSelected({ opacity: Number(e.currentTarget.value) })}
          class="w-16"
        />
        <span class="text-gray-500 w-8 text-right">{Math.round((selectedItem.opacity ?? 1) * 100)}%</span>
      </div>
    {/if}

    <!-- Table-specific: capacity, VIP -->
    {#if selectedItem.kind === 'table'}
      <div class="flex items-center gap-1">
        <label for="sel-cap" class="text-gray-500">Seats</label>
        <input disabled={saving}
          id="sel-cap"
          type="number"
          value={selectedItem.capacity ?? 10}
          onchange={(e) => {
            const input = e.currentTarget;
            const v = clampTableCapacity(Number(input.value), Math.max(1, seatedPax));
            input.value = String(v);
            onUpdateSelected({ capacity: v });
          }}
          class="w-14 px-1.5 py-1 border border-gray-200 rounded-lg text-center"
          min={Math.max(1, seatedPax)}
          max={LIMITS.tableCapacity}
        />
      </div>
      <div class="flex items-center gap-1">
        <label for="sel-vip" class="text-gray-500">VIP</label>
        <input disabled={saving}
          id="sel-vip"
          type="checkbox"
          checked={selectedItem.isVip ?? false}
          onchange={(e) => onUpdateSelected({ isVip: e.currentTarget.checked })}
          class="rounded"
        />
      </div>
    {/if}
  </div>
{/if}
