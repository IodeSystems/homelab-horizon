import { useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  Collapse,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  IconButton,
  Paper,
  Stack,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import ContentCopyIcon from "@mui/icons-material/ContentCopy";
import KeyboardArrowDownIcon from "@mui/icons-material/KeyboardArrowDown";
import KeyboardArrowUpIcon from "@mui/icons-material/KeyboardArrowUp";
import {
  useApproveProposal,
  useCreateProposerToken,
  useProposals,
  useProposerTokens,
  useRejectProposal,
  useRevokeProposerToken,
  type ProposalView,
} from "../api/hooks";
import { surface } from "../theme";

// Proposals: changes an agent asked for. Nothing in one has happened; it runs
// only when a person approves it here with their current one-time code, and
// then as that person (internal/server/proposals.go).

function ago(iso?: string): string {
  if (!iso) return "";
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
}

const STATE_TONE: Record<ProposalView["state"], "default" | "success" | "error" | "warning" | "info"> = {
  pending: "info",
  applying: "warning",
  applied: "success",
  failed: "error",
  rejected: "default",
};

function pretty(body: unknown): string {
  if (body === undefined) return "";
  try {
    return JSON.stringify(body, null, 2);
  } catch {
    return String(body);
  }
}

function prettyText(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

function Code({ text }: { text: string }) {
  return (
    <Box
      component="pre"
      sx={{
        m: 0,
        p: 1.25,
        bgcolor: surface.code,
        border: 1,
        borderColor: "divider",
        borderRadius: 1,
        fontFamily: "monospace",
        fontSize: "0.78rem",
        lineHeight: 1.5,
        maxHeight: 320,
        overflow: "auto",
        whiteSpace: "pre-wrap",
        overflowWrap: "anywhere",
      }}
    >
      {text}
    </Box>
  );
}

/**
 * One request the proposal would make. Open by default, since it IS the
 * proposal, unless a preview already says what it changes in plain terms: then
 * the raw body is one tap away instead of a scroll box inside the page.
 */
function OpBlock({
  index,
  op,
  result,
  folded = false,
}: {
  index: number;
  op: ProposalView["ops"][number];
  result?: { status: number; body: string };
  folded?: boolean;
}) {
  const [open, setOpen] = useState(!folded);
  const failed = result && (result.status < 200 || result.status >= 300);
  return (
    <Box data-proposal-op={index + 1}>
      <Box sx={{ display: "flex", alignItems: "center", gap: 1, flexWrap: "wrap" }}>
        <Typography variant="caption" color="text.secondary" sx={{ minWidth: 18 }}>
          {index + 1}.
        </Typography>
        <Chip label={op.method} size="small" variant="outlined" />
        <Typography variant="body2" sx={{ fontFamily: "monospace", overflowWrap: "anywhere", flex: 1, minWidth: 0 }}>
          {op.path}
        </Typography>
        {result ? (
          <Chip label={result.status} size="small" color={failed ? "error" : "success"} variant="outlined" />
        ) : null}
        <IconButton size="small" onClick={() => setOpen((o) => !o)} aria-label={open ? "Hide request body" : "Show request body"}>
          {open ? <KeyboardArrowUpIcon fontSize="small" /> : <KeyboardArrowDownIcon fontSize="small" />}
        </IconButton>
      </Box>
      <Collapse in={open} unmountOnExit>
        <Box sx={{ mt: 0.75 }}>
          {op.body !== undefined ? <Code text={pretty(op.body)} /> : null}
          {failed ? (
            <Box sx={{ mt: 0.75 }}>
              <Typography variant="caption" color="error.main">
                It answered:
              </Typography>
              <Code text={prettyText(result.body)} />
            </Box>
          ) : null}
        </Box>
      </Collapse>
    </Box>
  );
}

/**
 * How many leading requests the preview covers: the service adds before the
 * request it stopped at (its note names that one), or all of them.
 */
function previewed(p: ProposalView): number {
  if (!p.preview?.length) return 0;
  const stop = p.previewNote?.match(/at request (\d+)|request (\d+) would fail/);
  const n = stop ? Number(stop[1] ?? stop[2]) - 1 : p.ops.length;
  return p.previewNote?.includes("would fail") ? 0 : n;
}

/** What approving would change, as hz forecasts it from the live config. */
function PreviewBlock({ p }: { p: ProposalView }) {
  const items = p.preview ?? [];
  if (items.length === 0 && !p.previewNote) return null;
  const failing = p.previewNote?.includes("would fail");
  return (
    <Box data-proposal-preview sx={{ borderLeft: 2, borderColor: failing ? "error.main" : "primary.main", pl: 1.5 }}>
      <Typography variant="caption" color="text.secondary" sx={{ textTransform: "uppercase", letterSpacing: "0.06em", fontWeight: 600 }}>
        What changes
      </Typography>
      {items.map((it) => (
        <Box key={`${it.kind}:${it.name}`} sx={{ mt: 0.75 }}>
          <Typography variant="body2">
            <b>{it.change}</b> {it.kind}{" "}
            <Box component="span" sx={{ fontFamily: "monospace" }}>
              {it.name}
            </Box>
          </Typography>
          {(it.fields ?? []).map((f) => (
            <Box
              key={f.path}
              sx={{ display: "flex", gap: 1, fontSize: "0.78rem", fontFamily: "monospace", minWidth: 0, pl: 1.5 }}
            >
              <Box component="span" sx={{ color: "text.secondary", flexShrink: 0 }}>
                {f.path}
              </Box>
              <Box component="span" sx={{ overflowWrap: "anywhere", minWidth: 0 }}>
                {f.before ? (
                  <>
                    <Box component="span" sx={{ color: "error.light", textDecoration: "line-through" }}>
                      {f.before}
                    </Box>{" "}
                    →{" "}
                  </>
                ) : null}
                {f.after}
              </Box>
            </Box>
          ))}
        </Box>
      ))}
      {p.previewNote ? (
        <Typography variant="body2" color={failing ? "error.main" : "text.secondary"} sx={{ mt: 0.75 }}>
          {p.previewNote}
        </Typography>
      ) : null}
      <Typography variant="caption" color="text.secondary" component="div" sx={{ mt: 0.5 }}>
        A forecast from the config as it is now; hz checks again when you approve.
      </Typography>
    </Box>
  );
}

function PendingCard({ p }: { p: ProposalView }) {
  const [code, setCode] = useState("");
  const [rejecting, setRejecting] = useState(false);
  const [note, setNote] = useState("");
  const approve = useApproveProposal();
  const reject = useRejectProposal();
  const busy = approve.isPending || reject.isPending;

  return (
    <Paper data-proposal={p.id} sx={{ p: { xs: 1.75, sm: 2.5 } }}>
      <Stack spacing={1.5}>
        <Box>
          <Typography variant="h6" sx={{ fontWeight: 600, lineHeight: 1.3 }}>
            {p.title}
          </Typography>
          <Typography variant="caption" color="text.secondary">
            proposed by <b>{p.proposedBy}</b> · {ago(p.createdAt)}
          </Typography>
        </Box>
        <Typography variant="body2">{p.reason}</Typography>
        <Stack spacing={1.25}>
          {p.ops.map((op, i) => (
            <OpBlock key={i} index={i} op={op} folded={i < previewed(p)} />
          ))}
        </Stack>
        <PreviewBlock p={p} />
        <Typography variant="caption" color="text.secondary">
          {p.ops.length === 1 ? "This request runs" : `These ${p.ops.length} requests run in order`} as you when you
          approve, through the same checks as if you made {p.ops.length === 1 ? "it" : "them"} yourself.{" "}
          {p.sync ? "A sync follows, so the gateway picks the change up." : "No sync follows: run one yourself when ready."}
        </Typography>

        {approve.error ? <Alert severity="error">{approve.error.message}</Alert> : null}
        {reject.error ? <Alert severity="error">{reject.error.message}</Alert> : null}

        <Box
          component="form"
          onSubmit={(e) => {
            e.preventDefault();
            if (code.length === 6) approve.mutate({ id: p.id, code }, { onSettled: () => setCode("") });
          }}
          sx={{ display: "flex", gap: 1, alignItems: "center", flexWrap: "wrap" }}
        >
          <TextField
            label="Your code"
            value={code}
            onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            size="small"
            slotProps={{
              htmlInput: {
                inputMode: "numeric",
                autoComplete: "one-time-code",
                pattern: "[0-9]{6}",
                "aria-label": `One-time code to approve ${p.title}`,
                style: { fontFamily: "var(--hz-mono, monospace)", letterSpacing: "0.2em" },
              },
            }}
            sx={{ width: { xs: "100%", sm: 160 } }}
            disabled={busy}
          />
          <Button
            type="submit"
            variant="contained"
            disabled={busy || code.length !== 6}
            startIcon={approve.isPending ? <CircularProgress size={16} color="inherit" /> : undefined}
            sx={{ flex: { xs: 1, sm: "none" } }}
          >
            Approve
          </Button>
          <Button color="inherit" disabled={busy} onClick={() => setRejecting(true)} sx={{ color: "text.secondary" }}>
            Reject
          </Button>
        </Box>
      </Stack>

      <Dialog open={rejecting} onClose={() => setRejecting(false)} fullWidth maxWidth="xs">
        <DialogTitle>Reject “{p.title}”?</DialogTitle>
        <DialogContent>
          <Typography variant="body2" color="text.secondary" sx={{ mb: 1.5 }}>
            Nothing in it runs. {p.proposedBy} sees the note.
          </Typography>
          <TextField
            autoFocus
            fullWidth
            multiline
            minRows={2}
            label="Why (optional)"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setRejecting(false)}>Cancel</Button>
          <Button
            color="error"
            variant="contained"
            disabled={reject.isPending}
            onClick={() => reject.mutate({ id: p.id, note }, { onSuccess: () => setRejecting(false) })}
          >
            Reject
          </Button>
        </DialogActions>
      </Dialog>
    </Paper>
  );
}

function DecidedCard({ p }: { p: ProposalView }) {
  const [open, setOpen] = useState(p.state === "failed");
  return (
    <Paper data-proposal={p.id} sx={{ px: { xs: 1.75, sm: 2 }, py: 1.25 }}>
      <Box sx={{ display: "flex", alignItems: "center", gap: 1 }}>
        <Chip label={p.state} size="small" color={STATE_TONE[p.state]} variant="outlined" />
        <Typography variant="body2" sx={{ fontWeight: 600, flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>
          {p.title}
        </Typography>
        <IconButton size="small" onClick={() => setOpen((o) => !o)} aria-label={open ? "Hide details" : "Show details"}>
          {open ? <KeyboardArrowUpIcon fontSize="small" /> : <KeyboardArrowDownIcon fontSize="small" />}
        </IconButton>
      </Box>
      <Typography variant="caption" color="text.secondary" component="div" sx={{ mt: 0.25 }}>
        {p.proposedBy} · {p.state === "rejected" ? "rejected" : "approved"}
        {p.decidedBy ? ` by ${p.decidedBy}` : ""} {ago(p.decidedAt)}
      </Typography>
      {p.note ? (
        <Typography variant="body2" sx={{ mt: 0.75 }} color={p.state === "failed" ? "error.main" : "text.primary"}>
          {p.note}
        </Typography>
      ) : null}
      <Collapse in={open} unmountOnExit>
        <Stack spacing={1.25} sx={{ mt: 1.25, pt: 1.25, borderTop: 1, borderColor: "divider" }}>
          <Typography variant="body2" color="text.secondary">
            {p.reason}
          </Typography>
          {p.ops.map((op, i) => (
            <OpBlock key={i} index={i} op={op} result={p.result?.[i]} />
          ))}
        </Stack>
      </Collapse>
    </Paper>
  );
}

function ProposerTokens() {
  const tokens = useProposerTokens();
  const create = useCreateProposerToken();
  const revoke = useRevokeProposerToken();
  const [name, setName] = useState("");
  const [minted, setMinted] = useState<string | null>(null);
  const live = (tokens.data?.tokens ?? []).filter((t) => !t.revokedAt);

  return (
    <Box>
      <Typography variant="h6" sx={{ fontWeight: 600, mb: 0.5 }}>
        Who can propose
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 1.5 }}>
        A proposer token can file proposals and read its own. It cannot change anything, read your config or approve.
      </Typography>
      {minted ? (
        <Alert
          severity="success"
          sx={{ mb: 1.5, "& .MuiAlert-message": { minWidth: 0, flex: 1 } }}
          action={
            <Tooltip title="Copy">
              <IconButton size="small" color="inherit" onClick={() => void navigator.clipboard?.writeText(minted)} aria-label="Copy token">
                <ContentCopyIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          }
          onClose={() => setMinted(null)}
        >
          Shown once. Give it to the agent as its HZ_TOKEN.
          <Box component="code" sx={{ display: "block", mt: 0.5, fontFamily: "monospace", overflowWrap: "anywhere" }}>
            {minted}
          </Box>
        </Alert>
      ) : null}
      {create.error ? (
        <Alert severity="error" sx={{ mb: 1.5 }}>
          {create.error.message}
        </Alert>
      ) : null}
      <Paper>
        {live.length === 0 ? (
          <Typography variant="body2" color="text.secondary" sx={{ px: 2, py: 1.5 }}>
            No proposer tokens.
          </Typography>
        ) : (
          live.map((t) => (
            <Box
              key={t.id}
              data-proposer-token={t.name}
              sx={{ display: "flex", alignItems: "center", gap: 1, px: 2, py: 1, borderBottom: 1, borderColor: "divider", "&:last-of-type": { borderBottom: 0 } }}
            >
              <Box sx={{ flex: 1, minWidth: 0 }}>
                <Typography variant="body2" sx={{ fontWeight: 600 }}>
                  {t.name}
                </Typography>
                <Typography variant="caption" color="text.secondary">
                  by {t.createdBy} · {t.lastUsedAt ? `used ${ago(t.lastUsedAt)}` : "never used"}
                </Typography>
              </Box>
              <Button size="small" color="error" disabled={revoke.isPending} onClick={() => revoke.mutate(t.id)}>
                Revoke
              </Button>
            </Box>
          ))
        )}
      </Paper>
      <Box
        component="form"
        onSubmit={(e) => {
          e.preventDefault();
          if (!name.trim()) return;
          create.mutate(name.trim(), {
            onSuccess: (r) => {
              setMinted(r.token);
              setName("");
            },
          });
        }}
        sx={{ display: "flex", gap: 1, mt: 1.5, flexWrap: "wrap" }}
      >
        <TextField size="small" label="Name, e.g. claude" value={name} onChange={(e) => setName(e.target.value)} sx={{ flex: 1, minWidth: 180 }} />
        <Button type="submit" variant="outlined" disabled={!name.trim() || create.isPending}>
          New proposer token
        </Button>
      </Box>
    </Box>
  );
}

function ProposalsPage() {
  const q = useProposals();
  const all = q.data?.proposals ?? [];
  const pending = all.filter((p) => p.state === "pending");
  const decided = all.filter((p) => p.state !== "pending");

  return (
    <Box sx={{ maxWidth: 820 }}>
      <Typography variant="h5" sx={{ fontWeight: 600 }}>
        Proposals
      </Typography>
      <Typography variant="body2" color="text.secondary" sx={{ mb: 3 }}>
        Changes an agent asked for. None of it has happened: a proposal runs only when you approve it with your current
        code.
      </Typography>

      {q.isLoading ? (
        <CircularProgress size={24} />
      ) : q.error ? (
        <Alert severity="error">Could not load proposals: {q.error.message}</Alert>
      ) : (
        <Stack spacing={1.5} sx={{ mb: 4 }} data-proposals-pending-list>
          {pending.length === 0 ? (
            <Paper sx={{ px: 2, py: 3, textAlign: "center" }}>
              <Typography variant="body2" color="text.secondary">
                Nothing waiting for you.
              </Typography>
            </Paper>
          ) : (
            pending.map((p) => <PendingCard key={p.id} p={p} />)
          )}
        </Stack>
      )}

      {decided.length > 0 ? (
        <Box sx={{ mb: 4 }}>
          <Typography variant="h6" sx={{ fontWeight: 600, mb: 1.5 }}>
            Decided
          </Typography>
          <Stack spacing={1}>
            {decided.map((p) => (
              <DecidedCard key={p.id} p={p} />
            ))}
          </Stack>
        </Box>
      ) : null}

      <ProposerTokens />
    </Box>
  );
}

export const Route = createFileRoute("/proposals")({
  component: ProposalsPage,
});
