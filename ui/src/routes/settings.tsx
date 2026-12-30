import { useState, useEffect } from "react";
import { createFileRoute } from "@tanstack/react-router";
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  FormControl,
  InputLabel,
  MenuItem,
  Paper,
  Select,
  Snackbar,
  Switch,
  Tab,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  Tabs,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import RefreshIcon from "@mui/icons-material/Refresh";
import SaveIcon from "@mui/icons-material/Save";
import {
  useHAProxyConfigPreview,
  useHAProxyReload,
  useHAProxyWriteConfig,
  useCreateJoinToken,
  useHAStatus,
  useMFASettings,
  useMFAExceptionRevoke,
  useDisableAdminToken,
  useRotateAdminToken,
  useAdminTokenNets,
  useSetAdminTokenNets,
  useProjects,
  useSettings,
  useUpdateMFASettings,
} from "../api/hooks";
import type { HAFleetPeer } from "../api/types";
import { SystemHealthTab } from "../components/SystemHealthTab";
import UsersTab from "../components/UsersTab";
import { MFAExemptList } from "../components/vpn/MFAExemptList";
import PCITab from "../components/PCITab";
import { IPTablesTab } from "../components/IPTablesTab";
import NtfyCard from "../components/NtfyCard";
import { useBuildAgents } from "../api/buildHooks";
import { BuildAgentsSection, sourceOf } from "../components/model/BuildBits";
import { surface } from "../theme";
import { PageHeader } from "../components/PageHeader";

// --- Zone Tab ---

function HAProxyTab({
  running,
  configExists,
  version,
  enabled,
  httpPort,
  httpsPort,
}: {
  running: boolean;
  configExists: boolean;
  version: string;
  enabled: boolean;
  httpPort: number;
  httpsPort: number;
}) {
  const writeConfig = useHAProxyWriteConfig();
  const reload = useHAProxyReload();
  const configPreview = useHAProxyConfigPreview();
  const [snack, setSnack] = useState("");

  const handleWriteConfig = () => {
    writeConfig.mutate(undefined, {
      onSuccess: () => setSnack("Config written"),
    });
  };

  const handleReload = () => {
    reload.mutate(undefined, {
      onSuccess: () => setSnack("HAProxy reloaded"),
    });
  };

  return (
    <Box>
      <Typography variant="h6" sx={{ mb: 2 }}>
        HAProxy
      </Typography>

      <Paper sx={{ p: 2, mb: 2 }}>
        <Box
          sx={{
            display: "grid",
            gridTemplateColumns: { xs: "1fr", sm: "1fr 1fr 1fr" },
            gap: 2,
          }}
        >
          <Box>
            <Typography
              variant="caption"
              color="text.secondary"
              sx={{ textTransform: "uppercase", letterSpacing: 1 }}
            >
              Status
            </Typography>
            <Box
              sx={{ display: "flex", alignItems: "center", gap: 1, mt: 0.5 }}
            >
              <Box
                sx={{
                  width: 10,
                  height: 10,
                  borderRadius: "50%",
                  bgcolor: running ? "success.main" : "error.main",
                }}
              />
              <Typography variant="body2">
                {running ? "Running" : "Stopped"}
              </Typography>
            </Box>
          </Box>
          <Box>
            <Typography
              variant="caption"
              color="text.secondary"
              sx={{ textTransform: "uppercase", letterSpacing: 1 }}
            >
              Version
            </Typography>
            <Typography variant="body2" sx={{ mt: 0.5 }}>
              {version || "N/A"}
            </Typography>
          </Box>
          <Box>
            <Typography
              variant="caption"
              color="text.secondary"
              sx={{ textTransform: "uppercase", letterSpacing: 1 }}
            >
              Config
            </Typography>
            <Typography variant="body2" sx={{ mt: 0.5 }}>
              {configExists ? "Exists" : "Not found"}
              {enabled ? "" : " (disabled)"}
            </Typography>
          </Box>
        </Box>
        <Box sx={{ mt: 1 }}>
          <Typography
            variant="caption"
            color="text.secondary"
            sx={{ textTransform: "uppercase", letterSpacing: 1 }}
          >
            Ports
          </Typography>
          <Typography variant="body2" sx={{ mt: 0.5 }}>
            HTTP: {httpPort} / HTTPS: {httpsPort}
          </Typography>
        </Box>
      </Paper>

      <Box sx={{ display: "flex", gap: 1, mb: 2 }}>
        <Button
          variant="contained"
          size="small"
          startIcon={<SaveIcon />}
          onClick={handleWriteConfig}
          disabled={writeConfig.isPending}
        >
          Write Config
        </Button>
        <Button
          variant="outlined"
          size="small"
          startIcon={<RefreshIcon />}
          onClick={handleReload}
          disabled={reload.isPending}
        >
          Reload
        </Button>
        <Button
          variant="outlined"
          size="small"
          onClick={() => configPreview.refetch()}
          disabled={configPreview.isFetching}
        >
          Preview Config
        </Button>
      </Box>

      {writeConfig.isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {(writeConfig.error as Error).message}
        </Alert>
      )}
      {reload.isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {(reload.error as Error).message}
        </Alert>
      )}

      {configPreview.data && (
        <Paper sx={{ p: 2 }}>
          <Typography
            variant="caption"
            color="text.secondary"
            sx={{
              display: "block",
              mb: 1,
              textTransform: "uppercase",
              letterSpacing: 1,
            }}
          >
            Config Preview
          </Typography>
          <Box
            component="pre"
            sx={{
              fontFamily: "monospace",
              fontSize: "0.75rem",
              overflow: "auto",
              maxHeight: 500,
              whiteSpace: "pre-wrap",
              wordBreak: "break-all",
              m: 0,
            }}
          >
            {configPreview.data.config}
          </Box>
        </Paper>
      )}

      <Snackbar
        open={!!snack}
        autoHideDuration={3000}
        onClose={() => setSnack("")}
        message={snack}
      />
    </Box>
  );
}

// SSLTab removed — merged into System → Let's Encrypt card.
// (Zone/email/subzones annotations now render inline per cert;
// cert directories + global SSL enabled chip moved to the card header.)

// --- Health Checks Tab ---

// AddCheckDialog + ChecksTab removed — the main /checks sidebar page owns
// health check management end-to-end (CRUD + history graphs). Duplicating
// it on a Settings tab forced admins to keep two mental models of the
// same data.

// System tab now lives in components/SystemHealthTab.tsx — it grew from a
// static config readout into a full dashboard of per-component checks +
// inline fixers, and is too big to carry inline.

// --- HA Fleet Tab ---

function HAFleetTab() {
  const ha = useHAStatus();
  const createJoinToken = useCreateJoinToken();
  const [peerID, setPeerID] = useState("");
  const [topology, setTopology] = useState("same-subnet");
  const [remoteEndpoint, setRemoteEndpoint] = useState("");
  const [vpnRange, setVpnRange] = useState("");
  const [oneLiner, setOneLiner] = useState("");
  const [snack, setSnack] = useState("");

  return (
    <Box>
      {/* Current Fleet Status */}
      <Paper sx={{ p: 3, mb: 2 }}>
        <Typography variant="h6" gutterBottom>
          Fleet Status
        </Typography>
        {ha.isLoading ? (
          <CircularProgress size={20} />
        ) : ha.isError ? (
          <Alert severity="error">Failed to load fleet status</Alert>
        ) : (
          <>
            <Box sx={{ display: "flex", gap: 2, mb: 2 }}>
              <Chip
                label={`Peer ID: ${ha.data?.peerId || "(not set)"}`}
                variant="outlined"
              />
              <Chip
                label={ha.data?.configPrimary ? "Primary" : "Non-Primary"}
                color={ha.data?.configPrimary ? "success" : "default"}
              />
            </Box>
            {ha.data?.peers && ha.data.peers.length > 0 ? (
              <TableContainer>
                <Table size="small">
                  <TableHead>
                    <TableRow>
                      <TableCell>Peer ID</TableCell>
                      <TableCell>Address</TableCell>
                      <TableCell>Role</TableCell>
                      <TableCell>Status</TableCell>
                      <TableCell>IPTables</TableCell>
                    </TableRow>
                  </TableHead>
                  <TableBody>
                    {ha.data.peers.map((peer: HAFleetPeer) => {
                      const sum = peer.iptables_summary;
                      const hasDrift =
                        !!sum && (sum.stale > 0 || sum.unknown > 0);
                      return (
                        <TableRow key={peer.id}>
                          <TableCell>{peer.id}</TableCell>
                          <TableCell sx={{ fontFamily: "monospace" }}>
                            {peer.wgAddr}
                          </TableCell>
                          <TableCell>
                            {peer.primary ? (
                              <Chip
                                label="Primary"
                                size="small"
                                color="success"
                              />
                            ) : (
                              <Chip label="Spare" size="small" />
                            )}
                          </TableCell>
                          <TableCell>
                            <Chip
                              label={peer.online ? "Online" : "Offline"}
                              size="small"
                              color={peer.online ? "success" : "error"}
                              variant="outlined"
                            />
                            {peer.lastSyncErr && (
                              <Typography
                                variant="caption"
                                color="error"
                                sx={{ ml: 1 }}
                              >
                                {peer.lastSyncErr}
                              </Typography>
                            )}
                          </TableCell>
                          <TableCell>
                            {!sum ? (
                              <Typography
                                variant="caption"
                                color="text.secondary"
                              >
                                —
                              </Typography>
                            ) : hasDrift ? (
                              <Tooltip
                                title={
                                  `stale=${sum.stale} unknown=${sum.unknown} — ` +
                                  "open IPTables tab on this peer to review (bless is per-host, local only)"
                                }
                              >
                                <Chip
                                  size="small"
                                  color="warning"
                                  label={`stale ${sum.stale} · unknown ${sum.unknown}`}
                                />
                              </Tooltip>
                            ) : (
                              <Tooltip
                                title={`expected=${sum.expected} blessed=${sum.blessed}`}
                              >
                                <Chip
                                  size="small"
                                  color="success"
                                  variant="outlined"
                                  label="Clean"
                                />
                              </Tooltip>
                            )}
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </TableContainer>
            ) : (
              <Typography variant="body2" color="text.secondary">
                No fleet peers configured. This instance is running standalone.
              </Typography>
            )}
          </>
        )}
      </Paper>

      {/* Add Peer */}
      <Paper sx={{ p: 3, mb: 2 }}>
        <Typography variant="h6" gutterBottom>
          Add Fleet Peer
        </Typography>
        <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
          Generate a one-liner join script to run on the new instance. It will
          download the binary, configure WireGuard, and join the fleet
          automatically.
        </Typography>

        <Box sx={{ display: "flex", flexDirection: "column", gap: 2 }}>
          <TextField
            label="Peer ID"
            value={peerID}
            onChange={(e) => setPeerID(e.target.value)}
            placeholder="e.g. hz2"
            size="small"
            sx={{ maxWidth: 300 }}
          />
          <Box>
            <Typography variant="subtitle2" sx={{ mb: 0.5 }}>
              Topology
            </Typography>
            <Select
              value={topology}
              onChange={(e) => setTopology(e.target.value)}
              size="small"
              sx={{ minWidth: 200 }}
            >
              <MenuItem value="same-subnet">
                Same Subnet (LAN / Docker bridge)
              </MenuItem>
              <MenuItem value="site-to-site">
                Site-to-Site (WireGuard tunnel)
              </MenuItem>
            </Select>
          </Box>

          {topology === "site-to-site" && (
            <>
              <TextField
                label="Remote Endpoint (for S2S tunnel)"
                value={remoteEndpoint}
                onChange={(e) => setRemoteEndpoint(e.target.value)}
                placeholder="e.g. remote-host.example.com:51830"
                size="small"
                sx={{ maxWidth: 400 }}
                helperText="Public IP/hostname of the new instance for the S2S tunnel"
              />
              <TextField
                label="VPN Range (for new site)"
                value={vpnRange}
                onChange={(e) => setVpnRange(e.target.value)}
                placeholder="e.g. 10.0.2.0/24"
                size="small"
                sx={{ maxWidth: 300 }}
                helperText="Must not overlap with existing VPN ranges"
              />
            </>
          )}

          <Button
            variant="contained"
            disabled={
              !peerID ||
              createJoinToken.isPending ||
              (topology === "site-to-site" && !vpnRange)
            }
            onClick={() => {
              createJoinToken.mutate(
                {
                  peerId: peerID.trim(),
                  topology,
                  remoteEndpoint: remoteEndpoint.trim(),
                  vpnRange: vpnRange.trim(),
                },
                {
                  onSuccess: (data) => {
                    setOneLiner(data.oneLiner);
                    setSnack("Join token created");
                  },
                  onError: (err) =>
                    setSnack(
                      err instanceof Error
                        ? err.message
                        : "Failed to create token",
                    ),
                },
              );
            }}
            sx={{ alignSelf: "flex-start" }}
          >
            {createJoinToken.isPending
              ? "Generating..."
              : "Generate Join Command"}
          </Button>
        </Box>

        {oneLiner && (
          <Box sx={{ mt: 3 }}>
            <Typography variant="subtitle2" sx={{ mb: 1 }}>
              Run this on the new instance (as root):
            </Typography>
            <Paper
              sx={{
                p: 2,
                bgcolor: surface.code,
                color: "text.primary",
                fontFamily: "monospace",
                fontSize: "0.85rem",
                wordBreak: "break-all",
                position: "relative",
              }}
            >
              {oneLiner}
              <Button
                size="small"
                sx={{ position: "absolute", top: 4, right: 4 }}
                onClick={() => {
                  navigator.clipboard.writeText(oneLiner);
                  setSnack("Copied to clipboard");
                }}
              >
                Copy
              </Button>
            </Paper>
            <Alert severity="info" sx={{ mt: 1 }}>
              This token expires in 1 hour. The script will download the binary,
              set up WireGuard, create the config, install the systemd service,
              and report back to this instance.
            </Alert>
          </Box>
        )}
      </Paper>

      <Snackbar
        open={!!snack}
        autoHideDuration={3000}
        onClose={() => setSnack("")}
        message={snack}
      />
    </Box>
  );
}

// --- VPN MFA Tab ---

const ALL_DURATIONS = ["2h", "4h", "8h", "forever"];

// Admin access. Lives on the System tab for now; it belongs on Settings →
// Users once that exists, alongside accounts, rotation and idle timeout.
function AdminAccessSection({ vpnAdmins }: { vpnAdmins?: string[] }) {
  const disable = useDisableAdminToken();
  const [err, setErr] = useState("");
  const [done, setDone] = useState("");
  const admins = vpnAdmins ?? [];

  return (
    <Paper sx={{ p: 3, mt: 2 }}>
      <Typography variant="h6" gutterBottom>
        Admin access
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
        The admin token is a single shared credential: every action it takes is
        attributable to whoever holds it and nothing finer. With VPN admin peers
        configured you have a better way in, and the token can be switched off.
      </Typography>
      <Alert severity="warning" sx={{ mb: 2 }}>
        <strong>This cannot be undone from the UI.</strong> Re-enabling requires
        console access: restart hz with <code>-enable-admin-token</code>. That
        is deliberate — a remote re-enable is exactly what someone holding a
        stolen token would use. Disabling also signs out sessions the token
        created.
      </Alert>
      <Typography variant="body2" sx={{ mb: 2 }}>
        VPN admins who would keep access:{" "}
        {admins.length > 0 ? (
          admins.map((a) => (
            <Chip key={a} label={a} size="small" sx={{ mr: 0.5 }} />
          ))
        ) : (
          <strong>none — you would be left with console recovery only</strong>
        )}
      </Typography>
      {done && (
        <Alert severity="success" sx={{ mb: 2 }}>
          {done}
        </Alert>
      )}
      {err && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {err}
        </Alert>
      )}
      <Button
        variant="outlined"
        color="warning"
        disabled={disable.isPending}
        onClick={() => {
          setErr("");
          if (
            !window.confirm(
              "Disable the shared admin token? Re-enabling needs console access to this machine.",
            )
          )
            return;
          disable.mutate(
            {},
            {
              onSuccess: (r) => setDone(r.recovery),
              onError: (e) =>
                setErr(e instanceof Error ? e.message : "Could not disable"),
            },
          );
        }}
      >
        {disable.isPending ? "Disabling..." : "Disable admin token"}
      </Button>
      <AdminTokenLock />
      <RotateAdminToken />
    </Paper>
  );
}

/**
 * Lock the shared admin token to networks. From anywhere else it is refused
 * (sign-in, sessions it signed, MCP, backups); inside them it may rotate
 * itself. Changing the lock needs your own account and its current code.
 */
function AdminTokenLock() {
  const lock = useAdminTokenNets();
  const save = useSetAdminTokenNets();
  const [nets, setNets] = useState("");
  const [code, setCode] = useState("");
  const current = lock.data?.nets ?? [];
  const submit = (list: string[]) =>
    save.mutate({ nets: list, code: code.trim() }, { onSettled: () => setCode("") });
  return (
    <Box data-admin-token-lock sx={{ mt: 3, pt: 3, borderTop: 1, borderColor: "divider" }}>
      <Typography variant="subtitle1" sx={{ fontWeight: 600 }}>
        Lock the admin token to networks
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 2, maxWidth: "72ch" }}>
        From any other address the token is refused: sign-in, browsers already signed in
        with it, MCP and backup downloads. Inside these networks it may also rotate itself
        (<code>hz admin-token rotate</code>, no code). Include <code>127.0.0.1</code> if
        tools on this machine use it.
      </Typography>
      {lock.data?.error ? (
        <Alert severity="error" sx={{ mb: 2 }} data-lock-state="unreadable">
          The stored lock is unreadable, so the token is refused everywhere: {lock.data.error}
        </Alert>
      ) : current.length > 0 ? (
        <Alert severity="info" sx={{ mb: 2 }} data-lock-state="locked">
          Locked to <strong>{current.join(", ")}</strong>.
        </Alert>
      ) : (
        lock.data && (
          <Alert severity="warning" sx={{ mb: 2 }} data-lock-state="none">
            No lock: the token works from anywhere that reaches hz, and cannot rotate itself.
          </Alert>
        )
      )}
      <Box
        component="form"
        onSubmit={(e) => {
          e.preventDefault();
          submit(nets.split(/[\s,]+/).filter(Boolean));
        }}
        sx={{ display: "flex", gap: 1, flexWrap: "wrap", alignItems: "flex-start" }}
      >
        <TextField
          size="small"
          label="Networks"
          placeholder="192.168.1.0/24, 10.0.0.5"
          value={nets}
          onChange={(e) => setNets(e.target.value)}
          sx={{ flex: "1 1 16rem", minWidth: 0 }}
        />
        <TextField
          size="small"
          label="Your code"
          value={code}
          onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
          slotProps={{ htmlInput: { inputMode: "numeric", autoComplete: "one-time-code", "aria-label": "Your code for the lock" } }}
          sx={{ width: { xs: "100%", sm: "10rem" } }}
        />
        <Button
          type="submit"
          variant="contained"
          disabled={code.trim().length !== 6 || nets.trim() === "" || save.isPending}
          sx={{ width: { xs: "100%", sm: "auto" } }}
        >
          {current.length > 0 ? "Replace lock" : "Lock"}
        </Button>
        {current.length > 0 && (
          <Button
            variant="outlined"
            color="warning"
            disabled={code.trim().length !== 6 || save.isPending}
            onClick={() => submit([])}
            sx={{ width: { xs: "100%", sm: "auto" } }}
          >
            Remove lock
          </Button>
        )}
        {save.isError && (
          <Alert severity="error" sx={{ width: "100%" }}>
            {save.error instanceof Error ? save.error.message : "Could not change the lock"}
          </Alert>
        )}
      </Box>
    </Box>
  );
}

/**
 * Replace the shared admin token. Needs your own account and its current
 * code, or the shared token itself from inside its network lock: without a
 * lock it cannot rotate itself, or whoever holds a leaked one could lock you
 * out. The new token is shown here once and kept nowhere in the page.
 */
function RotateAdminToken() {
  const rotate = useRotateAdminToken();
  const selfRotate = useAdminTokenNets().data?.selfRotate ?? false;
  const [code, setCode] = useState("");
  const [copied, setCopied] = useState(false);
  const fresh = rotate.data;
  return (
    <Box data-rotate-admin-token sx={{ mt: 3, pt: 3, borderTop: 1, borderColor: "divider" }}>
      <Typography variant="subtitle1" sx={{ fontWeight: 600 }}>
        Rotate the admin token
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 2, maxWidth: "72ch" }}>
        A new token replaces the old one at once. The old one stops working, every
        browser signed in with it is signed out, and anything that holds it (your
        password manager, <code>~/.hz_config</code>, MCP clients) needs the new one.
        Your account and personal tokens are not affected.
        {selfRotate && (
          <> Signed in with the shared token from inside its lock? Leave the code empty.</>
        )}
      </Typography>
      {fresh ? (
        <Alert severity="success" data-rotated sx={{ "& .MuiAlert-message": { minWidth: 0, flex: 1 } }}>
          <Typography variant="body2" sx={{ mb: 1 }}>
            <strong>Rotated.</strong> This is the only time hz shows the new token:
          </Typography>
          <Box
            component="code"
            sx={{ display: "block", p: 1, mb: 1, bgcolor: surface.code, borderRadius: 1, overflowWrap: "anywhere", fontSize: "0.85rem" }}
          >
            {fresh.token}
          </Box>
          <Button
            size="small"
            variant="outlined"
            onClick={() => {
              void navigator.clipboard?.writeText(fresh.token).then(() => setCopied(true));
            }}
          >
            {copied ? "Copied" : "Copy"}
          </Button>
          <Typography variant="body2" sx={{ mt: 1.5 }}>
            Update:
          </Typography>
          <ul style={{ margin: "0.25rem 0 0", paddingLeft: "1.25rem" }}>
            {fresh.update.map((u) => (
              <li key={u}>
                <Typography variant="body2">{u}</Typography>
              </li>
            ))}
          </ul>
          {fresh.disabled && (
            <Typography variant="body2" sx={{ mt: 1 }}>
              The shared token is disabled, so this one works only after a console{" "}
              <code>-enable-admin-token</code>.
            </Typography>
          )}
        </Alert>
      ) : (
        <Box
          component="form"
          onSubmit={(e) => {
            e.preventDefault();
            rotate.mutate(code.trim(), { onSettled: () => setCode("") });
          }}
          sx={{ display: "flex", gap: 1, flexWrap: "wrap", alignItems: "flex-start" }}
        >
          <TextField
            size="small"
            label="Your code"
            value={code}
            onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            slotProps={{ htmlInput: { inputMode: "numeric", autoComplete: "one-time-code", "aria-label": "Your code" } }}
            sx={{ width: { xs: "100%", sm: "12rem" } }}
          />
          <Button
            type="submit"
            variant="contained"
            color="warning"
            disabled={(code.trim().length !== 6 && !(selfRotate && code === "")) || rotate.isPending}
            sx={{ width: { xs: "100%", sm: "auto" } }}
          >
            {rotate.isPending ? "Rotating…" : "Rotate admin token"}
          </Button>
          {rotate.isError && (
            <Alert severity="error" sx={{ width: "100%" }}>
              {rotate.error instanceof Error ? rotate.error.message : "Could not rotate"}
            </Alert>
          )}
        </Box>
      )}
    </Box>
  );
}

function VPNMFATab() {
  const mfa = useMFASettings();
  const updateMFA = useUpdateMFASettings();
  const revokeException = useMFAExceptionRevoke();
  const [snack, setSnack] = useState("");
  const [scopeError, setScopeError] = useState("");

  if (mfa.isLoading) return <CircularProgress />;
  if (mfa.isError)
    return <Alert severity="error">Failed to load MFA settings</Alert>;

  const enabled = mfa.data?.enabled ?? false;
  const durations = mfa.data?.durations ?? [];

  return (
    <Box>
      <Paper sx={{ p: 3, mb: 2 }}>
        <Typography variant="h6" gutterBottom>
          VPN Multi-Factor Authentication
        </Typography>
        <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
          When enabled, VPN peers are jailed to only reach the Horizon portal
          until they verify with a TOTP code from their authenticator app. VPN
          admins bypass MFA.
        </Typography>
        <Alert severity="info" sx={{ mb: 2 }}>
          The jail is enforced twice: iptables confines a jailed peer to this
          host&apos;s HAProxy ports, Horizon&apos;s own port and DNS, and
          HAProxy then redirects any request that isn&apos;t for the portal.
          Reaching the portal through HAProxy needs a <strong>Kiosk URL</strong>{" "}
          whose host routes to a <code>proxy.self</code> service — otherwise
          jailed peers get a 403 and must use{" "}
          <code>http://&lt;vpn-server-ip&gt;:&lt;horizon-port&gt;</code>{" "}
          directly.
        </Alert>
        <Box
          sx={{
            mb: 3,
            p: 2,
            border: 1,
            borderColor: "divider",
            borderRadius: 1,
          }}
        >
          <Typography variant="subtitle2" gutterBottom>
            Enforcement scope
          </Typography>
          <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
            <strong>Admins exempt</strong> lets anyone in{" "}
            <code>vpn_admins</code> bypass the jail permanently, so an operator
            can&apos;t lock themselves out. <strong>All peers</strong> removes
            that bypass — required by PCI DSS 8.5.1, which allows no standing
            exemption for any user. The only way out then is a time-limited
            exception, listed below.
          </Typography>
          <FormControl fullWidth sx={{ mb: 2 }}>
            <InputLabel>Scope</InputLabel>
            <Select
              value={mfa.data?.scope ?? "admins-exempt"}
              label="Scope"
              onChange={(e) => {
                setScopeError("");
                updateMFA.mutate(
                  {
                    enabled,
                    durations: durations.length > 0 ? durations : ALL_DURATIONS,
                    scope: e.target.value,
                  },
                  {
                    onSuccess: () => setSnack(`Scope set to ${e.target.value}`),
                    // 409 means admins would be stranded — surface the names
                    // rather than a generic failure, and make forcing explicit.
                    onError: (err) =>
                      setScopeError(
                        err instanceof Error
                          ? err.message
                          : "Could not change scope",
                      ),
                  },
                );
              }}
            >
              <MenuItem value="admins-exempt">Admins exempt (default)</MenuItem>
              <MenuItem value="all">All peers, including admins</MenuItem>
            </Select>
          </FormControl>

          <InactivityTimeoutField />
          {scopeError && (
            <Alert
              severity="warning"
              sx={{ mb: 2 }}
              action={
                <Button
                  size="small"
                  color="inherit"
                  onClick={() => {
                    setScopeError("");
                    updateMFA.mutate(
                      {
                        enabled,
                        durations:
                          durations.length > 0 ? durations : ALL_DURATIONS,
                        scope: "all",
                        force: true,
                      },
                      {
                        onSuccess: () => setSnack("Scope set to all (forced)"),
                      },
                    );
                  }}
                >
                  FORCE
                </Button>
              }
            >
              {scopeError}
            </Alert>
          )}
          {(mfa.data?.exceptions ?? []).length > 0 ? (
            <>
              <Typography variant="subtitle2" sx={{ mt: 2, mb: 1 }}>
                Active exceptions
              </Typography>
              {(mfa.data?.exceptions ?? []).map((ex) => (
                <Box
                  key={ex.name}
                  sx={{ display: "flex", alignItems: "center", gap: 2, mb: 1 }}
                >
                  <Typography variant="body2" sx={{ flex: 1 }}>
                    <strong>{ex.name}</strong> — {ex.reason}
                    <br />
                    <Typography variant="caption" color="text.secondary">
                      expires {new Date(ex.expires).toLocaleString()}
                      {ex.grantedBy ? ` · granted by ${ex.grantedBy}` : ""}
                    </Typography>
                  </Typography>
                  <Button
                    size="small"
                    color="warning"
                    onClick={() =>
                      revokeException.mutate(ex.name, {
                        onSuccess: () =>
                          setSnack(`Exception revoked for ${ex.name}`),
                      })
                    }
                  >
                    Revoke
                  </Button>
                </Box>
              ))}
            </>
          ) : (
            <Typography variant="caption" color="text.secondary">
              No active exceptions. Grant one with{" "}
              <code>POST /api/v1/mfa/exception</code> (name, duration, reason).
            </Typography>
          )}
          {mfa.data?.enabled && (
            <MFAExemptList exempt={mfa.data.exempt ?? []} inactive={mfa.data.infraInactive ?? []} />
          )}
        </Box>
        <Alert severity="warning" sx={{ mb: 2 }}>
          <strong>Full-tunnel peers cannot use phone-scanned passkeys.</strong>{" "}
          Cross-device passkeys relay through an internet service, and a jailed
          full-tunnel peer has no internet — only the portal. Those users need
          an authenticator code, a passkey built into the device they browse
          from, or a USB security key. Peers on <code>lan-access</code> or{" "}
          <code>vpn-only</code> are unaffected, since their normal traffic never
          enters the tunnel. The portal warns affected peers directly.
        </Alert>
        <Box sx={{ display: "flex", alignItems: "center", gap: 2, mb: 2 }}>
          <Typography>MFA Enabled</Typography>
          <Switch
            checked={enabled}
            onChange={(_, checked) =>
              updateMFA.mutate(
                {
                  enabled: checked,
                  durations: durations.length > 0 ? durations : ALL_DURATIONS,
                },
                {
                  onSuccess: () =>
                    setSnack(checked ? "MFA enabled" : "MFA disabled"),
                },
              )
            }
          />
        </Box>
        {enabled && (
          <>
            <Typography variant="subtitle2" sx={{ mb: 1 }}>
              Allowed Session Durations
            </Typography>
            <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap" }}>
              {ALL_DURATIONS.map((d) => {
                const active = durations.includes(d);
                // Scope "all" drops a permanent session (config.MFADurations).
                const off = d === "forever" && mfa.data?.scope === "all";
                return (
                  <Chip
                    key={d}
                    disabled={off}
                    label={
                      d === "forever"
                        ? off
                          ? "Permanent (not under scope all)"
                          : "Permanent"
                        : d
                    }
                    color={active ? "primary" : "default"}
                    variant={active ? "filled" : "outlined"}
                    onClick={() => {
                      const next = active
                        ? durations.filter((x: string) => x !== d)
                        : [...durations, d];
                      if (next.length === 0) return; // must have at least one
                      updateMFA.mutate(
                        { enabled, durations: next },
                        { onSuccess: () => setSnack("Durations updated") },
                      );
                    }}
                    sx={{ cursor: "pointer" }}
                  />
                );
              })}
            </Box>
          </>
        )}
      </Paper>
      <Snackbar
        open={!!snack}
        autoHideDuration={3000}
        onClose={() => setSnack("")}
        message={snack}
      />
    </Box>
  );
}

// --- hz CLI Tab ---

function CodeBlock({ text, onCopy }: { text: string; onCopy: () => void }) {
  return (
    <Paper
      sx={{
        p: 2,
        pr: 8,
        bgcolor: surface.code,
        color: "text.primary",
        fontFamily: "monospace",
        fontSize: "0.85rem",
        wordBreak: "break-all",
        whiteSpace: "pre-wrap",
        position: "relative",
      }}
    >
      {text}
      <Button
        size="small"
        sx={{ position: "absolute", top: 4, right: 4 }}
        onClick={() => {
          navigator.clipboard.writeText(text);
          onCopy();
        }}
      >
        Copy
      </Button>
    </Paper>
  );
}

// Re-jail a peer that has gone quiet, without waiting for its session to run
// out. Off by default: shortening a session someone was already granted is a
// change to how the VPN feels, not a default worth assuming.
function InactivityTimeoutField() {
  const mfa = useMFASettings();
  const updateMFA = useUpdateMFASettings();
  const [value, setValue] = useState<string>("");
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);

  const current = mfa.data?.inactivityMinutes ?? 0;
  const floor = mfa.data?.inactivityFloor ?? 5;

  useEffect(() => {
    setValue(String(current));
  }, [current]);

  const submit = () => {
    setError("");
    setSaved(false);
    updateMFA.mutate(
      {
        enabled: mfa.data?.enabled ?? false,
        durations: mfa.data?.durations ?? [],
        inactivityMinutes: Number(value),
      },
      {
        onSuccess: () => setSaved(true),
        onError: (err) =>
          setError(err instanceof Error ? err.message : "Could not save"),
      },
    );
  };

  return (
    <Box sx={{ mb: 2 }}>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>
        <strong>Inactivity timeout</strong> re-jails a peer that stops using the
        tunnel, so a session does not stay open on an unattended laptop for its
        full duration. 0 turns it off. Minimum {floor} minutes: WireGuard only
        handshakes on traffic or rekey, so a shorter window would re-jail people
        whose tunnel is healthy and merely idle.
      </Typography>
      <Box sx={{ display: "flex", gap: 1, alignItems: "flex-start" }}>
        <TextField
          type="number"
          size="small"
          label="Minutes idle before re-jailing"
          value={value}
          onChange={(e) => setValue(e.target.value)}
          sx={{ maxWidth: 260 }}
        />
        <Button
          variant="outlined"
          disabled={updateMFA.isPending || Number(value) === current}
          onClick={submit}
          sx={{ mt: 0.25 }}
        >
          {updateMFA.isPending ? "Saving..." : "Save"}
        </Button>
      </Box>
      {error && (
        <Alert severity="error" sx={{ mt: 1 }}>
          {error}
        </Alert>
      )}
      {saved && !error && (
        <Alert severity="success" sx={{ mt: 1 }}>
          {Number(value) === 0
            ? "Inactivity re-jailing is off."
            : `Peers idle for ${value} minutes will be re-jailed.`}
        </Alert>
      )}
    </Box>
  );
}

function HzCliTab() {
  const [snack, setSnack] = useState("");
  const base = window.location.origin;
  const install = `curl -fsSL ${base}/admin/hz/install | HZ_HOST=${base} HZ_TOKEN=<admin-token> bash`;
  // The binary download needs a grant, so even the "binary only" form
  // carries the token now — it authorises the download, not just the config
  // file it would otherwise write.
  const installBinOnly = `curl -fsSL ${base}/admin/hz/install | HZ_TOKEN=<admin-token> bash`;

  return (
    <Box>
      <Paper sx={{ p: 3 }}>
        <Typography variant="h6" sx={{ mb: 1 }}>
          hz operator CLI
        </Typography>
        <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
          Manage this instance from your workstation — list/create/edit/delete
          services, trigger a global sync, or scaffold a new service with{" "}
          <code>hz setup</code>. Authenticates with the admin token (distinct
          from the per-service tokens in the Integration panel).
        </Typography>

        <Typography variant="subtitle2" sx={{ mb: 1 }}>
          Install &amp; configure (detects OS/arch, writes ~/.hz_config):
        </Typography>
        <CodeBlock
          text={install}
          onCopy={() => setSnack("Copied install command")}
        />
        <Alert severity="info" sx={{ mt: 1, mb: 3 }}>
          Replace <code>&lt;admin-token&gt;</code> with the admin token you log
          in with. Installs <code>hz</code> to <code>/usr/local/bin</code> (or{" "}
          <code>~/.local/bin</code>) and writes <code>~/.hz_config</code>.
          Binaries are served by this instance — no internet needed. Linux
          amd64/arm64/armv7 only; elsewhere build from source with{" "}
          <code>make build-hz</code>.
        </Alert>

        <Typography variant="subtitle2" sx={{ mb: 1 }}>
          Binary only (configure ~/.hz_config yourself) — the token still
          authorises the download:
        </Typography>
        <CodeBlock
          text={installBinOnly}
          onCopy={() => setSnack("Copied install command")}
        />

        <Typography variant="subtitle2" sx={{ mt: 3, mb: 1 }}>
          Then:
        </Typography>
        <CodeBlock
          text={[
            "hz service list                 # all services",
            "hz setup                        # create a service (interactive)",
            "hz sync --wait                  # publish config changes",
            "hz schema service               # request schema",
          ].join("\n")}
          onCopy={() => setSnack("Copied")}
        />
      </Paper>

      <Snackbar
        open={!!snack}
        autoHideDuration={3000}
        onClose={() => setSnack("")}
        message={snack}
      />
    </Box>
  );
}

// --- Main Settings Page ---

/**
 * `?tab=ha-fleet` opens the HA Fleet tab, so /instances' [Add instance] lands
 * on the join flow instead of rebuilding it. Only that tab is addressable;
 * anything else opens System, as before.
 */
export interface SettingsSearch {
  tab?: "ha-fleet" | "build-agents";
}

const HA_FLEET_TAB = 3;
const BUILD_AGENTS_TAB = 8;

/** The build agents: which tokens may start builds, one project each. Not machines. */
function BuildAgentsTab() {
  const agents = useBuildAgents();
  const projects = useProjects();
  return <BuildAgentsSection source={sourceOf(agents)} projects={(projects.data ?? []).map((p) => p.name)} />;
}

function SettingsPage() {
  const { data, isLoading, error } = useSettings();
  const search = Route.useSearch();
  const [tab, setTab] = useState(
    search.tab === "ha-fleet" ? HA_FLEET_TAB : search.tab === "build-agents" ? BUILD_AGENTS_TAB : 0,
  );

  if (isLoading) {
    return (
      <Box sx={{ display: "flex", justifyContent: "center", pt: 8 }}>
        <CircularProgress />
      </Box>
    );
  }

  if (error) {
    return (
      <Alert severity="error">Failed to load settings: {error.message}</Alert>
    );
  }

  if (!data) return null;

  return (
    <Box>
      <PageHeader title="Settings" />

      <Tabs
        value={tab}
        onChange={(_, v) => setTab(v)}
        variant="scrollable"
        scrollButtons="auto"
        sx={{ mb: 3, borderBottom: 1, borderColor: "divider" }}
      >
        <Tab label="System" />
        <Tab label="HAProxy" />
        <Tab label="VPN MFA" />
        <Tab label="HA Fleet" />
        <Tab label="IPTables" />
        <Tab label="Users" />
        <Tab label="PCI" />
        <Tab label="hz CLI" />
        <Tab label="Build agents" />
      </Tabs>

      {tab === 0 && (
        <SystemHealthTab
          publicIP={data.config.publicIP}
          publicIPOverride={data.config.publicIPOverride}
          publicIPLastChecked={data.config.publicIPLastChecked}
          publicIPStale={data.config.publicIPStale}
          publicIPMaxAge={data.config.publicIPMaxAge}
          localInterface={data.config.localInterface}
          dnsmasqEnabled={data.config.dnsmasqEnabled}
          vpnAdmins={data.config.vpnAdmins}
          sslEnabled={data.ssl.enabled}
          certDir={data.ssl.certDir}
          haproxyCertDir={data.ssl.haproxyCertDir}
          zones={data.zones}
        />
      )}
      {tab === 0 && <NtfyCard />}
      {tab === 0 && <AdminAccessSection vpnAdmins={data.config.vpnAdmins} />}
      {tab === 1 && (
        <HAProxyTab
          running={data.haproxy.running}
          configExists={data.haproxy.configExists}
          version={data.haproxy.version}
          enabled={data.haproxy.enabled}
          httpPort={data.haproxy.httpPort}
          httpsPort={data.haproxy.httpsPort}
        />
      )}
      {tab === 2 && <VPNMFATab />}
      {tab === HA_FLEET_TAB && <HAFleetTab />}
      {tab === 4 && <IPTablesTab />}
      {tab === 5 && <UsersTab />}
      {tab === 6 && <PCITab />}
      {tab === 7 && <HzCliTab />}
      {tab === BUILD_AGENTS_TAB && <BuildAgentsTab />}
    </Box>
  );
}

export const Route = createFileRoute("/settings")({
  component: SettingsPage,
  validateSearch: (search: Record<string, unknown>): SettingsSearch =>
    search.tab === "ha-fleet"
      ? { tab: "ha-fleet" }
      : search.tab === "build-agents" || search.tab === "builders" // builders: the old link
        ? { tab: "build-agents" }
        : {},
});
