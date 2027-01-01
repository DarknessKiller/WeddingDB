<script lang="ts">
  import { page } from '$app/state';
  import { onMount } from 'svelte';
  import { sidebarCollapsed, getAuth, clearAuth } from '#lib/stores/index.ts';
  import { setWeddingId } from '#lib/stores/weddingId.ts';
  import { clearGuestCaches, clearGuestStores } from '#lib/stores/guestEvents.ts';
  import { goto, onNavigate } from '$app/navigation';
  import Menu from 'lucide-svelte/icons/menu';
import X from 'lucide-svelte/icons/x';
import LogOut from 'lucide-svelte/icons/log-out';

  const TITLES: Record<string, string> = {
    '/dashboard': 'Dashboard',
    '/guests': 'Guest Management',
    '/seating': 'Seating Map',
    '/search': 'Reception Check-In',
    '/kiosk': 'Kiosk Mode',
    '/reservation': 'Reservations',
    '/reports': 'Reports',
    '/tables': 'Table Management',
    '/settings': 'Settings',
    '/users': 'User Management',
    '/weddings': 'Weddings',
  };

  // Routes live under /{wid}/..., so match on the last path segment.
  let pageTitle = $derived(TITLES['/' + (page.url.pathname.split('/').filter(Boolean).pop() ?? '')] || 'WeddingDB');
  let auth = $derived(getAuth());
  let initials = $derived(
    (auth.name || 'A').split(' ').map((w: string) => w[0]).join('').toUpperCase().slice(0, 2)
  );

  // Session state is torn down only when the navigation to /login actually
  // proceeds: HallMap's unsaved-edits guard may cancel it, and the user must
  // then stay signed in with their guest data to save.
  let loggingOut = false;
  onNavigate(async ({ to }) => {
    if (!loggingOut) return;
    if (to?.url.pathname === '/login') await endSession();
    else loggingOut = false; // the logout was abandoned
  });

  function handleLogout() {
    loggingOut = true;
    return goto('/login', { replaceState: true });
  }

  // Escape closes the open nav. A dialog on top swallows the key first
  // (registerEscape stops it in the capture phase).
  onMount(() => {
    const onKeydown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !$sidebarCollapsed && window.innerWidth < 1024) $sidebarCollapsed = true;
    };
    window.addEventListener('keydown', onKeydown);
    return () => window.removeEventListener('keydown', onKeydown);
  });

  async function endSession() {
    const { refreshToken, accessToken } = getAuth();
    if (refreshToken) {
      try {
        await fetch('/api/auth/logout', {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            ...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {})
          },
          body: JSON.stringify({ refreshToken }),
          // A stalled network must not keep the tokens on a shared phone.
          signal: AbortSignal.timeout(5000)
        });
      } catch { /* ignore */ }
    }
    clearAuth();
    setWeddingId('');
    // Signing out must not leave the previous wedding's guests (or their cached
    // emails, notes and angbao amounts) on this device.
    clearGuestStores();
    clearGuestCaches();
  }
</script>

<header class="app-header material-glass" class:sidebar-open={!$sidebarCollapsed}>
  <button
    onclick={() => $sidebarCollapsed = !$sidebarCollapsed}
    class="header-menu-btn"
    aria-label="Toggle menu"
    aria-expanded={!$sidebarCollapsed}
  >
    {#if $sidebarCollapsed}
      <Menu class="w-5 h-5" />
    {:else}
      <X class="w-5 h-5" />
    {/if}
  </button>
  <span class="header-title">{pageTitle}</span>

  <div class="header-spacer"></div>

  <div class="header-user">
    <div class="header-user-avatar">{initials}</div>
    <span class="header-user-name">{auth.name || 'Admin'}</span>
    <button onclick={handleLogout} class="header-logout-btn" aria-label="Logout" title="Logout">
      <LogOut class="w-4 h-4" />
      <span class="header-logout-text">Logout</span>
    </button>
  </div>
</header>

<style>
  .app-header {
    /* box-sizing: border-box: the height must include the notch inset so the
       44px controls keep room below it (a fixed height minus inset overflows). */
    height: calc(3.5rem + env(safe-area-inset-top));
    display: flex;
    align-items: center;
    padding: 0 1rem;
    padding-top: env(safe-area-inset-top);
    gap: 0.75rem;
    flex-shrink: 0;
    position: fixed;
    top: 0;
    left: 0;
    right: 0;
    z-index: 50;
  }

  @media (min-width: 640px) {
    .app-header {
      height: calc(4rem + env(safe-area-inset-top));
      padding: 0 1.75rem;
      padding-top: env(safe-area-inset-top);
    }
  }

  @media (min-width: 1024px) {
    .app-header {
      left: 72px;
    }
    .app-header.sidebar-open {
      left: 260px;
    }
  }

  .header-menu-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 2.5rem;
    height: 2.5rem;
    border-radius: 0.75rem;
    color: #374151;
    flex-shrink: 0;
    min-width: 44px;
    min-height: 44px;
    margin-left: -0.5rem;
    transition: background 100ms ease, transform 100ms ease;
  }

  .header-menu-btn:active {
    transform: scale(0.92);
    background: rgba(0, 0, 0, 0.06);
  }

  .header-title {
    font-size: 1.125rem;
    font-weight: 700;
    color: #111827;
    letter-spacing: -0.02em;
  }

  .header-spacer { flex: 1; }

  .header-user {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.25rem 0.5rem;
    border-radius: 0.75rem;
    background: rgba(0, 0, 0, 0.03);
    min-height: 44px;
  }

  .header-user-avatar {
    width: 2rem;
    height: 2rem;
    border-radius: 9999px;
    background: #D4AF37;
    display: flex;
    align-items: center;
    justify-content: center;
    font-weight: 700;
    font-size: 0.75rem;
    color: white;
    flex-shrink: 0;
  }

  .header-user-name {
    font-size: 0.8125rem;
    font-weight: 600;
    color: #374151;
    white-space: nowrap;
  }

  @media (max-width: 640px) {
    .header-user-name { display: none; }
  }

  .header-logout-btn {
    display: flex;
    align-items: center;
    gap: 0.375rem;
    padding: 0.5rem;
    border-radius: 0.5rem;
    color: #6b7280;
    min-width: 44px;
    min-height: 44px;
    justify-content: center;
    transition: background 100ms ease, color 100ms ease, transform 100ms ease;
  }

  .header-logout-btn:hover {
    color: #A11217;
    background: rgba(161, 18, 23, 0.06);
  }

  .header-logout-btn:active {
    transform: scale(0.9);
  }

  @media (min-width: 640px) {
    .header-logout-text {
      font-size: 0.8125rem;
      font-weight: 500;
    }
  }

  @media (max-width: 640px) {
    .header-logout-text { display: none; }
  }
</style>
