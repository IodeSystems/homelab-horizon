import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { startAuthentication, startRegistration } from "@simplewebauthn/browser";
import type {
  PublicKeyCredentialCreationOptionsJSON,
  PublicKeyCredentialRequestOptionsJSON,
} from "@simplewebauthn/browser";
import { apiFetch } from "./client";

interface AuthStatus {
  authenticated: boolean;
  method?: "cookie" | "vpn" | "user";
  // Set when the caller is a real account rather than the shared token.
  username?: string;
  role?: string;
  // True while no account exists: the login page offers to create the first
  // one instead of asking for a password nobody has set.
  needsBootstrap?: boolean;
  // False when the identity store did not open. The UI must not offer a login
  // it cannot honour.
  usersAvailable?: boolean;
  // Multi-instance HA fleet metadata (empty for single-instance)
  peerId?: string;
  configPrimary?: boolean;
  primaryId?: string;
}

interface LoginResponse {
  ok: boolean;
  error?: string;
  invite?: boolean;
  redirect?: string;
  // The password was right but the account has a second factor. Continue with
  // pendingId rather than starting over.
  mfaRequired?: boolean;
  pendingId?: string;
  factors?: string[];
  // The password was right but has expired; it must be changed before a
  // session is issued.
  passwordExpired?: boolean;
}

export interface User {
  id: string;
  username: string;
  email?: string;
  role: string;
  disabled?: boolean;
  createdAt?: string;
  lastLogin?: string;
}

interface UsersResponse {
  users: User[];
  canDisableAdminToken: boolean;
}

export function useAuthStatus() {
  return useQuery({
    queryKey: ["auth", "status"],
    queryFn: () => apiFetch<AuthStatus>("/auth/status"),
    retry: false,
    staleTime: 30_000,
  });
}

export function useLogin() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (creds: { token?: string; username?: string; password?: string }) =>
      apiFetch<LoginResponse>("/auth/login", {
        method: "POST",
        body: JSON.stringify(creds),
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["auth"] });
    },
  });
}

export function useLogout() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () =>
      apiFetch<{ ok: boolean }>("/auth/logout", { method: "POST" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["auth"] });
    },
  });
}

export function useUsers() {
  return useQuery({
    queryKey: ["users"],
    queryFn: () => apiFetch<UsersResponse>("/users"),
  });
}

export function useCreateUser() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: {
      username: string;
      email?: string;
      role?: string;
      password?: string;
    }) =>
      apiFetch<User>("/users", { method: "POST", body: JSON.stringify(body) }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
      queryClient.invalidateQueries({ queryKey: ["auth"] });
    },
  });
}

export function useSetPassword() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: {
      userId?: string;
      currentPassword?: string;
      password: string;
    }) =>
      apiFetch<{ ok: boolean }>("/users/password", {
        method: "POST",
        body: JSON.stringify(body),
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

export function useSetUserDisabled() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: { userId: string; disabled: boolean }) =>
      apiFetch<{ ok: boolean }>("/users/disable", {
        method: "POST",
        body: JSON.stringify(body),
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["users"] });
    },
  });
}

// --- Account second factors ---

export interface AccountFactor {
  id: string;
  kind: string;
  label?: string;
  createdAt?: string;
  lastUsed?: string;
  cloneWarning?: boolean;
}

interface AccountFactorsResponse {
  factors: AccountFactor[];
  passkeysAvailable: boolean;
  passkeysUnavailableReason?: string;
}

interface TOTPEnrollResponse {
  provisioningUri: string;
  secret: string;
}

interface PasskeyBegin {
  ceremonyId: string;
  options: { publicKey: PublicKeyCredentialCreationOptionsJSON };
}

export function useAccountFactors() {
  return useQuery({
    queryKey: ["account", "factors"],
    queryFn: () => apiFetch<AccountFactorsResponse>("/account/factors"),
  });
}

export function useTOTPEnroll() {
  return useMutation({
    mutationFn: () =>
      apiFetch<TOTPEnrollResponse>("/account/totp/enroll", { method: "POST" }),
  });
}

export function useTOTPConfirm() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (code: string) =>
      apiFetch<{ ok: boolean }>("/account/totp/confirm", {
        method: "POST",
        body: JSON.stringify({ code }),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["account", "factors"] }),
  });
}

export function useRemoveFactor() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      apiFetch<{ ok: boolean }>(`/account/factors?id=${encodeURIComponent(id)}`, {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["account", "factors"] }),
  });
}

// Enrolling a passkey on the signed-in account. Two round trips with the
// authenticator in the middle; the options blob passes through untouched.
export function useAccountPasskeyRegister() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (label: string) => {
      const begin = await apiFetch<PasskeyBegin>(
        "/account/passkey/register/begin",
        { method: "POST" },
      );
      const credential = await startRegistration({
        optionsJSON: begin.options.publicKey,
      });
      return apiFetch<{ ok: boolean }>("/account/passkey/register/finish", {
        method: "POST",
        body: JSON.stringify({ ceremonyId: begin.ceremonyId, credential, label }),
      });
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["account", "factors"] }),
  });
}

// Completing a login that stopped for a second factor.
export function useLoginTOTP() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { pendingId: string; code: string }) =>
      apiFetch<LoginResponse>("/auth/login/totp", {
        method: "POST",
        body: JSON.stringify(input),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["auth"] }),
  });
}

export function useLoginPasskey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (pendingId: string) => {
      const begin = await apiFetch<PasskeyBegin>("/auth/login/passkey/begin", {
        method: "POST",
        body: JSON.stringify({ pendingId }),
      });
      const credential = await startAuthentication({
        optionsJSON: begin.options
          .publicKey as unknown as PublicKeyCredentialRequestOptionsJSON,
      });
      return apiFetch<LoginResponse>("/auth/login/passkey/finish", {
        method: "POST",
        body: JSON.stringify({
          pendingId,
          ceremonyId: begin.ceremonyId,
          credential,
        }),
      });
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["auth"] }),
  });
}

interface OIDCStatus {
  enabled: boolean;
  name: string;
  reason?: string;
}

export function useOIDCStatus() {
  return useQuery({
    queryKey: ["auth", "oidc"],
    queryFn: () => apiFetch<OIDCStatus>("/auth/oidc/status"),
    retry: false,
    staleTime: 60_000,
  });
}

export interface AccountPolicy {
  idleMinutes: number;
  maxFailedAttempts: number;
  lockoutMinutes: number;
  passwordMaxAgeDays: number;
  passwordHistory: number;
  minPasswordLength?: number;
}

export function usePolicy() {
  return useQuery({
    queryKey: ["policy"],
    queryFn: () => apiFetch<AccountPolicy>("/policy"),
  });
}

export function useSavePolicy() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: AccountPolicy) =>
      apiFetch<{ ok: boolean }>("/policy", {
        method: "PUT",
        body: JSON.stringify(body),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["policy"] }),
  });
}

// Completing a login that stopped because the password expired.
export function useLoginChangePassword() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      pendingId: string;
      currentPassword: string;
      password: string;
    }) =>
      apiFetch<{ ok: boolean }>("/auth/login/change-password", {
        method: "POST",
        body: JSON.stringify(input),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["auth"] }),
  });
}

// --- PCI checklist ---

export type PCIRemediation = {
  kind: "fix" | "decision" | "manual";
  label?: string;
  warning?: string;
  hint?: string;
};

export type PCIControl = {
  name: string;
  requirement: string;
  title: string;
  ok: boolean;
  wants: string;
  detail?: string;
  applicable: boolean;
  remediation?: PCIRemediation;
};

export type SAQLevel = "" | "a" | "a-ep" | "d";

export function usePCIControls() {
  return useQuery({
    queryKey: ["pci-controls"],
    queryFn: () =>
      apiFetch<{
        controls: PCIControl[];
        unmet: number;
        disclaimer: string;
        saqLevel: SAQLevel;
      }>("/pci/controls"),
  });
}

export function useSetSAQLevel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (level: SAQLevel) =>
      apiFetch<{ ok: boolean }>("/pci/level", {
        method: "PUT",
        body: JSON.stringify({ level }),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["pci-controls"] }),
  });
}

// Disabling the shared admin token. Its own hook rather than a generic
// "apply fix" call, because the endpoint has its own refusals — it will not
// leave the box with no way in — and those messages should reach the operator
// unchanged.
export function useDisableAdminToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      // disabled:true is required — the endpoint refuses to re-enable, because
      // the token is exactly what an attacker holding it would use to turn
      // itself back on. Re-enabling is a console restart.
      apiFetch<{ ok: boolean; recovery: string }>("/admin-token/disable", {
        method: "POST",
        body: JSON.stringify({ disabled: true }),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["pci-controls"] }),
  });
}

export function useFixLogRetention() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      apiFetch<{ ok: boolean }>("/system/fix/log-retention", { method: "POST" }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["pci-controls"] }),
  });
}

// --- Personal API tokens ---
//
// A credential that belongs to a person rather than to the installation, so a
// script's actions are attributable (PCI DSS 8.2.1). This is what replaces the
// shared admin token once it is switched off.

export type APIToken = {
  id: string;
  name: string;
  createdAt: string;
  expiresAt?: string;
  lastUsedAt?: string;
  lastUsedIp?: string;
  mfaRequired: boolean;
  // Networks the token is accepted from; absent means anywhere.
  allowedNets?: string[];
  // Set when the stored lock is unreadable: the token is refused until revoked.
  netLockError?: string;
};

export function useAPITokens() {
  return useQuery({
    queryKey: ["api-tokens"],
    queryFn: () => apiFetch<{ tokens: APIToken[] }>("/account/tokens"),
  });
}

export function useCreateAPIToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: {
      name: string;
      days: number;
      mfaRequired: boolean;
      allowedNets?: string[];
    }) =>
      apiFetch<{ token: string; meta: APIToken; note: string }>("/account/tokens", {
        method: "POST",
        body: JSON.stringify(body),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["api-tokens"] }),
  });
}

export function useRevokeAPIToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      apiFetch<{ ok: boolean }>(`/account/tokens/${encodeURIComponent(id)}`, {
        method: "DELETE",
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["api-tokens"] }),
  });
}

// --- My VPN devices ---

export type AccountPeer = {
  name: string;
  publicKey: string;
  allowedIps: string;
  address?: string;
  latestHandshake?: string;
  online: boolean;
};

export function useAccountPeers() {
  return useQuery({
    queryKey: ["account-peers"],
    queryFn: () =>
      apiFetch<{ peers: AccountPeer[]; unowned: AccountPeer[] }>("/account/peers"),
  });
}

export function usePeerOwnership() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ name, action }: { name: string; action: "claim" | "release" }) =>
      apiFetch<{ ok: boolean }>(`/account/peers/${action}`, {
        method: "POST",
        body: JSON.stringify({ name }),
      }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["account-peers"] }),
  });
}

// --- Testing a second factor ---
//
// Both check a factor without signing anything in. The point is the failure
// they prevent: finding out at the sign-in prompt, with no session and no way
// back in, that the codes stopped working or the passkey answers to a hostname
// this gateway no longer uses.

export type FactorTestResult = {
  ok: boolean;
  message: string;
  skewSeconds?: number;
  cloneWarning?: boolean;
  label?: string;
};

export function useTestTOTP() {
  return useMutation({
    mutationFn: (code: string) =>
      apiFetch<FactorTestResult>("/account/totp/test", {
        method: "POST",
        body: JSON.stringify({ code }),
      }),
  });
}

export function useTestPasskey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const begin = await apiFetch<PasskeyBegin>("/account/passkey/test/begin", {
        method: "POST",
      });
      const credential = await startAuthentication({
        optionsJSON: begin.options.publicKey,
      });
      return apiFetch<FactorTestResult>("/account/passkey/test/finish", {
        method: "POST",
        body: JSON.stringify({ ceremonyId: begin.ceremonyId, credential }),
      });
    },
    // A test asserts for real, so the stored signature counter moves and a
    // clone warning may appear: the list has to be re-read.
    onSuccess: () => qc.invalidateQueries({ queryKey: ["account", "factors"] }),
  });
}
