<script lang="ts">
  import { page } from '$app/state';
  import { goto } from '$app/navigation';
  import { addToast, getAuth, clearAuth } from '#lib/stores/index.ts';
  import { apiFetch } from '#lib/api/client.ts';
  import Eye from 'lucide-svelte/icons/eye';
import EyeOff from 'lucide-svelte/icons/eye-off';
import KeyRound from 'lucide-svelte/icons/key-round';
  import PasswordRequirements from '#lib/components/ui/PasswordRequirements.svelte';
  import { LIMITS, PASSWORD_PATTERN, isValidPassword } from '#lib/utils/limits.ts';

  let forced = $derived(page.url.searchParams.get('forced') === '1');
  let currentPassword = $state('');
  let password = $state('');
  let confirmPassword = $state('');
  let showPassword = $state(false);
  let loading = $state(false);

  let passwordMismatch = $derived(confirmPassword.length > 0 && password !== confirmPassword);
  let canSubmit = $derived(
    (forced || currentPassword.length > 0) &&
    isValidPassword(password) &&
    password === confirmPassword &&
    /[a-zA-Z]/.test(password) &&
    /\d/.test(password) &&
    /[^a-zA-Z0-9]/.test(password)
  );

  async function handleChangePassword(e: Event) {
    e.preventDefault();
    if (!canSubmit) return;
    loading = true;
    try {
      const body = JSON.stringify({ password, ...(forced ? {} : { currentPassword }) });
      // Forced mode holds a login token that may be 15+ minutes old: apiFetch refreshes it.
      // A normal change keeps the raw fetch: a wrong current password is a 401 and apiFetch
      // would resend it, counting two failures toward the login lockout.
      const res = forced
        ? await apiFetch('/api/auth/change-password', { method: 'POST', body })
        : await fetch('/api/auth/change-password', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${getAuth().accessToken}` },
            body
          });
      if (forced && res.status === 503) {
        // Only the handler's own 503 means the password was saved and the revoke failed. Any
        // other 503 (middleware fail-closed, proxy) saved nothing, so a plain retry is correct.
        const err = await res.json().catch(() => ({} as { title?: string }));
        if (!(typeof err.title === 'string' && err.title.startsWith('Failed to revoke'))) {
          addToast(err.title || 'Service temporarily unavailable. Try again.', 'error');
          return;
        }
        // The server saved the password but failed to revoke sessions. A retry without
        // the current password would fail and count toward the login lockout.
        addToast('Password was probably changed. Sign in with the new password.', 'error');
        clearAuth();
        goto('/login', { replaceState: true });
        return;
      }
      if (!res.ok) {
        const err = await res.json().catch(() => ({ title: 'Failed to change password' }));
        addToast(err.title || 'Failed to change password', 'error');
        return;
      }
      addToast('Password changed successfully', 'success');
      goto('/', { replaceState: true });
    } catch {
      addToast('Network error', 'error');
    } finally {
      loading = false;
    }
  }
</script>

<svelte:head><title>Change Password – WeddingDB</title></svelte:head>

<main class="auth-page">
  <div class="auth-card">
    <div class="auth-hero">
      <div class="auth-logo">囍</div>
      <h1 class="auth-title">Change Password</h1>
      <p class="auth-subtitle">Please set a new password before continuing</p>
    </div>

    <form onsubmit={handleChangePassword} class="auth-form">
      <div class="form-field">
        {#if !forced}
          <label for="current-password" class="form-label">Current Password</label>
          <input id="current-password" type="password" bind:value={currentPassword} autocomplete="current-password" required maxlength={LIMITS.password} class="form-input" />
        {/if}
        <label for="password" class="form-label">New Password</label>
        <div class="password-wrap">
          <input
            id="password"
            type={showPassword ? 'text' : 'password'}
            bind:value={password}
            required
            minlength="8"
            maxlength={LIMITS.password}
            autocomplete="new-password"
            pattern={PASSWORD_PATTERN}
            class="form-input password-input"
            placeholder="Min 8 chars, letter + number + symbol"
          />
          <button type="button" aria-label={showPassword ? 'Hide password' : 'Show password'} onclick={() => showPassword = !showPassword} class="password-toggle">
            {#if showPassword}<EyeOff size={18} />{:else}<Eye size={18} />{/if}
          </button>
        </div>
        <PasswordRequirements {password} />
      </div>

      <div class="form-field">
        <label for="confirmPassword" class="form-label">Confirm Password</label>
        <input
          id="confirmPassword"
          type={showPassword ? 'text' : 'password'}
          bind:value={confirmPassword}
          required
          minlength="8"
          maxlength={LIMITS.password}
          autocomplete="new-password"
          pattern={PASSWORD_PATTERN}
          class="form-input"
          class:input-error={passwordMismatch}
          placeholder="Repeat password"
        />
        {#if passwordMismatch}
          <p class="field-error">Passwords do not match</p>
        {/if}
      </div>

      <button type="submit" disabled={loading || !canSubmit} class="auth-submit">
        {#if loading}<div class="btn-spinner"></div>{:else}<KeyRound size={18} />{/if}
        {loading ? 'Updating...' : 'Update Password'}
      </button>
    </form>
  </div>
</main>

<style>
  .input-error {
    border-color: #b91c1c !important;
    box-shadow: 0 0 0 3px rgba(239, 68, 68, 0.1) !important;
  }
  .field-error {
    font-size: 0.75rem;
    color: #b91c1c;
    margin-top: 0.25rem;
  }
</style>
