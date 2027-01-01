<script lang="ts">
  import { onMount, onDestroy, tick, untrack } from 'svelte';
  import { afterNavigate, beforeNavigate, goto } from '$app/navigation';
  import BanquetTableComponent from './BanquetTable.svelte';
  import HallElementNode from './HallElementNode.svelte';
  import EditToolbar from './EditToolbar.svelte';
  import ConfirmDialog from '#lib/components/ui/ConfirmDialog.svelte';
  import type { BanquetTable as BanquetTableType, HallElement, Guest } from '#lib/types/index.ts';
  import { reorderElements, clampElementSize, changedTables, rebaseTables, rebaseElements, recordSentElements, shouldBlockHallNavigation } from '#lib/utils/layout.ts';
  import type { SentElements } from '#lib/utils/layout.ts';
  import { getLayout } from '#lib/api/layout.ts';
  import { weddingId } from '#lib/stores/weddingId.ts';
  import { get } from 'svelte/store';
  import { capacityFloor } from '#lib/utils/seat.ts';
  import { LIMITS } from '#lib/utils/limits.ts';
  import { addToast } from '#lib/stores/index.ts';
  import ZoomIn from 'lucide-svelte/icons/zoom-in';
import ZoomOut from 'lucide-svelte/icons/zoom-out';
import RotateCcw from 'lucide-svelte/icons/rotate-ccw';

  let {
    mode = 'view',
    tables = [],
    elements = [],
    hallWidth = 860,
    hallHeight = 1000,
    tableGuests: tableGuestsRaw = {},
    selectedTableId = null,
    highlightedTableId = null,
    dark = false,
    legendPosition = 'bottom-left',
    onTableClick,
    onSeatClick,
    onSaveLayout,
    onCancelEdit,
  }: {
    mode?: 'view' | 'edit';
    tables?: BanquetTableType[];
    elements?: HallElement[];
    hallWidth?: number;
    hallHeight?: number;
    tableGuests?: Record<string, Guest[]>;
    selectedTableId?: string | null;
    highlightedTableId?: string | null;
    dark?: boolean;
    legendPosition?: 'bottom-left' | 'top-left';
    onTableClick?: (id: string) => void;
    onSeatClick?: (tableId: string, seatNum: number, guest: Guest | null) => void;
    onSaveLayout?: (tables: BanquetTableType[], elements: HallElement[], hallWidth: number, hallHeight: number, knownElementIds: string[] | undefined) => Promise<void>;
    onCancelEdit?: () => void;
  } = $props();

  let zoom = $state(1);
  let panX = $state(0);
  let panY = $state(0);
  // Finger-sized transformer handles on touch screens.
  let coarsePointer = $state(false);

  type LayoutSnapshot = {
    tables: BanquetTableType[];
    elements: HallElement[];
    hallWidth: number;
    hallHeight: number;
  };
  const HISTORY_LIMIT = 50;
  let history = $state<LayoutSnapshot[]>([]);
  let historyIndex = $state(-1);
  let baseline = $state<LayoutSnapshot | null>(null);
  // Every new-* element body a save sent in this edit session: a later save may be a retry
  // whose earlier attempt committed, so its new-* elements can adopt the matching remote rows.
  let sentElements = $state<SentElements | null>(null);
  let dragStart = $state<{ id: string; x: number; y: number } | null>(null);
  let dragCancelled = $state(false);
  let groupStart = $state<Record<string, { x: number; y: number }> | null>(null);
  let panStart = $state<{ x: number; y: number } | null>(null);

  let containerEl = $state<HTMLElement | null>(null);
  let containerW = $state(800);
  let containerH = $state(600);

  // ponytail: 3 separate svelte-konva imports; consolidate via props if load time matters
  let KonvaStage: any = $state(null);
  let KLayer: any = $state(null);
  let KTransformer: any = $state(null);
  let KRect: any = $state(null);
  let KGroup: any = $state(null);
  let KLine: any = $state(null);
  let konvaLoaded = $state(false);
  let stageRef = $state<any>(null);

  // Edit state
  let editTables = $state<BanquetTableType[]>([]);
  let editElements = $state<HallElement[]>([]);
  let editHallWidth = $state(0);
  let editHallHeight = $state(0);
  let selectedIds = $state<string[]>([]);
  // Property panel and transformer follow the most recently clicked item.
  const selectedId = $derived(selectedIds[selectedIds.length - 1] ?? null);
  let snapEnabled = $state(true);
  let transformerEl = $state<any>(null);
  let nodeRefs = $state<Record<string, any>>({});
  // True while a save is in flight: the parent may leave edit mode as it lands,
  // so every edit mutation is refused until it returns.
  let saving = $state(false);

  function getTransformerNode() {
    return transformerEl?.node ?? transformerEl?.getNode?.() ?? transformerEl;
  }

  function refreshTransformer() {
    const transformer = getTransformerNode();
    if (!transformer?.nodes) return;
    transformer.forceUpdate?.();
    transformer.getLayer()?.batchDraw();
  }

  async function refreshTransformerAfterUpdate() {
    await tick();
    refreshTransformer();
  }

  const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value));

  function currentSnapshot(): LayoutSnapshot {
    return {
      tables: clone(editTables),
      elements: clone(editElements),
      hallWidth: editHallWidth,
      hallHeight: editHallHeight,
    };
  }

  // Takes explicit values: reading edit state here would make the mode effect
  // depend on it and reset the layout on every edit.
  function resetHistory(snapshot: LayoutSnapshot) {
    history = [snapshot];
    historyIndex = 0;
    baseline = snapshot;
    sentElements = null;
  }

  function commit() {
    if (historyIndex >= 0 && JSON.stringify(currentSnapshot()) === JSON.stringify(history[historyIndex])) return;
    history = [...history.slice(0, historyIndex + 1), currentSnapshot()].slice(-HISTORY_LIMIT);
    historyIndex = history.length - 1;
  }

  function restore(snapshot: LayoutSnapshot) {
    editTables = clone(snapshot.tables);
    editElements = clone(snapshot.elements);
    editHallWidth = snapshot.hallWidth;
    editHallHeight = snapshot.hallHeight;
    const keep = selectedIds.filter((id) => editTables.some((t) => t.id === id) || editElements.some((el) => el.id === id));
    if (keep.length !== selectedIds.length) selectedIds = keep;
    void refreshTransformerAfterUpdate();
  }

  function undo() {
    if (saving) return;
    // A live oninput edit was never committed: land it before history moves.
    commit();
    if (historyIndex <= 0) return;
    historyIndex--;
    restore(history[historyIndex]);
  }

  function redo() {
    if (saving) return;
    commit();
    if (historyIndex >= history.length - 1) return;
    historyIndex++;
    restore(history[historyIndex]);
  }

  // Uncommitted live oninput edits are undoable: undo() commits them first.
  const canUndo = $derived.by(() =>
    historyIndex > 0 ||
    (historyIndex >= 0 && JSON.stringify(currentSnapshot()) !== JSON.stringify(history[historyIndex]))
  );
  // Redo only when nothing uncommitted: redo() commits first and would clear it.
  const canRedo = $derived.by(() =>
    historyIndex < history.length - 1 &&
    JSON.stringify(currentSnapshot()) === JSON.stringify(history[historyIndex])
  );
  const dirty = $derived.by(() => {
    if (mode !== 'edit' || !baseline) return false;
    return JSON.stringify(currentSnapshot()) !== JSON.stringify(baseline);
  });
  // Leaving edit mode or the page with unsaved edits asks first.
  let discardOpen = $state(false);
  let pendingAction: (() => void) | null = null;
  let skipGuard = false;

  function guard(proceed: () => void) {
    if (!dirty) { proceed(); return; }
    pendingAction = proceed;
    discardOpen = true;
  }

  beforeNavigate((nav) => {
    const href = nav.to?.url.href;
    if (!shouldBlockHallNavigation(nav, dirty, skipGuard) || !href) return;
    nav.cancel();
    pendingAction = () => {
      skipGuard = true;
      if (new URL(href).origin !== window.location.origin) {
        window.location.href = href;
      } else {
        void goto(href);
      }
    };
    discardOpen = true;
  });

  // A same-route goto (e.g. closing edit mode) keeps this component mounted, so
  // the skip flag must be cleared or every later navigation skips the guard.
  afterNavigate(() => {
    skipGuard = false;
  });

  // Snapshot only on the transition into edit mode. A background reload changes
  // tables/elements while editing, and re-copying them would wipe the canvas and
  // the undo history.
  let snapshotFor: 'view' | 'edit' = 'view';
  $effect(() => {
    const next = mode;
    if (next === snapshotFor) return;
    snapshotFor = next;
    selectedIds = [];
    if (next === 'edit') {
      untrack(() => {
        editTables = JSON.parse(JSON.stringify(tables));
        editElements = JSON.parse(JSON.stringify(elements));
        editHallWidth = hallWidth;
        editHallHeight = hallHeight;
        resetHistory(clone({ tables, elements, hallWidth, hallHeight }));
      });
    } else {
      history = [];
      historyIndex = -1;
      baseline = null;
      sentElements = null;
    }
  });

  // Attach transformer to selected node
  $effect(() => {
    const _ = selectedId;
    if (transformerEl) {
      const konvaTransformer = getTransformerNode();
      if (konvaTransformer?.nodes) {
        if (selectedId) {
          const node = nodeRefs[selectedId];
          konvaTransformer.nodes(node ? [node] : []);
        } else {
          konvaTransformer.nodes([]);
        }
        konvaTransformer.getLayer()?.batchDraw();
      }
    }
  });

  // Expose nodeRef setter for child components
  function setNodeRef(id: string, node: any) {
    if (node) nodeRefs[id] = node;
  }

  const displayTables = $derived(mode === 'edit' ? editTables : tables);
  const displayElements = $derived(mode === 'edit' ? editElements : elements);
  const displayHallWidth = $derived(mode === 'edit' ? editHallWidth : hallWidth);
  const displayHallHeight = $derived(mode === 'edit' ? editHallHeight : hallHeight);
  // View mode: the selection belongs to the page and comes back as this prop.
  const selectedTable = $derived(
    mode === 'edit' || !selectedTableId ? null : displayTables.find((t) => t.id === selectedTableId) ?? null
  );

  let viewScale = $derived(Math.min(containerW / displayHallWidth, containerH / displayHallHeight));
  const isTableSelected = $derived(mode === 'edit' && selectedId !== null && editTables.some((t) => t.id === selectedId));

  const selectedItem = $derived.by(() => {
    if (!selectedId) return null;
    const t = editTables.find((t) => t.id === selectedId);
    if (t) return { kind: 'table' as const, ...t };
    const el = editElements.find((e) => e.id === selectedId);
    if (el) return { kind: 'element' as const, ...el };
    return null;
  });

  // Capacity floor mirrors the server rule: the highest occupied seat end
  // (MAX(seat_num + pax - 1)) or the table headcount, whichever is larger.
  const selectedSeatedPax = $derived(
    selectedId && isTableSelected ? capacityFloor(tableGuestsRaw[String(selectedId)] ?? []) : 0
  );

  // Reload/close: beforeNavigate only sees in-app navigation.
  onMount(() => {
    const warn = (e: BeforeUnloadEvent) => { if (dirty) e.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    coarsePointer = window.matchMedia('(pointer: coarse)').matches;
    return () => window.removeEventListener('beforeunload', warn);
  });

  onMount(() => {
    let ro: ResizeObserver | null = null;
    const canvasListeners: Array<[string, EventListener, any]> = [];
    let rafId = 0;
    let destroyed = false;

    if (containerEl) {
      ro = new ResizeObserver((entries) => {
        for (const entry of entries) {
          containerW = entry.contentRect.width;
          containerH = entry.contentRect.height;
        }
      });
      ro.observe(containerEl);
    }

    (async () => {
      const mod = await import('svelte-konva');
      if (destroyed) return;
      // A finger wobbles a few pixels during a tap: land it as a tap, not a 3px drag.
      if ('ontouchstart' in window) (await import('konva')).default.dragDistance = 12;
      KonvaStage = mod.Stage;
      KLayer = mod.Layer;
      KTransformer = mod.Transformer;
      KRect = mod.Rect;
      KGroup = mod.Group;
      KLine = mod.Line;
      konvaLoaded = true;

      const attachHandlers = () => {
        if (destroyed) return;
        const canvas = containerEl?.querySelector('canvas');
        if (!canvas) { rafId = requestAnimationFrame(attachHandlers); return; }

        // ponytail: store listeners for cleanup on destroy
        const onWheel = (e: Event) => {
          e.preventDefault();
          const we = e as WheelEvent;
          const rect = canvas.getBoundingClientRect();
          const delta = we.deltaY > 0 ? -0.08 : 0.08;
          zoomAt(zoom + delta, we.clientX - rect.left, we.clientY - rect.top);
        };
        canvas.addEventListener('wheel', onWheel, { passive: false });
        canvasListeners.push(['wheel', onWheel as EventListener, { passive: false }]);

        // Konva's own drag already covers single-finger pan and moving a
        // table/element, so touch only adds pinch zoom here.
        if ('ontouchstart' in window) {
          let pinchStartDist = 0;
          let pinchStartZoom = 1;

          const onTouchStart = (e: TouchEvent) => {
              if (e.touches.length !== 2) return;
              // Second finger: a pinch, not a move of whatever the first one grabbed.
              cancelDrag();
              const stage = stageRef?.node ?? stageRef;
              stage?.stopDrag?.();
              stage?.position({ x: panX, y: panY });
              const dx = e.touches[0].clientX - e.touches[1].clientX;
              const dy = e.touches[0].clientY - e.touches[1].clientY;
              pinchStartDist = Math.hypot(dx, dy);
              pinchStartZoom = zoom;
          };

          const onTouchMove = (e: TouchEvent) => {
              if (e.touches.length !== 2 || pinchStartDist === 0) return;
              e.preventDefault();
              const [a, b] = [e.touches[0], e.touches[1]];
              const rect = canvas.getBoundingClientRect();
              const dist = Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY);

              zoomAt(pinchStartZoom * (dist / pinchStartDist), (a.clientX + b.clientX) / 2 - rect.left, (a.clientY + b.clientY) / 2 - rect.top);
          };
          const onTouchEnd = (e: TouchEvent) => {
              if (e.touches.length < 2) pinchStartDist = 0;
          };
          canvas.addEventListener('touchstart', onTouchStart, { passive: true });
          canvas.addEventListener('touchmove', onTouchMove, { passive: false });
          canvas.addEventListener('touchend', onTouchEnd, { passive: true });
          canvas.addEventListener('touchcancel', onTouchEnd, { passive: true });
          canvasListeners.push(
            ['touchstart', onTouchStart as EventListener, { passive: true }],
            ['touchmove', onTouchMove as EventListener, { passive: false }],
            ['touchend', onTouchEnd as EventListener, { passive: true }],
            ['touchcancel', onTouchEnd as EventListener, { passive: true }]
          );
        }
      };
      rafId = requestAnimationFrame(attachHandlers);
    })();

      return () => {
      destroyed = true;
      cancelAnimationFrame(rafId);
      ro?.disconnect();
      // Clean up canvas event listeners
      const canvas = containerEl?.querySelector('canvas');
      if (canvas) {
        for (const [event, handler, opts] of canvasListeners) {
          canvas.removeEventListener(event, handler, opts);
        }
      }
    };
  });

  function handleStageClick(e: any) {
    if (mode !== 'edit') return;
    // A pan ends in a click too; only a real click on empty hall clears the selection.
    const moved = panStart && (Math.abs(panX - panStart.x) > 0.5 || Math.abs(panY - panStart.y) > 0.5);
    panStart = null;
    if (!moved && e.target === e.target.getStage()) selectedIds = [];
  }

  function resetView() {
    zoom = 1;
    panX = 0;
    panY = 0;
  }

  // Zooms about a point in stage coordinates, so whatever sits under it stays put.
  function zoomAt(next: number, mx: number, my: number) {
    const z = Math.max(0.3, Math.min(3, next));
    if (z === zoom) return;
    const ratio = z / zoom;
    panX = mx - offsetX - (mx - panX - offsetX) * ratio;
    panY = my - offsetY - (my - panY - offsetY) * ratio;
    zoom = z;
  }

  // Grid snap: snap to nearest 2.5% increment (toggleable)
  const GRID_STEP = 2.5;
  function snapGrid(v: number): number {
    if (!snapEnabled) return v;
    return Math.round(v / GRID_STEP) * GRID_STEP;
  }

  function handleDragStart(id: string, e: any) {
    if (saving) return;
    dragStart = { id, x: e.target.x(), y: e.target.y() };
    dragCancelled = false;
    // Whichever node you drag becomes the selection, so the transformer tracks it.
    if (!selectedIds.includes(id)) selectedIds = [id];
    // Dragging any member of a multi-selection moves the whole group.
    groupStart = selectedIds.length > 1 && selectedIds.includes(id)
      ? Object.fromEntries(selectedIds.map((sid) => [
        sid,
        { x: nodeRefs[sid]?.x() ?? 0, y: nodeRefs[sid]?.y() ?? 0 }
      ]))
      : null;
  }

  function handleDragMove(e: any) {
    // Re-position the transformer for the node under the finger, including the
    // first move after a drag started on a node that was not selected yet.
    refreshTransformer();
    if (!dragStart || !groupStart) return;
    const dx = e.target.x() - dragStart.x;
    const dy = e.target.y() - dragStart.y;
    for (const [sid, start] of Object.entries(groupStart)) {
      if (sid === dragStart.id) continue;
      const node = nodeRefs[sid];
      if (!node) continue;
      node.x(start.x + dx);
      node.y(start.y + dy);
    }
    e.target.getLayer()?.batchDraw();
  }

  // Click select: shift toggles membership, a click inside an existing
  // multi-selection keeps it so the group can be dragged.
  function selectItem(id: string, e?: any) {
    commit();
    if (e?.evt?.shiftKey) {
      selectedIds = selectedIds.includes(id)
        ? selectedIds.filter((x) => x !== id)
        : [...selectedIds, id];

      return;
    }
    if (selectedIds.includes(id) && selectedIds.length > 1) {
      selectedIds = [...selectedIds.filter((x) => x !== id), id];
      return;
    }
    selectedIds = [id];
  }

  // Table footprint in hall pixels: BanquetTable's circle plus its seat orbit.
  const TABLE_FOOTPRINT_PX = 116;
  type AlignOp = 'left' | 'centerX' | 'right' | 'top' | 'middle' | 'bottom' | 'distX' | 'distY';

  function alignSelection(op: AlignOp) {
    if (saving || selectedIds.length < 2) return;

    const items = selectedIds.flatMap((id) => {
      const t = editTables.find((x) => x.id === id);

      if (t) return [
        {
          id,
          wPx: TABLE_FOOTPRINT_PX,
          hPx: TABLE_FOOTPRINT_PX,
          xPx: t.x / 100 * displayHallWidth,
          yPx: t.y / 100 * displayHallHeight
        }
      ];

      const el = editElements.find((x) => x.id === id);

      return el
        ? [
          {
            id,
            wPx: el.width / 100 * displayHallWidth,
            hPx: el.height / 100 * displayHallHeight,
            xPx: el.x / 100 * displayHallWidth,
            yPx: el.y / 100 * displayHallHeight
          }
        ]
        : [];
    });
    if (items.length < 2) return;
    const setPos = (id: string, xPx: number, yPx: number) => {
      const x = Math.max(0, Math.min(100, xPx / displayHallWidth * 100));
      const y = Math.max(0, Math.min(100, yPx / displayHallHeight * 100));
      const tidx = editTables.findIndex((t) => t.id === id);

      if (tidx >= 0) {
        editTables[tidx] = { ...editTables[tidx], x, y };

        return;
      }

      const eidx = editElements.findIndex((el) => el.id === id);

      if (eidx >= 0) editElements[eidx] = { ...editElements[eidx], x, y };
    };
    const left = Math.min(...items.map((i) => i.xPx - i.wPx / 2));
    const right = Math.max(...items.map((i) => i.xPx + i.wPx / 2));
    const top = Math.min(...items.map((i) => i.yPx - i.hPx / 2));
    const bottom = Math.max(...items.map((i) => i.yPx + i.hPx / 2));
    const spread = (axis: 'x' | 'y') => {
      const key = axis === 'x' ? 'xPx' : 'yPx';
      const sorted = [...items].sort((a, b) => a[key] - b[key]);
      const first = sorted[0][key];
      const last = sorted[sorted.length - 1][key];
      sorted.forEach((it, i) => {
        const next = first + (last - first) * i / (sorted.length - 1);
        setPos(it.id, axis === 'x' ? next : it.xPx, axis === 'y' ? next : it.yPx);
      });
    };
    switch (op) {
      case 'left':
        items.forEach((i) => setPos(i.id, left + i.wPx / 2, i.yPx));
        break;

      case 'right':
        items.forEach((i) => setPos(i.id, right - i.wPx / 2, i.yPx));
        break;

      case 'centerX':
        items.forEach((i) => setPos(i.id, (left + right) / 2, i.yPx));
        break;

      case 'top':
        items.forEach((i) => setPos(i.id, i.xPx, top + i.hPx / 2));
        break;

      case 'bottom':
        items.forEach((i) => setPos(i.id, i.xPx, bottom - i.hPx / 2));
        break;

      case 'middle':
        items.forEach((i) => setPos(i.id, i.xPx, (top + bottom) / 2));
        break;

      case 'distX':
        spread('x');
        break;

      case 'distY':
        spread('y');
        break;
    }
    commit();
    void refreshTransformerAfterUpdate();
  }

  function cancelDrag() {
    if (!dragStart) return;
    // stopDrag fires dragend synchronously, which clears dragStart.
    const start = dragStart;
    const group = groupStart;
    dragCancelled = true;
    const node = nodeRefs[start.id];
    node?.stopDrag?.();
    if (group) {
      for (const [sid, pos] of Object.entries(group)) {
        const peer = nodeRefs[sid];
        if (!peer) continue;
        peer.x(pos.x);
        peer.y(pos.y);
      }
    }
    if (node) {
      node.x(start.x);
      node.y(start.y);
      node.getLayer()?.batchDraw();
    }
    dragStart = null;
    groupStart = null;
  }

  function handleDragEnd(id: string, e: any) {
    if (saving) return;
    if (dragCancelled) {
      dragCancelled = false;
      dragStart = null;
      groupStart = null;
      void refreshTransformerAfterUpdate();
      return;
    }
    dragStart = null;
    const group = groupStart;
    groupStart = null;
    const rawX = e.target.x() / displayHallWidth * 100;
    const rawY = e.target.y() / displayHallHeight * 100;
    const x = Math.max(0, Math.min(100, snapGrid(rawX)));
    const y = Math.max(0, Math.min(100, snapGrid(rawY)));
    // Move node to snapped position
    e.target.x(x / 100 * displayHallWidth);
    e.target.y(y / 100 * displayHallHeight);
    const moves: Array<[string, number, number]> = [[id, x, y]];
    if (group) {
      // Every follower takes the same snap correction, so spacing survives the drag.
      const dxPct = x - rawX;
      const dyPct = y - rawY;
      for (const sid of Object.keys(group)) {
        if (sid === id) continue;
        const node = nodeRefs[sid];
        if (!node) continue;
        const nx = Math.max(0, Math.min(100, node.x() / displayHallWidth * 100 + dxPct));
        const ny = Math.max(0, Math.min(100, node.y() / displayHallHeight * 100 + dyPct));
        node.x(nx / 100 * displayHallWidth);
        node.y(ny / 100 * displayHallHeight);
        moves.push([sid, nx, ny]);
      }
      e.target.getLayer()?.batchDraw();
    }
    let changed = false;
    for (const [sid, mx, my] of moves) {
      const idx = editTables.findIndex((t) => t.id === sid);

      if (idx >= 0) {
        editTables[idx] = { ...editTables[idx], x: mx, y: my };
        changed = true;

        continue;
      }

      const eidx = editElements.findIndex((el) => el.id === sid);

      if (eidx >= 0) {
        editElements[eidx] = { ...editElements[eidx], x: mx, y: my };
        changed = true;
      }
    }

    if (changed) commit();
    // Snapping moves the node after release; the transformer has to land with it.
    void refreshTransformerAfterUpdate();
  }

  function handleTransformEnd(id: string, e: any) {
    if (saving) return;
    const node = e.target;
    const rotation = node.rotation();
    const idx = editTables.findIndex((t) => t.id === id);
    if (idx >= 0) {
      editTables[idx] = { ...editTables[idx], degree: rotation };
      commit();
      return;
    }
    const eidx = editElements.findIndex((el) => el.id === id);
    if (eidx >= 0) {
      const el = editElements[eidx];
      const baseW = el.width / 100 * displayHallWidth;
      const baseH = el.height / 100 * displayHallHeight;
      const newW = node.scaleX() * baseW / displayHallWidth * 100;
      const newH = node.scaleY() * baseH / displayHallHeight * 100;
      node.scaleX(1);
      node.scaleY(1);
      editElements[eidx] = {
        ...el,
        degree: rotation,
        width: clampElementSize(newW),
        height: clampElementSize(newH),
        x: Math.max(0, Math.min(100, node.x() / displayHallWidth * 100)),
        y: Math.max(0, Math.min(100, node.y() / displayHallHeight * 100))
      };
      commit();
      void refreshTransformerAfterUpdate();
    }
  }

  function handleAddElement(el: HallElement) {
    if (saving) return;
    // Mirror of the backend's MaxLayoutElements: a save over the cap is rejected.
    if (editElements.length >= LIMITS.maxLayoutElements) {
      addToast(`A layout holds at most ${LIMITS.maxLayoutElements} elements`, 'error');
      return;
    }
    editElements = [...editElements, el];
    commit();
  }

  function handleUpdateSelected(props: Record<string, any>, commitHistory = true) {
    if (saving || !selectedId) return;
    const tidx = editTables.findIndex((t) => t.id === selectedId);
    if (tidx >= 0) {
      editTables[tidx] = { ...editTables[tidx], ...props };
      if (commitHistory) commit();
      void refreshTransformerAfterUpdate();
      return;
    }
    const eidx = editElements.findIndex((el) => el.id === selectedId);
    if (eidx >= 0) {
      editElements[eidx] = { ...editElements[eidx], ...props };
      if (commitHistory) commit();
      void refreshTransformerAfterUpdate();
    }
  }

  function handleDeleteSelected(id: string) {
    if (saving) return;
    const ids = selectedIds.includes(id) ? selectedIds : [id];
    editElements = editElements.filter((el) => !ids.includes(el.id));
    selectedIds = selectedIds.filter((sid) => !ids.includes(sid));
    commit();
  }

  function handleReorder(dir: 'front' | 'back') {
    if (saving || !selectedId) return;
    const edge = editElements[dir === 'front' ? editElements.length - 1 : 0];
    const ordered = reorderElements(editElements, selectedId, dir);
    if (ordered === editElements) return;
    editElements = ordered;

    // Keyed Svelte blocks do not reorder the Konva nodes that svelte-konva added on mount.
    const node = nodeRefs[selectedId];
    const edgeNode = nodeRefs[edge.id];
    if (node && edgeNode && node !== edgeNode) {
      node.zIndex(edgeNode.zIndex());
      node.getLayer()?.batchDraw();
    }
    commit();
  }

  function nudgeSelected(dx: number, dy: number) {
    if (saving || !selectedIds.length) return;
    // Snapping each member of a group separately would eat the spacing between them.
    const snap = selectedIds.length === 1 ? snapGrid : (v: number) => v;
    const clamp = (v: number) => Math.max(0, Math.min(100, snap(v)));
    let changed = false;
    for (const id of selectedIds) {
      const tidx = editTables.findIndex((t) => t.id === id);
      if (tidx >= 0) {
        const t = editTables[tidx];
        editTables[tidx] = { ...t, x: clamp(t.x + dx), y: clamp(t.y + dy) };
        changed = true;
        continue;
      }
      const eidx = editElements.findIndex((el) => el.id === id);
      if (eidx >= 0) {
        const el = editElements[eidx];
        editElements[eidx] = { ...el, x: clamp(el.x + dx), y: clamp(el.y + dy) };
        changed = true;
      }
    }
    if (changed) {
      commit();
      void refreshTransformerAfterUpdate();
    }
  }

  function isTypingTarget(target: EventTarget | null): boolean {
    const el = target as HTMLElement | null;
    if (!el) return false;
    return el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' ||
      el.tagName === 'SELECT' || el.isContentEditable;
  }

  // View mode has no local selection: the page owns it, so a table picked with
  // the keyboard is reported the same way a pointer click is.
  let tableCursor = $state(-1);

  function cycleTable(step: number) {
    const ids = displayTables.map((t) => t.id);
    if (!ids.length) return;
    // Continue from the table the page has selected, so the walk is not a reset.
    const from = selectedTableId ? ids.indexOf(selectedTableId) : tableCursor;
    tableCursor = (from + step + ids.length) % ids.length;
    onTableClick?.(ids[tableCursor]);
  }

  // Keyboard selection: [ and ] walk the hall's tables and elements, so the map
  // is usable without a pointer.
  function cycleSelection(step: number) {
    const ids = [...displayTables.map((t) => t.id), ...displayElements.map((el) => el.id)];
    if (!ids.length) return;
    const current = selectedId ? ids.indexOf(selectedId) : -1;
    selectedIds = [ids[(current + step + ids.length) % ids.length]];
  }

  function handleKeydown(e: KeyboardEvent) {
    // A dialog or drawer owns the keyboard while open: deleting elements behind
    // it would hit something the user cannot see.
    if (saving || isTypingTarget(e.target) || document.querySelector('[role="dialog"]')) return;
    if (mode !== 'edit') {
      if ((e.key !== '[' && e.key !== ']') || !onTableClick) return;
      e.preventDefault();
      cycleTable(e.key === '[' ? -1 : 1);
      return;
    }
    const mod = e.metaKey || e.ctrlKey;
    if (mod && e.key.toLowerCase() === 'z') {
      e.preventDefault();
      if (e.shiftKey) redo(); else undo();
      return;
    }
    if (mod && e.key.toLowerCase() === 'y') {
      e.preventDefault();
      redo();
      return;
    }
    if (e.key === 'Escape') {
      if (dragStart) cancelDrag();
      else selectedIds = [];
      return;
    }
    if (e.key === '[' || e.key === ']') {
      e.preventDefault();
      cycleSelection(e.key === '[' ? -1 : 1);
      return;
    }
    if (!selectedId) return;
    if (e.key === 'Delete' || e.key === 'Backspace') {
      // Tables are removed from the tables page, so only elements are deletable here.
      if (selectedIds.some((sid) => editElements.some((el) => el.id === sid))) {
        e.preventDefault();
        handleDeleteSelected(selectedId);
      }
      return;
    }
    const deltas: Record<string, [number, number]> = {
      ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1],
    };
    const delta = deltas[e.key];
    if (!delta) return;
    e.preventDefault();
    const step = e.shiftKey ? 10 : snapEnabled ? GRID_STEP : 1;
    nudgeSelected(delta[0] * step, delta[1] * step);
  }

  async function handleSave() {
    if (saving) return;
    // An uncommitted live edit (oninput, no onchange) must be in history first.
    commit();
    saving = true;
    try {
      await saveNow();
    } finally {
      saving = false;
    }
  }

  async function saveNow() {
    let elements = editElements;
    let width = editHallWidth;
    let height = editHallHeight;
    let tables = baseline ? changedTables(editTables, baseline.tables) : editTables;
    if (baseline) {
      try {
        const remote = await getLayout(get(weddingId));
        elements = rebaseElements(editElements, baseline.elements, remote.elements, sentElements);
        tables = rebaseTables(tables, baseline.tables, remote.tables);
        // Hall size the editor left alone keeps another device's resize.
        if (width === baseline.hallWidth) width = remote.hallWidth;
        if (height === baseline.hallHeight) height = remote.hallHeight;
      } catch {
        // The PATCH replaces the whole element set, so saving an unreconciled
        // snapshot would delete what another device added meanwhile.
        addToast('Could not check for newer layout changes; save cancelled. Retry.', 'error');
        return;
      }
    }
    // The baseline is the layout the editor opened, so an element another device
    // adds meanwhile stays unknown to the server's full replace. No baseline
    // means the client knew nothing: omit the field to keep the full replace.
    const knownElementIds = baseline
      ? baseline.elements.map((e) => e.id).filter((id) => !id.startsWith('new-'))
      : undefined;
    // Recorded from the editor, before the call: a thrown or unanswered save may still have
    // committed, and an element adopted on this save is recorded under its new-* id.
    sentElements = recordSentElements(sentElements, editElements);
    await onSaveLayout?.(tables, elements, width, height, knownElementIds);
  }

  function handleCancel() {
    guard(() => onCancelEdit?.());
  }

  const stageW = $derived(containerW);
  const stageH = $derived(containerH);

  // Center the hall in the stage
  const contentW = $derived(displayHallWidth * viewScale);
  const contentH = $derived(displayHallHeight * viewScale);
  const offsetX = $derived((stageW - contentW) / 2);
  const offsetY = $derived((stageH - contentH) / 2);
</script>

{#if mode === 'edit'}
  <EditToolbar
    hallWidth={editHallWidth}
    hallHeight={editHallHeight}
    selectedId={selectedId}
    isTableSelected={isTableSelected}
    selectedItem={selectedItem}
    seatedPax={selectedSeatedPax}
    snap={snapEnabled}
    canUndo={canUndo}
    canRedo={canRedo}
    dirty={dirty}
    saving={saving}
    onUndo={undo}
    onRedo={redo}
    onSave={handleSave}
    onCancel={handleCancel}
    onDelete={handleDeleteSelected}
    selectedCount={selectedIds.length}
    elementCount={selectedIds.filter((sid) => editElements.some((el) => el.id === sid)).length}
    onAlign={alignSelection}
    onAddElement={handleAddElement}
    onUpdateSelected={handleUpdateSelected}
    onWidthChange={(w) => { if (saving) return; editHallWidth = w; commit(); }}
    onHeightChange={(h) => { if (saving) return; editHallHeight = h; commit(); }}
    onSnapToggle={() => snapEnabled = !snapEnabled}
    onReorder={handleReorder}
  />
{/if}

<svelte:window onkeydown={handleKeydown}></svelte:window>

<!-- svelte-ignore a11y_no_noninteractive_tabindex -- a canvas app: the map itself takes focus for [ / ] selection -->
<div
  bind:this={containerEl}
  class="relative flex-1 z-10 overflow-hidden select-none {dark ? 'bg-gray-950' : ''}"
  style="touch-action: none;"
  role="application"
  aria-label="Banquet hall seating map"
  aria-keyshortcuts="[ ]"
  tabindex="0"
>
  <span class="sr-only" role="status">
    {#if selectedItem}
      Selected {selectedItem.kind === 'table' ? selectedItem.name : selectedItem.type}
    {:else if selectedTable}
      Selected {selectedTable.name || 'table'}
    {:else}
      Nothing selected
    {/if}
  </span>
  <!-- Zoom controls -->
  <div class="absolute top-3 right-3 sm:top-4 sm:right-4 z-40 flex flex-col gap-1.5" style="position: absolute !important;">
    <button onclick={() => zoomAt(zoom + 0.15, stageW / 2, stageH / 2)} class="w-11 h-11 sm:w-9 sm:h-9 {dark ? 'bg-gray-800 border-gray-700 hover:bg-gray-700 text-gray-300' : 'bg-white border-gray-200 hover:bg-gray-50 text-gray-600'} border rounded-lg shadow-sm flex items-center justify-center transition-colors" aria-label="Zoom in">
      <ZoomIn class="w-4 h-4" />
    </button>
    <button onclick={() => zoomAt(zoom - 0.15, stageW / 2, stageH / 2)} class="w-11 h-11 sm:w-9 sm:h-9 {dark ? 'bg-gray-800 border-gray-700 hover:bg-gray-700 text-gray-300' : 'bg-white border-gray-200 hover:bg-gray-50 text-gray-600'} border rounded-lg shadow-sm flex items-center justify-center transition-colors" aria-label="Zoom out">
      <ZoomOut class="w-4 h-4" />
    </button>
    <button onclick={resetView} class="w-11 h-11 sm:w-9 sm:h-9 {dark ? 'bg-gray-800 border-gray-700 hover:bg-gray-700 text-gray-300' : 'bg-white border-gray-200 hover:bg-gray-50 text-gray-600'} border rounded-lg shadow-sm flex items-center justify-center transition-colors" aria-label="Fit hall to view" title="Fit hall to view">
      <RotateCcw class="w-4 h-4" />
    </button>
    <div class="text-center text-xs {dark ? 'text-gray-500' : 'text-gray-500'} font-medium mt-0.5">{Math.round(zoom * 100)}%</div>
  </div>

  <!-- Legend (view mode only) -->
  {#if mode !== 'edit'}
    <div class="absolute {legendPosition === 'top-left' ? 'top-3 left-3' : 'bottom-3 left-3'} z-40 {dark ? 'bg-gray-800/90 border-gray-700' : 'bg-white/90 border-gray-200'} backdrop-blur-sm border rounded-lg px-2 py-1.5 text-[9px] sm:text-xs flex flex-wrap gap-x-3 gap-y-0.5">
      <span class="inline-flex items-center gap-1"><span class="w-2 h-2 rounded-full border {dark ? 'border-gray-600 bg-gray-700' : 'border-gray-200 bg-gray-100'}"></span>Empty</span>
      <span class="inline-flex items-center gap-1"><span class="w-2 h-2 rounded-full border border-red {dark ? 'bg-red-900/40' : 'bg-red-50'}"></span>Occupied</span>
      <span class="inline-flex items-center gap-1"><span class="w-2 h-2 rounded-full border border-emerald-500 {dark ? 'bg-emerald-900/40' : 'bg-emerald-50'}"></span>Checked In</span>
      <span class="inline-flex items-center gap-1"><span class="w-2 h-2 rounded-full border border-gold {dark ? 'bg-gold/20' : 'bg-gold-50'}"></span>VIP</span>
    </div>
  {/if}

  {#if KonvaStage && KLayer && KRect}
    <KonvaStage
      bind:this={stageRef}
      width={stageW}
      height={stageH}
      x={panX}
      y={panY}
      draggable
      onmousedown={() => { panStart = { x: panX, y: panY }; }}
      ontouchstart={() => { panStart = { x: panX, y: panY }; }}
      ondragend={(e: any) => {
        if (e.target !== e.target.getStage()) return;
        panX = e.target.x();
        panY = e.target.y();
      }}
      onclick={handleStageClick}
      ontap={handleStageClick}
    >
      <KLayer>
        <KGroup x={offsetX} y={offsetY} scaleX={viewScale * zoom} scaleY={viewScale * zoom}>
          <!-- Hall boundary border -->
          <KRect
            x={0}
            y={0}
            width={displayHallWidth}
            height={displayHallHeight}
            fill={dark ? '#111827' : '#FFFFFF'}
            stroke={dark ? '#4B5563' : '#D1D5DB'}
            strokeWidth={2}
            cornerRadius={12}
            shadowColor={dark ? 'rgba(0,0,0,0.5)' : 'rgba(0,0,0,0.08)'}
            shadowBlur={20}
            shadowOffsetY={4}
          />
          <!-- Grid lines (edit mode only, on top of hall rect) -->
          {#if mode === 'edit' && KLine}
            {#each Array(Math.floor(100 / GRID_STEP) + 1) as _, i (i)}
              <KLine
              points={[i * GRID_STEP / 100 * displayHallWidth, 0, i * GRID_STEP / 100 * displayHallWidth, displayHallHeight]}
                stroke={dark ? '#4B5563' : '#D1D5DB'}
                strokeWidth={0.5}
                dash={[4, 4]}
                listening={false}
              />
              <KLine
              points={[0, i * GRID_STEP / 100 * displayHallHeight, displayHallWidth, i * GRID_STEP / 100 * displayHallHeight]}
                stroke={dark ? '#4B5563' : '#D1D5DB'}
                strokeWidth={0.5}
                dash={[4, 4]}
                listening={false}
              />
            {/each}
          {/if}
          {#each displayElements as el (el.id)}
            <HallElementNode
              element={el}
              hallWidth={displayHallWidth}
              hallHeight={displayHallHeight}
              dark={dark}
              mode={saving ? 'view' : mode}
              isSelected={mode === 'edit' && selectedIds.includes(el.id)}
            onrefready={(node: any) => { nodeRefs[el.id] = node; }}
              ondragstart={(e: any) => handleDragStart(el.id, e)}
              ondragmove={handleDragMove}
              ondragend={(e: any) => handleDragEnd(el.id, e)}
              ontransformend={(e: any) => handleTransformEnd(el.id, e)}
            onselect={(e: any) => { if (mode === 'edit') selectItem(el.id, e); }}
            />
          {/each}
          {#each displayTables as t (t.id)}
            <BanquetTableComponent
              table={t}
              guests={tableGuestsRaw[t.id] ?? []}
              isSelected={mode === 'edit' ? selectedIds.includes(t.id) : selectedTableId === t.id}
              isHighlighted={highlightedTableId === t.id}
              dark={dark}
              hallWidth={displayHallWidth}
              hallHeight={displayHallHeight}
              mode={saving ? 'view' : mode}
              onrefready={(node: any) => {
                nodeRefs[t.id] = node;
              }}
              onTableClick={mode === 'edit'
                ? (e: any) => selectItem(t.id, e)
                : () => onTableClick?.(t.id)}
              onSeatClick={mode === 'edit' || !onSeatClick
                ? undefined
                : (seatNum, guest) => onSeatClick(t.id, seatNum, guest)}
              ondragstart={(e: any) => handleDragStart(t.id, e)}
              ondragmove={handleDragMove}
              ondragend={(e: any) => handleDragEnd(t.id, e)}
              ontransformend={(e: any) => handleTransformEnd(t.id, e)}
            />
          {/each}
          {#if KTransformer && mode === 'edit' && !saving}
            <KTransformer
              bind:this={transformerEl}
              rotateEnabled={true}
              flipEnabled={false}
              enabledAnchors={isTableSelected ? [] : undefined}
              anchorSize={coarsePointer ? 18 : 8}
              rotateAnchorOffset={coarsePointer ? 48 : 30}
              anchorCornerRadius={2}
              borderStroke="#D4AF37"
              anchorStroke="#D4AF37"
              anchorFill="#FFFFFF"
              anchorStrokeWidth={2}
              borderStrokeWidth={1.5}
              padding={coarsePointer ? 12 : 4}
            />
          {/if}
        </KGroup>
      </KLayer>
    </KonvaStage>
  {/if}
</div>

<ConfirmDialog
  open={discardOpen}
  title="Discard unsaved changes?"
  message="This layout has edits that have not been saved."
  confirmLabel="Discard"
  cancelLabel="Keep editing"
  variant="danger"
  onConfirm={() => { const action = pendingAction; pendingAction = null; discardOpen = false; action?.(); }}
  onCancel={() => { pendingAction = null; discardOpen = false; }}
/>
