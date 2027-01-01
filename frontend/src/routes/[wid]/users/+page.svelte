<script lang="ts">
  import { page } from '$app/state';
  import { onMount } from 'svelte';
  import { trapFocus, registerEscape } from '#lib/utils/focus.ts';
  import { goto } from '$app/navigation';
  import { addToast, getAuth } from '#lib/stores/index.ts';
  import { fetchAllUsers, createUser, deleteUser, revokeUser, assignWeddings, resetPassword, getUserWeddings, updateRole, type User } from '#lib/api/users.ts';
  import { listWeddings, type Wedding } from '#lib/api/weddings.ts';
  import Plus from 'lucide-svelte/icons/plus';
import Trash2 from 'lucide-svelte/icons/trash-2';
import X from 'lucide-svelte/icons/x';
import Users from 'lucide-svelte/icons/users';
import Building2 from 'lucide-svelte/icons/building-2';
import Key from 'lucide-svelte/icons/key';
import Shield from 'lucide-svelte/icons/shield';
import AlertCircle from 'lucide-svelte/icons/alert-circle';
import Check from 'lucide-svelte/icons/check';
import LogOut from 'lucide-svelte/icons/log-out';
  import { weddingTitle } from '#lib/stores/weddingTitle.ts';
  import PasswordRequirements from '#lib/components/ui/PasswordRequirements.svelte';
  import { LIMITS, PASSWORD_PATTERN, isValidPassword } from '#lib/utils/limits.ts';
  import { guestEmailSchema } from '#lib/utils/reservation.ts';
  import { canSaveGrants, grantsLoading, loadWeddingGrants, type GrantsState } from '#lib/utils/userGrants.ts';

  let admins = $state<User[]>([]);
  let weddings = $state<Wedding[]>([]);
  let loading = $state(true);
  // A failed load must not read as "no users": keep the reason and offer Retry.
  let loadError = $state('');

  const auth = getAuth();
  if (auth.role !== 'admin') {
    goto(`/${page.params.wid ?? ''}/dashboard`, { replaceState: true });
  }

  // Create modal
  let showCreate = $state(false);
  let formName = $state('');
  let formEmail = $state('');
  let formPassword = $state('');
  let formConfirmPassword = $state('');
  let formRole = $state('user');
  let saving = $state(false);

  let createPasswordMismatch = $derived(formConfirmPassword.length > 0 && formPassword !== formConfirmPassword);
  let canCreate = $derived(
    formName.trim().length > 0 &&
    formEmail.length > 0 &&
    guestEmailSchema.safeParse(formEmail).success &&
    isValidPassword(formPassword) &&
    formPassword === formConfirmPassword &&
    /[a-zA-Z]/.test(formPassword) &&
    /\d/.test(formPassword) &&
    /[^a-zA-Z0-9]/.test(formPassword)
  );

  // Inline role editing
  let editingRoleUserId = $state<string | null>(null);
  let editingRoleValue = $state('');
  let roleSaving = $state(false);

  // Assign weddings modal
  let assignTarget = $state<User | null>(null);
  let assignWeddingIds = $state<string[]>([]);
  let assignGrants = $state<GrantsState>(grantsLoading());
  let assignSaving = $state(false);
  let canSaveAssign = $derived(canSaveGrants(assignGrants));

  $effect(() => {
    if (!showCreate) return;
    return registerEscape(() => { if (!saving) showCreate = false; });
  });

  $effect(() => {
    if (!assignTarget) return;
    return registerEscape(() => { if (!assignSaving) assignTarget = null; });
  });

  // Reset password modal
  let resetTarget = $state<User | null>(null);
  let resetPassword_ = $state('');
  let resetConfirmPassword = $state('');
  let resetSaving = $state(false);

  $effect(() => {
    if (!resetTarget) return;
    return registerEscape(() => { if (!resetSaving) resetTarget = null; });
  });

  let resetPasswordMismatch = $derived(resetConfirmPassword.length > 0 && resetPassword_ !== resetConfirmPassword);
  let canReset = $derived(
    isValidPassword(resetPassword_) &&
    resetPassword_ === resetConfirmPassword &&
    /[a-zA-Z]/.test(resetPassword_) &&
    /\d/.test(resetPassword_) &&
    /[^a-zA-Z0-9]/.test(resetPassword_)
  );

  onMount(async () => {
    await loadData();
  });

  // Latest reload: an older response must not overwrite a newer list (a user
  // just created would vanish) or clear the newer reload's loading flag.
  let loadReq = 0;
  async function loadData() {
    const req = ++loadReq;
    loading = true;
    try {
      const [a, w] = await Promise.all([fetchAllUsers(), listWeddings()]);
      if (req !== loadReq) return;
      admins = a;
      weddings = w;
      loadError = '';
    } catch (e: any) {
      if (req !== loadReq) return;
      loadError = e.message ?? 'Failed to load data';
      addToast(loadError, 'error');
    } finally {
      if (req === loadReq) loading = false;
    }
  }

  async function handleCreate() {
    if (!canCreate) return;
    saving = true;
    try {
      await createUser({ name: formName, email: formEmail, password: formPassword, role: formRole });
      addToast('User created', 'success');
      showCreate = false;
      formName = ''; formEmail = ''; formPassword = ''; formConfirmPassword = ''; formRole = 'user';
      // Not awaited: a reopened Add User modal must not wait on the reload.
      loadData();
    } catch (e: any) {
      addToast(e.message ?? 'Failed to create user', 'error');
    } finally {
      saving = false;
    }
  }

  async function handleDelete(user: User) {
    if (!confirm(`Delete user "${user.name}"?`)) return;
    try {
      await deleteUser(user.id);
      admins = admins.filter(a => a.id !== user.id);
      addToast(`${user.name} deleted`, 'info');
    } catch (e: any) {
      addToast(e.message ?? 'Delete failed', 'error');
    }
  }

  async function handleRevoke(user: User) {
    if (!confirm(`Revoke all sessions for "${user.name}"? They will be logged out everywhere.`)) return;
    try {
      await revokeUser(user.id);
      addToast(`Sessions revoked for ${user.name}`, 'success');
    } catch (e: any) {
      addToast(e.message ?? 'Revoke failed', 'error');
    }
  }

  // Inline role editing
  function startEditRole(user: User) {
    editingRoleUserId = user.id;
    editingRoleValue = user.role;
  }

  function cancelEditRole() {
    editingRoleUserId = null;
    editingRoleValue = '';
  }

  async function saveRole(user: User) {
    if (editingRoleValue === user.role) { cancelEditRole(); return; }
    if (editingRoleValue !== 'admin' && editingRoleValue !== 'user') return;

    // Confirm demotion
    if (user.role === 'admin' && editingRoleValue === 'user') {
      if (!confirm(`Demote "${user.name}" from admin to user?`)) { cancelEditRole(); return; }
    }
    if (editingRoleValue === 'admin' && user.role === 'user') {
      if (!confirm(`Promote "${user.name}" to admin?`)) { cancelEditRole(); return; }
    }

    roleSaving = true;
    try {
      await updateRole(user.id, editingRoleValue);
      addToast(`${user.name} is now ${editingRoleValue}`, 'success');
      editingRoleUserId = null;
      await loadData();
    } catch (e: any) {
      addToast(e.message ?? 'Failed to update role', 'error');
    } finally {
      roleSaving = false;
    }
  }

  async function openAssign(user: User) {
    assignTarget = user;
    assignWeddingIds = [];
    assignGrants = grantsLoading();
    const forId = user.id;
    const grants = await loadWeddingGrants(() => getUserWeddings(forId));
    // A stale response must not land on a different target: a save would replace
    // that user's grants with these ids.
    if (assignTarget?.id !== forId) return;
    assignGrants = grants;
    assignWeddingIds = grants.ids;
    if (grants.error) addToast(grants.error, 'error');
  }

  async function handleAssign() {
    const target = assignTarget;
    if (!target || !canSaveAssign) return;
    assignSaving = true;
    try {
      await assignWeddings(target.id, assignWeddingIds);
      addToast('Weddings updated', 'success');
      if (assignTarget === target) assignTarget = null;
    } catch (e: any) {
      addToast(e.message ?? 'Failed to assign weddings', 'error');
    } finally {
      assignSaving = false;
    }
  }

  function openReset(user: User) {
    resetTarget = user;
    resetPassword_ = '';
    resetConfirmPassword = '';
  }

  async function handleReset() {
    const target = resetTarget;
    if (!target || !canReset) return;
    resetSaving = true;
    try {
      await resetPassword(target.id, resetPassword_);
      addToast(`Password updated for ${target.name}`, 'success');
      resetTarget = null;
    } catch (e: any) {
      addToast(e.message ?? 'Failed to reset password', 'error');
    } finally {
      resetSaving = false;
    }
  }
</script>

<svelte:head> <title>{$weddingTitle ? `${$weddingTitle} – Users` : 'User Management – WeddingDB'}</title></svelte:head>

<div class="p-4 sm:p-7 max-w-[1200px]">
  <div class="flex items-center justify-between mb-6">
    <div>
      <h1 class="text-xl font-bold text-gray-900" style="letter-spacing: -0.02em;">User Management</h1>
      <p class="text-sm text-gray-500 mt-0.5">{admins.length} user(s)</p>
    </div>
    <button onclick={() => showCreate = true} class="px-4 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors flex items-center gap-2">
      <Plus class="w-4 h-4" /> Add User
    </button>
  </div>

  {#if loading}
    <div class="text-center py-20 text-gray-500">Loading users...</div>
  {:else if loadError}
    <div class="flex flex-col items-center justify-center py-20 text-center">
      <div class="w-16 h-16 bg-red-50 rounded-full flex items-center justify-center mb-4">
        <AlertCircle class="w-8 h-8 text-red" />
      </div>
      <p class="text-red font-medium">Failed to load users</p>
      <p class="text-sm text-gray-500 mt-1 mb-4">{loadError}</p>
      <button onclick={() => loadData()} class="px-4 py-2 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors">
        Retry
      </button>
    </div>
  {:else if admins.length === 0}
    <div class="text-center py-20 text-gray-500">No users found</div>
  {:else}
    <!-- Desktop table -->
    <div class="hidden sm:block bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl overflow-hidden">
      <table class="w-full text-sm">
        <thead>
          <tr class="bg-gray-50 border-b border-gray-200">
            <th class="px-5 py-3 text-left text-[12px] font-semibold uppercase tracking-wider text-gray-500">Name</th>
            <th class="px-5 py-3 text-left text-[12px] font-semibold uppercase tracking-wider text-gray-500">Email</th>
            <th class="px-5 py-3 text-left text-[12px] font-semibold uppercase tracking-wider text-gray-500">Role</th>
            <th class="px-5 py-3 text-left text-[12px] font-semibold uppercase tracking-wider text-gray-500">Actions</th>
          </tr>
        </thead>
        <tbody>
          {#each admins as user (user.id)}
            <tr class="border-b border-gray-100 hover:bg-gray-50">
              <td class="px-5 py-3.5 font-semibold text-gray-900">{user.name}</td>
              <td class="px-5 py-3.5 text-gray-600">{user.email}</td>
              <td class="px-5 py-3.5">
                {#if editingRoleUserId === user.id}
                  <div class="flex items-center gap-1.5">
                    <select bind:value={editingRoleValue} aria-label="Role for {user.name}"
                      class="px-2 py-1 border border-gray-200 rounded-lg text-xs font-semibold bg-white focus:border-red focus:ring-1 focus:ring-red/10 outline-none">
                      <option value="user">User</option>
                      <option value="admin">Admin</option>
                    </select>
                    <button onclick={() => saveRole(user)} disabled={roleSaving} aria-label="Save role"
                      class="p-1 min-h-11 min-w-11 inline-flex items-center justify-center rounded-md bg-emerald-50 text-emerald-600 hover:bg-emerald-100 transition-colors" title="Save">
                      <Check class="w-3.5 h-3.5" />
                    </button>
                    <button onclick={cancelEditRole} aria-label="Cancel role edit"
                      class="p-1 min-h-11 min-w-11 inline-flex items-center justify-center rounded-md bg-gray-100 text-gray-500 hover:bg-gray-200 transition-colors" title="Cancel">
                      <X class="w-3.5 h-3.5" />
                    </button>
                  </div>
                {:else}
                  <button onclick={() => startEditRole(user)}
                    class="inline-flex px-2 py-0.5 rounded-full text-xs font-semibold cursor-pointer hover:opacity-80 transition-opacity {user.role === 'admin' ? 'bg-gold-50 text-gold-ink border border-gold-200' : 'bg-gray-100 text-gray-600 border border-gray-200'}">
                    {user.role === 'admin' ? 'Admin' : 'User'}
                  </button>
                {/if}
              </td>
              <td class="px-5 py-3.5">
                <div class="flex items-center gap-1">
                  {#if user.role !== 'admin' || editingRoleUserId === user.id}
                    <button onclick={() => openAssign(user)} class="p-1.5 rounded-lg hover:bg-blue-50 text-gray-500 hover:text-blue-600 transition-colors" aria-label="Assign weddings" title="Assign weddings">
                      <Building2 class="w-4 h-4" />
                    </button>
                    <button onclick={() => openReset(user)} class="p-1.5 rounded-lg hover:bg-amber-50 text-gray-500 hover:text-amber-600 transition-colors" aria-label="Reset password" title="Reset password">
                      <Key class="w-4 h-4" />
                    </button>
                  {/if}
                    <button onclick={() => handleRevoke(user)} class="p-1.5 rounded-lg hover:bg-orange-50 text-gray-500 hover:text-orange-600 transition-colors" aria-label="Revoke sessions" title="Revoke sessions">
                      <LogOut class="w-4 h-4" />
                    </button>
                    <button onclick={() => handleDelete(user)} class="p-1.5 rounded-lg hover:bg-red-50 text-gray-500 hover:text-red transition-colors" aria-label="Delete">
                      <Trash2 class="w-4 h-4" />
                    </button>
                </div>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>

    <!-- Mobile cards -->
    <div class="sm:hidden space-y-3">
      {#each admins as user (user.id)}
        <div class="bg-white/90 backdrop-blur-xl border border-black/[0.06] rounded-2xl p-4">
          <div class="flex items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="font-semibold text-gray-900">{user.name}</div>
              <div class="text-sm text-gray-500 truncate">{user.email}</div>
            </div>
            {#if editingRoleUserId === user.id}
              <div class="flex items-center gap-1 flex-shrink-0">
                <select bind:value={editingRoleValue} aria-label="Role for {user.name}"
                  class="px-2 py-1 border border-gray-200 rounded-lg text-xs font-semibold bg-white focus:border-red">
                  <option value="user">User</option>
                  <option value="admin">Admin</option>
                </select>
                <button onclick={() => saveRole(user)} disabled={roleSaving} aria-label="Save role"
                  class="p-1 min-h-11 min-w-11 inline-flex items-center justify-center rounded-md bg-emerald-50 text-emerald-600 hover:bg-emerald-100 transition-colors">
                  <Check class="w-3.5 h-3.5" />
                </button>
                <button onclick={cancelEditRole} aria-label="Cancel role edit"
                  class="p-1 min-h-11 min-w-11 inline-flex items-center justify-center rounded-md bg-gray-100 text-gray-500 hover:bg-gray-200 transition-colors">
                  <X class="w-3.5 h-3.5" />
                </button>
              </div>
            {:else}
              <button onclick={() => startEditRole(user)}
                class="inline-flex px-2 py-0.5 rounded-full text-xs font-semibold flex-shrink-0 cursor-pointer hover:opacity-80 transition-opacity {user.role === 'admin' ? 'bg-gold-50 text-gold-ink border border-gold-200' : 'bg-gray-100 text-gray-600 border border-gray-200'}">
                {user.role === 'admin' ? 'Admin' : 'User'}
              </button>
            {/if}
          </div>
          {#if user.role !== 'admin' || editingRoleUserId === user.id}
            <div class="flex items-center gap-2 mt-3 pt-3 border-t border-gray-100">
              <button onclick={() => openAssign(user)} class="flex-1 flex items-center justify-center gap-1.5 py-2 rounded-lg bg-blue-50 text-blue-600 text-xs font-semibold hover:bg-blue-100 transition-colors">
                <Building2 class="w-3.5 h-3.5" /> Weddings
              </button>
              <button onclick={() => openReset(user)} class="flex-1 flex items-center justify-center gap-1.5 py-2 rounded-lg bg-amber-50 text-amber-600 text-xs font-semibold hover:bg-amber-100 transition-colors">
                <Key class="w-3.5 h-3.5" /> Reset PW
              </button>
            </div>
          {/if}
          <div class="flex items-center gap-2 {user.role !== 'admin' || editingRoleUserId === user.id ? 'mt-3 pt-3 border-t border-gray-100' : 'mt-3'}">
            <button onclick={() => handleRevoke(user)} class="flex-1 flex items-center justify-center gap-1.5 py-2 rounded-lg bg-orange-50 text-orange-600 text-xs font-semibold hover:bg-orange-100 transition-colors">
              <LogOut class="w-3.5 h-3.5" /> Revoke Sessions
            </button>
            <button onclick={() => handleDelete(user)} class="flex items-center justify-center p-2 rounded-lg bg-red-50 text-red hover:bg-red-100 transition-colors" aria-label="Delete">
              <Trash2 class="w-3.5 h-3.5" />
            </button>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<!-- Create User Modal -->
{#if showCreate}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div class="absolute inset-0 bg-black/30 backdrop-blur-md" onclick={() => { if (!saving) showCreate = false; }} role="presentation"></div>
    <div use:trapFocus role="dialog" aria-modal="true" aria-label="Add user" tabindex="-1" class="relative bg-white/95 backdrop-blur-xl rounded-2xl shadow-2xl w-full max-w-md overflow-hidden">
      <div class="flex items-center justify-between p-5 border-b border-gray-100">
        <h3 class="font-bold text-gray-900">Add User</h3>
        <button onclick={() => showCreate = false} disabled={saving} aria-label="Close" class="w-11 h-11 rounded-lg flex items-center justify-center hover:bg-gray-100 transition-colors disabled:opacity-50">
          <X class="w-4 h-4 text-gray-500" />
        </button>
      </div>
      <div class="p-5 space-y-4">
        <div>
          <label for="create-name" class="text-sm font-semibold text-gray-700 mb-1.5 block">Name</label>
          <input id="create-name" bind:value={formName} maxlength={LIMITS.name} class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px]" placeholder="Full name" />
        </div>
        <div>
          <label for="create-email" class="text-sm font-semibold text-gray-700 mb-1.5 block">Email</label>
          <input id="create-email" type="email" bind:value={formEmail} maxlength={LIMITS.email} class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px]" placeholder="email@example.com" />
        </div>
        <div>
          <label for="create-password" class="text-sm font-semibold text-gray-700 mb-1.5 block">Password</label>
          <input id="create-password" type="password" bind:value={formPassword} minlength="8" maxlength={LIMITS.password} pattern={PASSWORD_PATTERN} class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px]" placeholder="Min 8 characters" />
          <PasswordRequirements password={formPassword} />
        </div>
        <div>
          <label for="create-confirm-password" class="text-sm font-semibold text-gray-700 mb-1.5 block">Confirm Password</label>
          <input id="create-confirm-password" type="password" bind:value={formConfirmPassword} minlength="8" maxlength={LIMITS.password} pattern={PASSWORD_PATTERN}
            class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px] {createPasswordMismatch ? 'border-red !shadow-[0_0_0_3px_rgba(239,68,68,0.1)]' : ''}"
            placeholder="Repeat password" />
          {#if createPasswordMismatch}
            <p class="text-xs text-red mt-1">Passwords do not match</p>
          {/if}
        </div>
        <div>
          <label for="create-role" class="text-sm font-semibold text-gray-700 mb-1.5 block">Role</label>
          <select id="create-role" bind:value={formRole} class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px]">
            <option value="user">User</option>
            <option value="admin">Admin</option>
          </select>
        </div>
      </div>
      <div class="flex gap-3 p-5 pt-0">
        <button onclick={handleCreate} disabled={saving || !canCreate}
          class="flex-1 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50">
          {saving ? 'Creating...' : 'Create User'}
        </button>
        <button onclick={() => showCreate = false} disabled={saving} class="px-5 py-2.5 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors disabled:opacity-50">
          Cancel
        </button>
      </div>
    </div>
  </div>
{/if}

<!-- Assign Weddings Modal -->
{#if assignTarget}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div class="absolute inset-0 bg-black/30 backdrop-blur-md" onclick={() => { if (!assignSaving) assignTarget = null; }} role="presentation"></div>
    <div use:trapFocus role="dialog" aria-modal="true" aria-label="Assign weddings" tabindex="-1" class="relative bg-white/95 backdrop-blur-xl rounded-2xl shadow-2xl w-full max-w-sm overflow-hidden">
      <div class="flex items-center justify-between p-5 border-b border-gray-100">
        <h3 class="font-bold text-gray-900">Assign Weddings</h3>
        <button onclick={() => assignTarget = null} disabled={assignSaving} aria-label="Close" class="w-11 h-11 rounded-lg flex items-center justify-center hover:bg-gray-100 transition-colors disabled:opacity-50">
          <X class="w-4 h-4 text-gray-500" />
        </button>
      </div>
      <div class="p-5 space-y-4">
        <p class="text-sm text-gray-600">Assign weddings to <strong>{assignTarget.name}</strong></p>
        {#if assignGrants.loading}
          <p class="text-sm text-gray-500 italic">Loading weddings...</p>
        {:else if assignGrants.error}
          <div class="space-y-2">
            <p class="text-sm text-red">{assignGrants.error}</p>
            <button onclick={() => openAssign(assignTarget!)}
              class="px-3 py-2 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors">
              Retry
            </button>
          </div>
        {:else if weddings.length === 0}
          <p class="text-sm text-gray-500 italic">No weddings available</p>
        {:else}
          <div class="space-y-2 max-h-60 overflow-y-auto">
            {#each weddings as w}
              <label class="flex items-center gap-2 p-2 rounded-lg hover:bg-gray-50 cursor-pointer">
                <input type="checkbox" value={w.id} bind:group={assignWeddingIds} class="rounded border-gray-300 text-deep-red focus:ring-deep-red/20" />
                <span class="text-sm text-gray-700">{w.name}</span>
              </label>
            {/each}
          </div>
        {/if}
      </div>
      <div class="flex gap-3 p-5 pt-0">
        <button onclick={handleAssign} disabled={assignSaving || !canSaveAssign}
          class="flex-1 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50">
          {assignSaving ? 'Saving...' : 'Save'}
        </button>
        <button onclick={() => assignTarget = null} disabled={assignSaving} class="px-5 py-2.5 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors disabled:opacity-50">
          Cancel
        </button>
      </div>
    </div>
  </div>
{/if}

<!-- Reset Password Modal -->
{#if resetTarget}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div class="absolute inset-0 bg-black/30 backdrop-blur-md" onclick={() => { if (!resetSaving) resetTarget = null; }} role="presentation"></div>
    <div use:trapFocus role="dialog" aria-modal="true" aria-label="Reset password" tabindex="-1" class="relative bg-white/95 backdrop-blur-xl rounded-2xl shadow-2xl w-full max-w-md overflow-hidden">
      <div class="flex items-center justify-between p-5 border-b border-gray-100">
        <h3 class="font-bold text-gray-900">Reset Password</h3>
        <button onclick={() => resetTarget = null} disabled={resetSaving} aria-label="Close" class="w-11 h-11 rounded-lg flex items-center justify-center hover:bg-gray-100 transition-colors disabled:opacity-50">
          <X class="w-4 h-4 text-gray-500" />
        </button>
      </div>
      <div class="p-5 space-y-4">
        <p class="text-sm text-gray-600">Set new password for <strong>{resetTarget.name}</strong></p>
        <div>
          <label for="reset-password" class="text-sm font-semibold text-gray-700 mb-1.5 block">New Password</label>
          <input id="reset-password" type="password" bind:value={resetPassword_} minlength="8" maxlength={LIMITS.password} pattern={PASSWORD_PATTERN}
            class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px]"
            placeholder="Min 8 characters" />
          <PasswordRequirements password={resetPassword_} />
        </div>
        <div>
          <label for="reset-confirm-password" class="text-sm font-semibold text-gray-700 mb-1.5 block">Confirm Password</label>
          <input id="reset-confirm-password" type="password" bind:value={resetConfirmPassword} minlength="8" maxlength={LIMITS.password} pattern={PASSWORD_PATTERN}
            class="w-full px-4 py-2.5 border border-black/[0.08] rounded-xl text-sm bg-white/80 focus:border-red focus:ring-2 focus:ring-red/10 outline-none transition-all min-h-[44px] {resetPasswordMismatch ? 'border-red !shadow-[0_0_0_3px_rgba(239,68,68,0.1)]' : ''}"
            placeholder="Repeat password" />
          {#if resetPasswordMismatch}
            <p class="text-xs text-red mt-1">Passwords do not match</p>
          {/if}
        </div>
      </div>
      <div class="flex gap-3 p-5 pt-0">
        <button onclick={handleReset} disabled={resetSaving || !canReset}
          class="flex-1 py-2.5 bg-red text-white rounded-xl text-sm font-semibold hover:bg-red-light transition-colors disabled:opacity-50">
          {resetSaving ? 'Updating...' : 'Update Password'}
        </button>
        <button onclick={() => resetTarget = null} disabled={resetSaving} class="px-5 py-2.5 border border-black/[0.06] bg-white/90 rounded-xl text-sm font-medium text-gray-700 hover:bg-gray-50 transition-colors disabled:opacity-50">
          Cancel
        </button>
      </div>
    </div>
  </div>
{/if}
