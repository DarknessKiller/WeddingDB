<script lang="ts">
  import { toasts, removeToast, pauseToast, resumeToast } from '#lib/stores/index.ts';
  import CheckCircle from 'lucide-svelte/icons/check-circle';
import XCircle from 'lucide-svelte/icons/x-circle';
import Info from 'lucide-svelte/icons/info';
import X from 'lucide-svelte/icons/x';
  import { toastOut } from '#lib/utils/motion.ts';
</script>

<div class="toast-container" aria-live="polite" role="status">
  {#each $toasts as toast (toast.id)}
    <div class="toast-item toast-{toast.type}" role="group" out:toastOut
      onmouseenter={() => pauseToast(toast.id)}
      onmouseleave={() => resumeToast(toast.id)}
      onfocusin={() => pauseToast(toast.id)}
      onfocusout={() => resumeToast(toast.id)}
    >
      {#if toast.type === 'success'}
        <CheckCircle class="toast-icon toast-icon-success" />
      {:else if toast.type === 'error'}
        <XCircle class="toast-icon toast-icon-error" />
      {:else}
        <Info class="toast-icon toast-icon-info" />
      {/if}
      <span class="toast-message">{toast.message}</span>
      <button type="button" class="toast-dismiss" aria-label="Dismiss" onclick={() => removeToast(toast.id)}>
        <X class="toast-dismiss-icon" />
      </button>
    </div>
  {/each}
</div>

<style>
  .toast-item { max-width: calc(100vw - 2rem); overflow-wrap: anywhere; }
  .toast-message { min-width: 0; }
  .toast-container {
    position: fixed;
    /* Clear the fixed header (3.5rem mobile, 4rem from 640px) plus its safe-area inset. */
    top: calc(3.5rem + env(safe-area-inset-top) + 0.75rem);
    right: 1.25rem;
    z-index: 1000;
    display: flex;
    flex-direction: column;
    gap: 0.625rem;
    /* Only the toasts themselves may catch taps; the empty stack must not block the page. */
    pointer-events: none;
  }

  @media (min-width: 640px) {
    .toast-container { top: calc(4rem + env(safe-area-inset-top) + 0.75rem); }
  }

  .toast-item {
    background: rgba(255, 255, 255, 0.92);
    backdrop-filter: blur(20px) saturate(180%);
    -webkit-backdrop-filter: blur(20px) saturate(180%);
    border: 1px solid rgba(0, 0, 0, 0.06);
    border-radius: 0.875rem;
    box-shadow: 0 8px 32px rgba(0, 0, 0, 0.12), inset 0 1px 0 rgba(255, 255, 255, 0.9);
    padding: 0.5rem 0.5rem 0.5rem 1.25rem;
    display: flex;
    align-items: center;
    gap: 0.75rem;
    min-width: 18rem;
    pointer-events: auto;
    /* Transition (not keyframes): rapid successive toasts retarget instead of restarting.
       Entry via @starting-style; exit handled by the WAAPI out:toastOut. */
    transition:
      opacity 350ms cubic-bezier(0.2, 0.8, 0.2, 1),
      transform 350ms cubic-bezier(0.2, 0.8, 0.2, 1);
    opacity: 1;
    transform: translateX(0) scale(1);
  }

  @starting-style {
    .toast-item {
      opacity: 0;
      transform: translateX(1rem) scale(0.95);
    }
  }

  .toast-success { border-left: 3px solid #059669; }
  .toast-error { border-left: 3px solid #DC2626; }
  .toast-info { border-left: 3px solid #2563EB; }

  .toast-icon {
    width: 1.25rem;
    height: 1.25rem;
    flex-shrink: 0;
  }

  .toast-icon-success { color: #059669; }
  .toast-icon-error { color: #DC2626; }
  .toast-icon-info { color: #2563EB; }

  .toast-message {
    font-size: 0.875rem;
    font-weight: 500;
    color: #374151;
  }

  .toast-dismiss {
    display: flex;
    align-items: center;
    justify-content: center;
    min-width: 44px;
    min-height: 44px;
    flex-shrink: 0;
    border-radius: 0.5rem;
    color: #6b7280;
    transition: background 100ms ease, color 100ms ease;
  }

  .toast-dismiss:hover {
    color: #374151;
    background: rgba(0, 0, 0, 0.06);
  }

  .toast-dismiss-icon {
    width: 1rem;
    height: 1rem;
  }
</style>
