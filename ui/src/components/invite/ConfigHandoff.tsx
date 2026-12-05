import { useState } from "react";
import { Alert, Box, Button, Collapse, Typography } from "@mui/material";

/**
 * Getting a WireGuard config onto the device that is showing it — usually a
 * phone (the invite and re-key pages).
 *
 * The Android and iOS apps take a file ("+ → Import from file or archive") or
 * a QR code, and have no link to import from. A phone cannot scan its own
 * screen, so the download comes first and the QR waits behind a button for the
 * case of another device showing it. The text, for typing in by hand, comes
 * last, wrapped so it fits a phone.
 */

/** A file name the WireGuard apps take as the tunnel name: at most 15 of
 * [a-zA-Z0-9_=+.-], then ".conf". */
export function tunnelFileName(name: string): string {
  const base = name.replace(/[^a-zA-Z0-9_=+.-]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 15) || "wg-tunnel";
  return `${base}.conf`;
}

export function downloadConfig(config: string, name: string): void {
  const blob = new Blob([config], { type: "application/octet-stream" });
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = tunnelFileName(name);
  a.click();
  URL.revokeObjectURL(a.href);
}

export function ConfigHandoff({ name, config, qrSvg }: { name: string; config: string; qrSvg?: string }) {
  const [showQR, setShowQR] = useState(false);
  const [showText, setShowText] = useState(false);
  const file = tunnelFileName(name);
  return (
    <Box>
      <Alert severity="warning" sx={{ mb: 2 }}>
        Save this now. It holds this device's private key, which exists only on this page: hz never had it, and cannot
        show it again.
      </Alert>
      <Button variant="contained" size="large" fullWidth onClick={() => downloadConfig(config, name)} data-config-download>
        Download {file}
      </Button>
      <Typography variant="body2" color="text.secondary" sx={{ mt: 1, mb: 2 }}>
        Then in the WireGuard app: <strong>+</strong> → <strong>Import from file or archive</strong>, and pick{" "}
        <strong>{file}</strong> from Downloads.
      </Typography>
      <Box sx={{ display: "flex", gap: 1, flexWrap: "wrap" }}>
        {qrSvg ? (
          <Button size="small" variant="outlined" onClick={() => setShowQR((v) => !v)}>
            {showQR ? "Hide QR code" : "Show QR code (for another device to scan)"}
          </Button>
        ) : null}
        <Button size="small" variant="outlined" onClick={() => setShowText((v) => !v)}>
          {showText ? "Hide config text" : "Show config text"}
        </Button>
      </Box>
      {qrSvg ? (
        <Collapse in={showQR}>
          <Box
            sx={{ bgcolor: "#fff", p: 1, mt: 2, borderRadius: 1, width: "fit-content", maxWidth: "100%", "& svg": { display: "block", maxWidth: "100%", height: "auto" } }}
            data-testid="invite-qr"
            dangerouslySetInnerHTML={{ __html: qrSvg }}
          />
        </Collapse>
      ) : null}
      <Collapse in={showText}>
        <Box
          component="pre"
          sx={{ p: 1, mt: 2, mb: 0, bgcolor: "action.hover", fontSize: 13, whiteSpace: "pre-wrap", wordBreak: "break-all" }}
        >
          {config}
        </Box>
      </Collapse>
    </Box>
  );
}

/** The page frame both pages use: a card on a wide screen, the whole width on
 * a phone. */
export const pageFrameSx = { maxWidth: 600, mx: "auto", mt: { xs: 0, sm: 6 }, px: { xs: 0, sm: 2 } } as const;
export const pageCardSx = { borderRadius: { xs: 0, sm: 1 } } as const;
export const pageContentSx = { p: { xs: 2, sm: 3 } } as const;
export const pageTitleSx = { fontSize: { xs: "1.4rem", sm: "1.5rem" } } as const;
