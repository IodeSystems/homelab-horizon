import { createFileRoute } from "@tanstack/react-router";
import { useMemo, useState, type ReactNode } from "react";
import {
  Alert,
  Box,
  Button,
  Checkbox,
  Chip,
  CircularProgress,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  FormControl,
  FormControlLabel,
  FormHelperText,
  IconButton,
  InputLabel,
  MenuItem,
  Paper,
  Select,
  Snackbar,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  TextField,
  Tooltip,
  Typography,
  useMediaQuery,
  useTheme,
} from "@mui/material";
import {
  Add as AddIcon,
  ContentCopy as CopyIcon,
  Delete as DeleteIcon,
  Download as DownloadIcon,
  Edit as EditIcon,
  Link as LinkIcon,
  Refresh as RefreshIcon,
  VpnKey as VpnKeyIcon,
  Warning as WarningIcon,
} from "@mui/icons-material";
import {
  useAddPeer,
  useCreateInvite,
  useDeleteInvite,
  useDeletePeer,
  useEditPeer,
  usePeerTag,
  useMFAForever,
  usePeerDestinations,
  useGetPeerConfig,
  useInvites,
  useMFAGrantSession,
  useMFAReset,
  useMFARevokeSession,
  useMFASettings,
  useProjects,
  useRekeyPeer,
  useReloadWG,
  useSetPeerProfile,
  useToggleAdmin,
  useVPNPeers,
} from "../api/hooks";
import type { AddPeerResponse, RekeyPeerResponse, VPNPeer } from "../api/types";
import { buildProjectIndex } from "../components/model/projectRoutes.ts";
import { PROJECT_COLUMN_LABEL } from "../components/model/ProjectBits";
import { LocationCell } from "../components/model/ProjectBits";
import { InvitesSection } from "../components/invite/InvitesSection";
import { surface } from "../theme";
import { PageHeader } from "../components/PageHeader";

function StatusDot({ active }: { active: boolean }) {
  return (
    <Box
      component="span"
      sx={{
        display: "inline-block",
        width: 10,
        height: 10,
        borderRadius: "50%",
        bgcolor: active ? "success.main" : "text.secondary",
        opacity: active ? 1 : 0.4,
        mr: 1,
      }}
    />
  );
}

/**
 * The routing profiles, each with the one line that says what it reaches.
 * `upstream` is a nested hz's client (plan/plan.md Tier 1b, N1b): the parent
 * hz's API port on the gateway's WG address and nothing else
 * (`internal/iptables/rules.go` upstreamRules). It is offered here so an
 * existing client can be seen and chosen, but the usual way in is "Declare a
 * nested instance", which creates and links one.
 */
export const PEER_PROFILES: { value: string; label: string; line: string }[] = [
  { value: "lan-access", label: "LAN Access (VPN + LAN)", line: "Other VPN clients and the LAN." },
  { value: "full-tunnel", label: "Full Tunnel (all traffic)", line: "Everything, the internet included, through the gateway." },
  { value: "vpn-only", label: "VPN Only (restricted)", line: "Other VPN clients only." },
  { value: "upstream", label: "Upstream (parent hz API only)", line: "Only the parent hz's API. For a nested hz." },
];

/** A peer that never completed a handshake has no endpoint, handshake or
 * transfer: hz omits them (omitempty). That is a state, not a blank (#2). */
export const NEVER_CONNECTED = "never connected";

/** The cycle the table's profile chip steps through. `upstream` is not in it:
 * one click must never widen a nested hz's client to the LAN, and the server
 * refuses that while the client is linked anyway. */
const CYCLE_PROFILES = ["lan-access", "full-tunnel", "vpn-only"];

/** The profile select with the chosen profile's line under it — apart from
 * the dialogs so a render check can draw it (a Dialog renders nothing under
 * SSR). */
export function PeerProfileSelect({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const line = PEER_PROFILES.find((p) => p.value === value)?.line ?? "";
  return (
    <FormControl fullWidth margin="normal">
      <InputLabel>Routing Profile</InputLabel>
      <Select value={value} label="Routing Profile" onChange={(e) => onChange(e.target.value)}>
        {PEER_PROFILES.map((p) => (
          <MenuItem key={p.value} value={p.value}>
            {p.label}
          </MenuItem>
        ))}
      </Select>
      <FormHelperText data-profile-line>{line}</FormHelperText>
    </FormControl>
  );
}

/**
 * Add a VPN client. Reused from both `/vpn` (no `project`: a select offers
 * every declared project, defaulting to global) and a project's own tab
 * (`project` fixed — the same pattern `AddServiceDialog` uses in
 * `services.tsx`: no select, the title names where it lands).
 */
export function AddPeerDialog({
  open,
  onClose,
  onResult,
  project,
}: {
  open: boolean;
  onClose: () => void;
  onResult: (result: AddPeerResponse, name: string) => void;
  /** Fixed to one project when given. Omit to show the project select. */
  project?: string;
}) {
  const fixedProject = project;
  const [name, setName] = useState("");
  const [extraIPs, setExtraIPs] = useState("");
  const [profile, setProfile] = useState("lan-access");
  const [pickedProject, setPickedProject] = useState("");
  const projectsQuery = useProjects();
  const index = useMemo(
    () => buildProjectIndex(projectsQuery.data ?? []),
    [projectsQuery.data],
  );
  const addPeer = useAddPeer();

  const handleSubmit = () => {
    addPeer.mutate(
      {
        name: name.trim(),
        extraIPs: extraIPs.trim(),
        profile,
        project: fixedProject !== undefined ? fixedProject : pickedProject,
      },
      {
        onSuccess: (data) => {
          onResult(data, name.trim());
          setName("");
          setExtraIPs("");
          setProfile("lan-access");
          setPickedProject("");
        },
      },
    );
  };

  return (
    <Dialog open={open} onClose={onClose} maxWidth="sm" fullWidth>
      <DialogTitle>
        {fixedProject !== undefined ? `Add VPN client to ${fixedProject}` : "Add VPN Client"}
      </DialogTitle>
      <DialogContent>
        <TextField
          autoFocus
          label="Client Name"
          fullWidth
          margin="normal"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        {fixedProject === undefined && (
          <TextField
            select
            label="Project"
            fullWidth
            margin="normal"
            value={pickedProject}
            onChange={(e) => setPickedProject(e.target.value)}
            helperText="Attribution only — every client is in the one wg0.conf regardless."
          >
            <MenuItem value="">
              <em>global</em>
            </MenuItem>
            {index.routes.map((r) => (
              <MenuItem
                key={r.name}
                value={r.name}
                sx={{ fontFamily: "monospace", pl: 2 + r.depth * 2 }}
              >
                {r.name}
              </MenuItem>
            ))}
          </TextField>
        )}
        <PeerProfileSelect value={profile} onChange={setProfile} />
        <TextField
          label="Extra Allowed IPs (optional)"
          fullWidth
          margin="normal"
          value={extraIPs}
          onChange={(e) => setExtraIPs(e.target.value)}
          placeholder="e.g. 10.0.0.0/24"
          helperText="Additional subnets this client can access (server-side)"
        />
        {addPeer.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {addPeer.error.message}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Cancel</Button>
        <Button
          onClick={handleSubmit}
          variant="contained"
          disabled={!name.trim() || addPeer.isPending}
        >
          {addPeer.isPending ? "Adding..." : "Add Client"}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

/** The post-create result — QR code and config — shown from both `/vpn` and
 * a project's own VPN tab, so a client added from either place gets the same
 * follow-up. */
export function PeerResultDialog({
  open,
  onClose,
  result,
  name,
}: {
  open: boolean;
  onClose: () => void;
  result: AddPeerResponse | null;
  name: string;
}) {
  if (!result) return null;

  const handleDownload = () => {
    const blob = new Blob([result.config], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${name.replace(/\s+/g, "-")}.conf`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <Dialog open={open} onClose={onClose} maxWidth="sm" fullWidth>
      <DialogTitle>Client Created: {name}</DialogTitle>
      <DialogContent>
        <PeerResultBody result={result} />
      </DialogContent>
      <DialogActions>
        <Button startIcon={<DownloadIcon />} onClick={handleDownload}>
          Download .conf
        </Button>
        <Button onClick={onClose} variant="contained">
          Done
        </Button>
      </DialogActions>
    </Dialog>
  );
}

/** What `PeerResultDialog` shows, apart from the Dialog so a render check can
 * draw it. For an `upstream` client (a nested hz) it leads with the parent URL
 * the child must use — the exact address the upstream rules admit — because
 * the config alone does not say where hz's API is. */
export function PeerResultBody({ result }: { result: AddPeerResponse }) {
  const [copied, setCopied] = useState(false);
  const handleCopy = () => {
    navigator.clipboard.writeText(result.config);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };
  return (
    <>
      {result.parentUrl ? (
        <Alert severity="info" sx={{ mb: 2 }} data-parent-url>
          Install this config on the nested hz, then point it at its parent:{" "}
          <code>{result.parentUrl}</code>. That is the only address this client can reach — the parent hz&apos;s
          API, over the tunnel. It has no DNS and no route to the LAN.
        </Alert>
      ) : null}
      <Typography variant="subtitle2" sx={{ mb: 1 }}>
        QR Code
      </Typography>
      <Box
        sx={{ display: "flex", justifyContent: "center", mb: 2 }}
        dangerouslySetInnerHTML={{ __html: result.qrCode }}
      />
      <Typography variant="subtitle2" sx={{ mb: 1 }}>
        WireGuard Config
      </Typography>
      <Box sx={{ position: "relative" }}>
        <pre
          style={{
            background: surface.code,
            border: `1px solid ${surface.border}`,
            color: "inherit",
            padding: 16,
            borderRadius: 4,
            overflow: "auto",
            fontSize: 12,
          }}
        >
          {result.config}
        </pre>
        <IconButton
          size="small"
          onClick={handleCopy}
          sx={{ position: "absolute", top: 4, right: 4, color: "text.secondary" }}
        >
          <CopyIcon fontSize="small" />
        </IconButton>
      </Box>
      {copied && (
        <Typography variant="caption" color="success.main">
          Copied to clipboard
        </Typography>
      )}
    </>
  );
}

function EditPeerDialog({
  open,
  onClose,
  peer,
}: {
  open: boolean;
  onClose: () => void;
  peer: VPNPeer | null;
}) {
  const [name, setName] = useState("");
  const [extraIPs, setExtraIPs] = useState("");
  const [profile, setProfile] = useState("lan-access");
  const [project, setProject] = useState("");
  const [tag, setTag] = useState<"user" | "infra">("user");
  const [tagReason, setTagReason] = useState("");
  const [forever, setForever] = useState(false);
  const [foreverReason, setForeverReason] = useState("");
  const editPeer = useEditPeer();
  const peerTag = usePeerTag();
  const mfaForever = useMFAForever();
  const [limited, setLimited] = useState(false);
  const [destText, setDestText] = useState("");
  const [destReason, setDestReason] = useState("");
  const peerDest = usePeerDestinations();
  const projectsQuery = useProjects();
  const index = useMemo(
    () => buildProjectIndex(projectsQuery.data ?? []),
    [projectsQuery.data],
  );

  // Sync state when peer changes
  const [lastPeerKey, setLastPeerKey] = useState("");
  if (peer && peer.publicKey !== lastPeerKey) {
    setLastPeerKey(peer.publicKey);
    setName(peer.name);
    setProfile(peer.profile || "lan-access");
    setProject(peer.project);
    setTag(peer.tag === "infra" ? "infra" : "user");
    setTagReason("");
    setForever(!!peer.forever);
    setForeverReason("");
    setLimited(!!peer.limited);
    setDestText((peer.destinations ?? []).join("\n"));
    setDestReason("");
    // Extract extra IPs (everything after the first /32 entry)
    const parts = peer.allowedIPs.split(",").map((s) => s.trim());
    const extra = parts.filter((p) => !p.endsWith("/32"));
    setExtraIPs(extra.join(", "));
  }

  const wasInfra = peer?.tag === "infra";
  const tagChanged = (tag === "infra") !== wasInfra || (tag === "infra" && tagReason.trim() !== "");
  const wasForever = !!peer?.forever;
  const wasLimited = !!peer?.limited;
  const destList = destText.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean);
  const destChanged =
    limited !== wasLimited ||
    (limited && (destList.join("\n") !== (peer?.destinations ?? []).join("\n") || destReason.trim() !== ""));
  const foreverChanged = forever !== wasForever || (forever && foreverReason.trim() !== "");
  // The server refuses these; say so before Save rather than after.
  const tagProblem =
    tag === "infra" && profile !== "vpn-only"
      ? "An infra client must be vpn-only: a machine with no MFA must not also reach the LAN or the internet."
      : tag === "infra" && !wasInfra && !tagReason.trim()
        ? "A reason is required: an infra client skips MFA for good, so the reason is the record."
        : forever && !wasForever && !foreverReason.trim()
          ? "A reason is required: a device that stays unlocked skips MFA for good, so the reason is the record."
          : limited && destChanged && !destReason.trim()
            ? "A reason is required to limit what this device reaches."
            : "";

  const handleSubmit = () => {
    if (!peer) return;
    const newName = name.trim();
    editPeer.mutate(
      { publicKey: peer.publicKey, name: newName, extraIPs: extraIPs.trim(), profile, project },
      {
        onSuccess: () => {
          const thenDest = () => {
            if (!destChanged) return onClose();
            peerDest.mutate(
              limited
                ? { name: newName, allow: destList, reason: destReason.trim() }
                : { name: newName, clear: true },
              { onSuccess: () => onClose() },
            );
          };
          const thenForever = () => {
            if (!foreverChanged) return thenDest();
            mfaForever.mutate(
              { name: newName, on: forever, reason: forever ? foreverReason.trim() || undefined : undefined },
              { onSuccess: thenDest },
            );
          };
          if (!tagChanged) return thenForever();
          peerTag.mutate(
            { name: newName, tag, reason: tag === "infra" ? tagReason.trim() || undefined : undefined },
            { onSuccess: thenForever },
          );
        },
      },
    );
  };

  return (
    <Dialog open={open} onClose={onClose} maxWidth="sm" fullWidth>
      <DialogTitle>Edit Peer</DialogTitle>
      <DialogContent>
        <TextField
          autoFocus
          label="Name"
          fullWidth
          margin="normal"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <TextField
          select
          label="Project"
          fullWidth
          margin="normal"
          value={project}
          onChange={(e) => setProject(e.target.value)}
          helperText="Attribution only — re-attributing changes no rendered artifact."
        >
          <MenuItem value="">
            <em>global</em>
          </MenuItem>
          {index.routes.map((r) => (
            <MenuItem
              key={r.name}
              value={r.name}
              sx={{ fontFamily: "monospace", pl: 2 + r.depth * 2 }}
            >
              {r.name}
            </MenuItem>
          ))}
        </TextField>
        <PeerProfileSelect value={profile} onChange={setProfile} />
        <TextField
          select
          label="Client kind"
          fullWidth
          margin="normal"
          value={tag}
          onChange={(e) => setTag(e.target.value === "infra" ? "infra" : "user")}
          helperText={
            tag === "infra"
              ? "A machine (a service box): no MFA, in either MFA scope, while vpn-only. Listed under Settings › VPN clients without MFA."
              : "A person: must pass MFA when MFA is on."
          }
        >
          <MenuItem value="user">user — a person</MenuItem>
          <MenuItem value="infra">infra — a machine, no MFA</MenuItem>
        </TextField>
        {tag === "infra" && (
          <TextField
            label={wasInfra ? "Reason (leave blank to keep the recorded one)" : "Reason (required)"}
            fullWidth
            margin="normal"
            value={tagReason}
            onChange={(e) => setTagReason(e.target.value)}
            placeholder="e.g. AI/dev box: its services are VPN-only"
          />
        )}
        {tag === "user" && (
          <>
            <TextField
              select
              label="MFA for this device"
              fullWidth
              margin="normal"
              value={forever ? "forever" : "verify"}
              onChange={(e) => setForever(e.target.value === "forever")}
              helperText={
                forever
                  ? "Stays unlocked: no MFA prompt, while MFA scope is admins-exempt (scope all ignores it). Listed under Settings › VPN clients without MFA. Revoking its session ends it."
                  : "Verifies with MFA, for the session lengths set in Settings."
              }
            >
              <MenuItem value="verify">verify — time-limited sessions</MenuItem>
              <MenuItem value="forever">forever — stays unlocked</MenuItem>
            </TextField>
            {forever && (
              <TextField
                label={wasForever ? "Reason (leave blank to keep the recorded one)" : "Reason (required)"}
                fullWidth
                margin="normal"
                value={foreverReason}
                onChange={(e) => setForeverReason(e.target.value)}
                placeholder="e.g. my phone: always-on VPN, office gateway"
              />
            )}
          </>
        )}
        {tagProblem && (
          <Alert severity="warning" sx={{ mt: 1 }}>
            {tagProblem}
          </Alert>
        )}
        {profile !== "upstream" && (
          <>
            <TextField
              select
              label="Reaches"
              fullWidth
              margin="normal"
              value={limited ? "limited" : "profile"}
              onChange={(e) => setLimited(e.target.value === "limited")}
              helperText={
                limited
                  ? "Only the list below (never more than its profile), plus DNS and the MFA portal. Enforced on routed traffic, on the gateway's own ports, and per vhost in HAProxy."
                  : "Everything its profile allows."
              }
            >
              <MenuItem value="profile">everything its profile allows</MenuItem>
              <MenuItem value="limited">only a short list</MenuItem>
            </TextField>
            {limited && (
              <>
                <TextField
                  label="Destinations, one per line"
                  fullWidth
                  multiline
                  minRows={3}
                  margin="normal"
                  value={destText}
                  onChange={(e) => setDestText(e.target.value)}
                  placeholder={"192.168.1.20\ntcp:192.168.1.30:22\nservice:grafana\nhz"}
                  helperText="An address or network, tcp:/udp:<address>:<port>, service:<name> (an HAProxy service), or hz (hz's own port). Empty: DNS and the portal only."
                />
                <TextField
                  label={wasLimited ? "Reason (required to change the list)" : "Reason (required)"}
                  fullWidth
                  margin="normal"
                  value={destReason}
                  onChange={(e) => setDestReason(e.target.value)}
                  placeholder="e.g. phone: office wiki and grafana only"
                />
              </>
            )}
          </>
        )}
        <TextField
          label="Extra Allowed IPs"
          fullWidth
          margin="normal"
          value={extraIPs}
          onChange={(e) => setExtraIPs(e.target.value)}
          placeholder="e.g. 10.0.0.0/24"
        />
        {editPeer.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {editPeer.error.message}
          </Alert>
        )}
        {peerTag.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {peerTag.error.message}
          </Alert>
        )}
        {mfaForever.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {mfaForever.error.message}
          </Alert>
        )}
        {peerDest.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {peerDest.error.message}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Cancel</Button>
        <Button
          onClick={handleSubmit}
          variant="contained"
          disabled={!name.trim() || editPeer.isPending || peerTag.isPending || mfaForever.isPending || peerDest.isPending || tagProblem !== ""}
        >
          {editPeer.isPending || peerTag.isPending || mfaForever.isPending || peerDest.isPending ? "Saving..." : "Save"}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

function DeletePeerDialog({
  open,
  onClose,
  peer,
}: {
  open: boolean;
  onClose: () => void;
  peer: VPNPeer | null;
}) {
  const deletePeer = useDeletePeer();

  const handleDelete = () => {
    if (!peer) return;
    deletePeer.mutate(peer.publicKey, { onSuccess: () => onClose() });
  };

  return (
    <Dialog open={open} onClose={onClose}>
      <DialogTitle>Delete Peer</DialogTitle>
      <DialogContent>
        <Typography>
          Remove <strong>{peer?.name}</strong> from WireGuard? This cannot be
          undone.
        </Typography>
        {deletePeer.error && (
          <Alert severity="error" sx={{ mt: 1 }}>
            {deletePeer.error.message}
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Cancel</Button>
        <Button
          onClick={handleDelete}
          color="error"
          variant="contained"
          disabled={deletePeer.isPending}
        >
          {deletePeer.isPending ? "Deleting..." : "Delete"}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

function PeerConfigDialog({
  open,
  onClose,
  peer,
}: {
  open: boolean;
  onClose: () => void;
  peer: VPNPeer | null;
}) {
  const configQuery = useGetPeerConfig(peer?.publicKey ?? "");
  const rekeyPeer = useRekeyPeer();
  const [rekeyResult, setRekeyResult] = useState<RekeyPeerResponse | null>(null);
  const [copied, setCopied] = useState("");
  const [confirmRekey, setConfirmRekey] = useState(false);
  const [wantShare, setWantShare] = useState(false);
  const [revokeNow, setRevokeNow] = useState(false);

  // Reset state when dialog opens/closes or peer changes
  const [lastPeerKey, setLastPeerKey] = useState("");
  if (peer && peer.publicKey !== lastPeerKey) {
    setLastPeerKey(peer.publicKey);
    setRekeyResult(null);
    setConfirmRekey(false);
    setWantShare(false);
    setRevokeNow(false);
    setCopied("");
  }

  const handleCopy = (text: string, label: string) => {
    navigator.clipboard.writeText(text);
    setCopied(label);
    setTimeout(() => setCopied(""), 2000);
  };

  const handleDownload = (config: string, name: string) => {
    const blob = new Blob([config], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${name.replace(/\s+/g, "-")}.conf`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleRekey = () => {
    if (!peer) return;
    rekeyPeer.mutate({ publicKey: peer.publicKey, share: wantShare, revokeNow }, {
      onSuccess: (data) => {
        setRekeyResult(data);
        setConfirmRekey(false);
      },
    });
  };

  const displayConfig = rekeyResult?.config ?? configQuery.data?.config;
  const displayQR = rekeyResult?.qrCode;
  const isPlaceholder = !rekeyResult;

  return (
    <Dialog open={open} onClose={onClose} maxWidth="sm" fullWidth>
      <DialogTitle>
        <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
          <VpnKeyIcon />
          Config: {peer?.name}
        </Box>
      </DialogTitle>
      <DialogContent>
        {configQuery.isLoading && !rekeyResult && (
          <Box sx={{ display: "flex", justifyContent: "center", py: 4 }}>
            <CircularProgress />
          </Box>
        )}

        {configQuery.error && !rekeyResult && (
          <Alert severity="error" sx={{ mb: 2 }}>
            {configQuery.error.message}
          </Alert>
        )}

        {displayConfig && (
          <>
            {isPlaceholder && (
              <Alert severity="info" sx={{ mb: 2 }}>
                Config shown with placeholder private key. Use <strong>Re-key</strong> to
                generate a new keypair and get a complete, working config.
              </Alert>
            )}

            {rekeyResult && (
              <Alert severity="success" sx={{ mb: 2 }} data-rekey-result>
                {rekeyResult.staged ? (
                  <>
                    New key ready. Load this config on the device and connect: on its first connection it replaces the
                    old key, which works until then
                    {rekeyResult.expiresAt ? ` (if it never connects, it is dropped at ${new Date(rekeyResult.expiresAt).toLocaleTimeString()})` : ""}.
                  </>
                ) : (
                  <>Re-keyed. The old key no longer connects.</>
                )}
              </Alert>
            )}

            {displayQR && (
              <>
                <Typography variant="subtitle2" sx={{ mb: 1 }}>
                  QR Code
                </Typography>
                <Box
                  sx={{ display: "flex", justifyContent: "center", mb: 2 }}
                  dangerouslySetInnerHTML={{ __html: displayQR }}
                />
              </>
            )}

            <Typography variant="subtitle2" sx={{ mb: 1 }}>
              WireGuard Config
            </Typography>
            <Box sx={{ position: "relative" }}>
              <pre
                style={{
                  background: surface.code,
                  border: `1px solid ${surface.border}`,
                  color: "inherit",
                  padding: 16,
                  borderRadius: 4,
                  overflow: "auto",
                  fontSize: 12,
                }}
              >
                {displayConfig}
              </pre>
              <IconButton
                size="small"
                onClick={() => handleCopy(displayConfig, "config")}
                sx={{ position: "absolute", top: 4, right: 4, color: "text.secondary" }}
              >
                <CopyIcon fontSize="small" />
              </IconButton>
            </Box>
            {copied === "config" && (
              <Typography variant="caption" color="success.main">
                Copied to clipboard
              </Typography>
            )}

            {rekeyResult?.shareURL && (
              <Box sx={{ mt: 2 }}>
                <Typography variant="subtitle2" sx={{ mb: 0.5 }}>
                  Share Link
                </Typography>
                <Box
                  sx={{
                    display: "flex",
                    alignItems: "center",
                    gap: 1,
                    bgcolor: "action.hover",
                    borderRadius: 1,
                    px: 1.5,
                    py: 1,
                  }}
                >
                  <LinkIcon fontSize="small" color="primary" />
                  <Typography
                    variant="body2"
                    sx={{
                      fontFamily: "monospace",
                      fontSize: 12,
                      flex: 1,
                      overflow: "hidden",
                      textOverflow: "ellipsis",
                      whiteSpace: "nowrap",
                    }}
                  >
                    {rekeyResult.shareURL}
                  </Typography>
                  <Tooltip title="Copy share link">
                    <IconButton
                      size="small"
                      onClick={() =>
                        handleCopy(rekeyResult.shareURL ?? "", "share")
                      }
                    >
                      <CopyIcon fontSize="small" />
                    </IconButton>
                  </Tooltip>
                </Box>
                {copied === "share" && (
                  <Typography variant="caption" color="success.main">
                    Share link copied
                  </Typography>
                )}
                <Typography variant="caption" color="text.secondary">
                  Send this link to the user — they can view and download the
                  config directly.
                </Typography>
              </Box>
            )}
          </>
        )}

        {rekeyPeer.error && (
          <Alert severity="error" sx={{ mt: 2 }}>
            {rekeyPeer.error.message}
          </Alert>
        )}

        {confirmRekey && (
          <Alert
            severity="warning"
            sx={{ mt: 2 }}
            icon={<WarningIcon />}
            action={
              <Box sx={{ display: "flex", gap: 1 }}>
                <Button
                  size="small"
                  onClick={() => setConfirmRekey(false)}
                >
                  Cancel
                </Button>
                <Button
                  size="small"
                  color="warning"
                  variant="contained"
                  onClick={handleRekey}
                  disabled={rekeyPeer.isPending}
                >
                  {rekeyPeer.isPending ? "Re-keying..." : "Confirm Re-key"}
                </Button>
              </Box>
            }
          >
            {revokeNow ? (
              <>
                This makes a new key and <strong>cuts off the current one now</strong>: the device cannot connect
                until it loads the new config. Do not use this from the device you are re-keying.
              </>
            ) : (
              <>
                This makes a new key and shows its config. The device keeps working on its current key until it
                connects with the new one; then the old key stops working. Safe from the device itself.
              </>
            )}
            <FormControlLabel
              sx={{ display: "flex", mt: 1 }}
              control={<Checkbox size="small" checked={revokeNow} onChange={(e) => setRevokeNow(e.target.checked)} />}
              label="Cut off the current key now (a lost or stolen device)"
            />
            <FormControlLabel
              sx={{ display: "flex", mt: 1 }}
              control={
                <Checkbox
                  size="small"
                  checked={wantShare}
                  onChange={(e) => setWantShare(e.target.checked)}
                />
              }
              label="Also create a share link — anyone with the link gets this client's private key, until you revoke it or hz restarts"
            />
          </Alert>
        )}
      </DialogContent>
      <DialogActions>
        {!rekeyResult && displayConfig && (
          <Button
            startIcon={<DownloadIcon />}
            onClick={() =>
              handleDownload(displayConfig, peer?.name ?? "wireguard")
            }
            disabled={isPlaceholder}
          >
            Download .conf
          </Button>
        )}
        {rekeyResult && (
          <Button
            startIcon={<DownloadIcon />}
            onClick={() =>
              handleDownload(displayConfig!, peer?.name ?? "wireguard")
            }
          >
            Download .conf
          </Button>
        )}
        {!confirmRekey && !rekeyResult && (
          <Button
            color="warning"
            variant="outlined"
            startIcon={<VpnKeyIcon />}
            onClick={() => setConfirmRekey(true)}
          >
            Re-key
          </Button>
        )}
        <Button onClick={onClose} variant="contained">
          {rekeyResult ? "Done" : "Close"}
        </Button>
      </DialogActions>
    </Dialog>
  );
}

type PeerParts = Record<
  "name" | "project" | "profile" | "mfa" | "status" | "endpoint" | "allowedIPs" | "handshake" | "transfer" | "actions",
  ReactNode
>;

/**
 * The phone layout: one card per peer, the same pieces as a table row.
 * Who and whether it is up first, then what it may reach, then the wire facts.
 */
function PeerCards({
  peers,
  partsOf,
  showMFA,
}: {
  peers: VPNPeer[];
  partsOf: (p: VPNPeer) => PeerParts;
  showMFA: boolean;
}) {
  if (peers.length === 0) {
    return (
      <Paper sx={{ p: 3, textAlign: "center" }}>
        <Typography variant="body2" color="text.secondary">
          No VPN peers found.
        </Typography>
      </Paper>
    );
  }
  const fact = (label: string, value: ReactNode) => (
    <Box sx={{ display: "flex", gap: 1, alignItems: "baseline", minWidth: 0 }}>
      <Typography variant="caption" color="text.secondary" sx={{ flexShrink: 0, width: "6.5rem" }}>
        {label}
      </Typography>
      <Box sx={{ minWidth: 0, overflowWrap: "anywhere" }}>{value}</Box>
    </Box>
  );
  return (
    <Box data-peer-cards sx={{ display: "flex", flexDirection: "column", gap: 1.5 }}>
      {peers.map((peer) => {
        const p = partsOf(peer);
        return (
          <Paper key={peer.publicKey} data-peer-card sx={{ p: 2, display: "flex", flexDirection: "column", gap: 1.25 }}>
            <Box sx={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 1, flexWrap: "wrap" }}>
              <Box sx={{ minWidth: 0 }}>{p.name}</Box>
              {p.status}
            </Box>
            <Box sx={{ display: "flex", flexDirection: "column", gap: 0.5 }}>
              {fact(PROJECT_COLUMN_LABEL, p.project)}
              {fact("Profile", p.profile)}
              {showMFA && fact("MFA", p.mfa)}
              {fact("Endpoint", p.endpoint)}
              {fact("Allowed IPs", p.allowedIPs)}
              {fact("Handshake", p.handshake)}
              {fact("Transfer", p.transfer)}
            </Box>
            <Box sx={{ display: "flex", justifyContent: "flex-end", borderTop: 1, borderColor: "divider", pt: 1 }}>
              {p.actions}
            </Box>
          </Paper>
        );
      })}
    </Box>
  );
}

function VPNPage() {
  // Below `md` each peer is a card: ten columns do not fit a phone.
  const isPhone = useMediaQuery(useTheme().breakpoints.down("md"));
  const { data, isLoading, error } = useVPNPeers();
  const projectsQuery = useProjects();
  const index = useMemo(
    () => buildProjectIndex(projectsQuery.data ?? []),
    [projectsQuery.data],
  );
  const invitesQuery = useInvites();
  const toggleAdmin = useToggleAdmin();
  const setPeerProfile = useSetPeerProfile();
  const reloadWG = useReloadWG();
  const createInvite = useCreateInvite();
  const deleteInvite = useDeleteInvite();
  const mfaSettings = useMFASettings();
  const mfaReset = useMFAReset();
  const mfaGrantSession = useMFAGrantSession();
  const mfaRevokeSession = useMFARevokeSession();

  const [addOpen, setAddOpen] = useState(false);
  const [peerResult, setPeerResult] = useState<{
    result: AddPeerResponse;
    name: string;
  } | null>(null);
  const [editPeer, setEditPeer] = useState<VPNPeer | null>(null);
  const [deletePeer, setDeletePeer] = useState<VPNPeer | null>(null);
  const [configPeer, setConfigPeer] = useState<VPNPeer | null>(null);
  const [snack, setSnack] = useState("");

  if (isLoading) {
    return (
      <Box sx={{ display: "flex", justifyContent: "center", pt: 8 }}>
        <CircularProgress />
      </Box>
    );
  }

  if (error) {
    return (
      <Alert severity="error">Failed to load VPN peers: {error.message}</Alert>
    );
  }

  const peers = data ?? [];
  const invites = invitesQuery.data ?? [];

  // Each cell's contents once, so the table (wide screens) and the card
  // (phones) cannot disagree about a peer.
  const partsOf = (peer: VPNPeer): PeerParts => ({
    name: (
      <>
        <Box
          sx={{ display: "flex", alignItems: "center", gap: 1 }}
        >
          <Typography variant="body2" sx={{ fontWeight: 600 }}>
            {peer.name}
          </Typography>
          {peer.isAdmin && (
            <Chip
              label="admin"
              size="small"
              color="primary"
              sx={{ height: 20 }}
            />
          )}
        </Box>
      </>
    ),
    project: (
      <>
        <LocationCell index={index} project={peer.project} />
      </>
    ),
    profile: (
      <>
        <Tooltip
          title={
            peer.profile === "upstream"
              ? "Only the parent hz's API. For a nested hz. Changed from Edit, never by a click."
              : peer.tag === "infra"
                ? "An infra client: no MFA only while vpn-only. Changed from Edit, never by a click."
                : "Click to cycle profile"
          }
        >
          <Chip
            label={peer.profile || "lan-access"}
            size="small"
            color={
              peer.profile === "full-tunnel"
                ? "warning"
                : peer.profile === "vpn-only" || peer.profile === "upstream"
                  ? "info"
                  : "default"
            }
            onClick={peer.profile === "upstream" || peer.tag === "infra" ? undefined : () => {
              const profiles = CYCLE_PROFILES;
              const current = peer.profile || "lan-access";
              const idx = profiles.indexOf(current);
              const next = profiles[(idx + 1) % profiles.length] ?? "lan-access";
              setPeerProfile.mutate(
                { name: peer.name, profile: next },
                {
                  onSuccess: () =>
                    setSnack(`${peer.name} profile set to ${next}`),
                },
              );
            }}
            sx={{ cursor: peer.profile === "upstream" || peer.tag === "infra" ? "default" : "pointer" }}
          />
        </Tooltip>
        {peer.limited && (
          <Tooltip
            title={`Reaches only: ${(peer.destinations ?? []).join(", ") || "DNS and the portal"}${peer.destinationsReason ? ` — ${peer.destinationsReason}` : ""}. Changed from Edit.`}
          >
            <Chip label="limited" size="small" color="info" variant="outlined" data-peer-limited={peer.name} sx={{ ml: 0.5 }} />
          </Tooltip>
        )}
      </>
    ),
    mfa: (
      <>
        <Box sx={{ display: "flex", alignItems: "center", gap: 0.5, flexWrap: "wrap" }}>
          {peer.profile === "upstream" ? (
            <Tooltip title="Never jailed: it reaches only hz's API, which authenticates it by enrolment.">
              <Chip label="exempt" size="small" color="default" />
            </Tooltip>
          ) : peer.mfaExempt === "infra" ? (
            <Tooltip title="Tagged infra: a machine, vpn-only. No MFA in either scope.">
              <Chip label="infra" size="small" color="info" />
            </Tooltip>
          ) : peer.tag === "infra" ? (
            <Tooltip title="Tagged infra but not vpn-only, so the tag is not honoured: jailed until its profile is vpn-only again.">
              <Chip label="infra (inactive)" size="small" color="warning" />
            </Tooltip>
          ) : peer.isAdmin ? (
            <Chip label="bypass" size="small" color="default" />
          ) : peer.mfaExempt === "forever" ? (
            <Tooltip title="Stays unlocked (an admin's per-device grant). Delete to lock it again.">
              <Chip
                label="forever"
                size="small"
                color="warning"
                data-mfa-forever={peer.name}
                onDelete={() => mfaRevokeSession.mutate(peer.name, { onSuccess: () => setSnack(`${peer.name} locked: MFA again`) })}
              />
            </Tooltip>
          ) : peer.mfaSessionActive ? (
            <Tooltip title={`Expires: ${new Date(peer.mfaSessionExpiry ?? "").toLocaleString()}`}>
              <Chip
                label="active"
                size="small"
                color="success"
                onDelete={() => mfaRevokeSession.mutate(peer.name, { onSuccess: () => setSnack(`MFA session revoked for ${peer.name}`) })}
              />
            </Tooltip>
          ) : peer.mfaEnrolled ? (
            <Chip label="jailed" size="small" color="error" />
          ) : (
            <Chip label="not enrolled" size="small" color="warning" variant="outlined" />
          )}
          {!peer.isAdmin && peer.profile !== "upstream" && (
            <Box sx={{ display: "flex", gap: 0.25 }}>
              {peer.mfaEnrolled && (
                <Tooltip title="Reset TOTP (force re-enrollment)">
                  <Chip
                    label="Reset"
                    size="small"
                    variant="outlined"
                    onClick={() => mfaReset.mutate(peer.name, { onSuccess: () => setSnack(`TOTP reset for ${peer.name}`) })}
                    sx={{ cursor: "pointer" }}
                  />
                </Tooltip>
              )}
              {!peer.mfaSessionActive && peer.mfaExempt !== "forever" && (
                <Tooltip title="Grant 8h MFA session">
                  <Chip
                    label="Grant"
                    size="small"
                    variant="outlined"
                    color="success"
                    onClick={() => mfaGrantSession.mutate({ name: peer.name, duration: "8h" }, { onSuccess: () => setSnack(`MFA session granted to ${peer.name}`) })}
                    sx={{ cursor: "pointer" }}
                  />
                </Tooltip>
              )}
            </Box>
          )}
        </Box>
      </>
    ),
    status: (
      <>
        <Box sx={{ display: "flex", alignItems: "center" }}>
          <StatusDot active={peer.online} />
          <Typography variant="body2">
            {peer.online ? "Online" : "Offline"}
          </Typography>
        </Box>
      </>
    ),
    endpoint: (
      <>
        <Typography variant="body2" sx={{ fontFamily: "monospace" }}>
          {peer.endpoint || NEVER_CONNECTED}
        </Typography>
      </>
    ),
    allowedIPs: (
      <>
        <Typography variant="body2" sx={{ fontFamily: "monospace" }}>
          {peer.allowedIPs}
        </Typography>
      </>
    ),
    handshake: (
      <>
        <Typography variant="body2" color="text.secondary">
          {peer.latestHandshake || NEVER_CONNECTED}
        </Typography>
      </>
    ),
    transfer: (
      <>
        <Typography variant="body2" color="text.secondary">
          {peer.transferRx && peer.transferTx
            ? `${peer.transferRx} / ${peer.transferTx}`
            : NEVER_CONNECTED}
        </Typography>
      </>
    ),
    actions: (
      <>
        <Box
          sx={{
            display: "flex",
            justifyContent: "flex-end",
            gap: 0.5,
          }}
        >
          <Tooltip
            title={
              peer.isAdmin ? "Revoke admin" : "Grant admin"
            }
          >
            <Chip
              label={peer.isAdmin ? "Revoke Admin" : "Make Admin"}
              size="small"
              variant={peer.isAdmin ? "filled" : "outlined"}
              color={peer.isAdmin ? "warning" : "default"}
              onClick={() =>
                toggleAdmin.mutate(peer.name, {
                  onSuccess: (data) =>
                    setSnack(
                      data.isAdmin
                        ? `${peer.name} is now admin`
                        : `${peer.name} admin revoked`,
                    ),
                })
              }
              sx={{ cursor: "pointer" }}
            />
          </Tooltip>
          <Tooltip title="View config / Re-key">
            <IconButton
              size="small"
              onClick={() => setConfigPeer(peer)}
            >
              <VpnKeyIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Tooltip title="Edit">
            <IconButton
              size="small"
              onClick={() => setEditPeer(peer)}
            >
              <EditIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Tooltip title="Delete">
            <IconButton
              size="small"
              color="error"
              onClick={() => setDeletePeer(peer)}
            >
              <DeleteIcon fontSize="small" />
            </IconButton>
          </Tooltip>
        </Box>
      </>
    ),
  });

  return (
    <Box>
      <PageHeader
        title="VPN Peers"
        actions={
          <>
          <Button
            variant="outlined"
            startIcon={<RefreshIcon />}
            onClick={() =>
              reloadWG.mutate(undefined, {
                onSuccess: () => setSnack("WireGuard reloaded"),
              })
            }
            disabled={reloadWG.isPending}
            size="small"
          >
            Reload WG
          </Button>
          <Button
            variant="contained"
            startIcon={<AddIcon />}
            onClick={() => setAddOpen(true)}
            size="small"
          >
            Add Client
          </Button>
          </>
        }
      />

      {isPhone ? (
        <PeerCards peers={peers} partsOf={partsOf} showMFA={!!mfaSettings.data?.enabled} />
      ) : (
      <TableContainer component={Paper}>
        <Table>
          <TableHead>
            <TableRow>
              <TableCell>Name</TableCell>
              <TableCell>{PROJECT_COLUMN_LABEL}</TableCell>
              <TableCell>Profile</TableCell>
              {mfaSettings.data?.enabled && <TableCell>MFA</TableCell>}
              <TableCell>Status</TableCell>
              <TableCell>Endpoint</TableCell>
              <TableCell>Allowed IPs</TableCell>
              <TableCell>Last Handshake</TableCell>
              <TableCell>Transfer</TableCell>
              <TableCell align="right">Actions</TableCell>
            </TableRow>
          </TableHead>
          <TableBody>
            {peers.length === 0 ? (
              <TableRow>
                <TableCell colSpan={mfaSettings.data?.enabled ? 10 : 9} align="center">
                  <Typography
                    variant="body2"
                    color="text.secondary"
                    sx={{ py: 4 }}
                  >
                    No VPN peers found.
                  </Typography>
                </TableCell>
              </TableRow>
            ) : (
              peers.map((peer) => { const parts = partsOf(peer); return (
                <TableRow key={peer.publicKey} hover>
                  <TableCell>{parts.name}</TableCell>
                  <TableCell>{parts.project}</TableCell>
                  <TableCell>{parts.profile}</TableCell>
                  {mfaSettings.data?.enabled && <TableCell>{parts.mfa}</TableCell>}
                  <TableCell>{parts.status}</TableCell>
                  <TableCell>{parts.endpoint}</TableCell>
                  <TableCell>{parts.allowedIPs}</TableCell>
                  <TableCell>{parts.handshake}</TableCell>
                  <TableCell>{parts.transfer}</TableCell>
                  <TableCell align="right">{parts.actions}</TableCell>
                </TableRow>
              ); })
            )}
          </TableBody>
        </Table>
      </TableContainer>
      )}

      {/* Invites Section */}
      <InvitesSection
        invites={invites}
        creating={createInvite.isPending}
        onCreate={(req, done, fail) =>
          createInvite.mutate(req, {
            onSuccess: done,
            onError: (e) => fail((e as Error).message),
          })
        }
        deleting={deleteInvite.isPending}
        onDelete={(id) =>
          deleteInvite.mutate(id, {
            onSuccess: () => setSnack("Invite revoked"),
          })
        }
        onCopied={() => setSnack("Link copied")}
      />

      {/* Dialogs */}
      <AddPeerDialog
        open={addOpen}
        onClose={() => setAddOpen(false)}
        onResult={(result, name) => {
          setAddOpen(false);
          setPeerResult({ result, name });
        }}
      />
      <PeerResultDialog
        open={peerResult !== null}
        onClose={() => setPeerResult(null)}
        result={peerResult?.result ?? null}
        name={peerResult?.name ?? ""}
      />
      <EditPeerDialog
        open={editPeer !== null}
        onClose={() => setEditPeer(null)}
        peer={editPeer}
      />
      <DeletePeerDialog
        open={deletePeer !== null}
        onClose={() => setDeletePeer(null)}
        peer={deletePeer}
      />
      <PeerConfigDialog
        open={configPeer !== null}
        onClose={() => setConfigPeer(null)}
        peer={configPeer}
      />

      {/* Snackbar */}
      <Snackbar
        open={!!snack}
        autoHideDuration={3000}
        onClose={() => setSnack("")}
        message={snack}
      />
    </Box>
  );
}

export const Route = createFileRoute("/vpn")({
  component: VPNPage,
});
