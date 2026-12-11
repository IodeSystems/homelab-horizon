import { Box, Button, CircularProgress, Tooltip } from "@mui/material";
import SyncIcon from "@mui/icons-material/Sync";
import { useSyncContext } from "./SyncProvider";
import { usePendingChanges } from "../api/hooks";

// SyncButton is the single Sync control, in the app bar on every screen.
//
// A Sync that is due is a CALL TO ACTION, not a warning: nothing is wrong, the
// operator has unpublished changes. So the pending state is the solid accent
// button with the count in its label ("Sync · 3"), visible from anywhere, and
// the idle state is a plain outlined button. It used to be an animated amber
// ring plus a warning-coloured badge, which read as an alarm on every screen
// for as long as a change sat unsynced.
export default function SyncButton() {
  const { startSync, isSyncing } = useSyncContext();
  const { data: pending } = usePendingChanges();

  const count = pending?.count ?? 0;
  const hasPending = !!pending?.hasPending && !isSyncing;

  const tip = hasPending
    ? `${count} unsynced change${count === 1 ? "" : "s"} since last sync — Sync to publish DNS & certs`
    : "Sync all services";

  return (
    <Tooltip title={tip}>
      <Button
        variant={hasPending ? "contained" : "outlined"}
        color={hasPending ? "primary" : "inherit"}
        startIcon={isSyncing ? <CircularProgress size={16} color="inherit" /> : <SyncIcon />}
        onClick={startSync}
        disabled={isSyncing}
        aria-label={hasPending ? `Sync, ${count} pending` : "Sync"}
        sx={{ flexShrink: 0, ...(hasPending ? {} : { color: "text.secondary", borderColor: "divider" }) }}
      >
        {isSyncing ? "Syncing…" : "Sync"}
        {hasPending && count > 0 ? (
          <Box
            component="span"
            data-sync-pending={count}
            sx={{
              ml: 1,
              px: 0.75,
              minWidth: 20,
              borderRadius: 10,
              fontSize: "0.75rem",
              fontWeight: 700,
              lineHeight: "20px",
              textAlign: "center",
              bgcolor: "rgba(0,0,0,0.22)",
            }}
          >
            {count}
          </Box>
        ) : null}
      </Button>
    </Tooltip>
  );
}
