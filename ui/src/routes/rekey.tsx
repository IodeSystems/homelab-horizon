import { useCallback, useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import QRCode from "qrcode";
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  CircularProgress,
  FormControlLabel,
  Radio,
  RadioGroup,
  TextField,
  Typography,
} from "@mui/material";
import { apiFetch } from "../api/client";
import type { SelfRekeyResp, SelfRekeyStatusResp } from "../api/generated-types";
import { fillConfig, generateWGKeyPair, x25519Unavailable } from "../components/invite/keygen";

// A VPN client re-keys itself, in place (internal/server/rekey_self.go).
//
// Opened ON the device, THROUGH its tunnel: hz knows the device by the
// address it comes from. The new key is made on the device — in the WireGuard
// app, with `wg genkey`, or here in the browser — and hz gets the public half
// only. It takes the device's place on its first connection; until then the
// old key keeps working. The owner's authenticator code is required, because
// whoever stole the old key holds this tunnel too.

export type KeySource = "app" | "browser";

export type RekeyState =
  | { kind: "loading" }
  | { kind: "offvpn" }
  | { kind: "ready"; status: SelfRekeyStatusResp; error?: string }
  | { kind: "working"; status: SelfRekeyStatusResp }
  | { kind: "staged"; status: SelfRekeyStatusResp; staged: SelfRekeyResp; config?: string; qrSvg?: string }
  | { kind: "done"; name: string; publicKey: string };

const short = (k: string) => (k.length > 8 ? `${k.slice(0, 8)}…` : k);

export function RekeyView({
  state,
  source,
  onSource,
  publicKey,
  onPublicKey,
  username,
  onUsername,
  code,
  onCode,
  onStage,
}: {
  state: RekeyState;
  source: KeySource;
  onSource: (s: KeySource) => void;
  publicKey: string;
  onPublicKey: (s: string) => void;
  username: string;
  onUsername: (s: string) => void;
  code: string;
  onCode: (s: string) => void;
  onStage: () => void;
}) {
  const body = (() => {
    switch (state.kind) {
      case "loading":
        return <CircularProgress size={24} />;
      case "offvpn":
        return (
          <Alert severity="info">
            Open this page on the device you want to re-key, while it is connected to the VPN: hz knows the device by
            the tunnel it comes through.
          </Alert>
        );
      case "done":
        return (
          <Alert severity="success" data-rekey-done>
            Done. <strong>{state.name}</strong> now uses key {short(state.publicKey)}, and the old key no longer
            connects. If you imported the new config as a second tunnel, delete the old one.
          </Alert>
        );
      case "staged":
        return (
          <>
            <Typography sx={{ mb: 2 }}>
              <strong>{state.staged.name}</strong> ({state.staged.address}): new key {short(state.staged.pending.publicKey)}{" "}
              is staged until {new Date(state.staged.pending.expiresAt).toLocaleString()}.
            </Typography>
            {state.config ? (
              <>
                <Alert severity="warning" sx={{ mb: 2 }}>
                  Save this now. It holds the new private key, which exists only on this page.
                </Alert>
                {state.qrSvg ? (
                  <Box
                    sx={{ bgcolor: "#fff", p: 1, display: "inline-block", borderRadius: 1, mb: 2 }}
                    dangerouslySetInnerHTML={{ __html: state.qrSvg }}
                  />
                ) : null}
                <Box component="pre" sx={{ p: 1, bgcolor: "action.hover", overflowX: "auto", fontSize: 13, mb: 2 }}>
                  {state.config}
                </Box>
                <Box sx={{ display: "flex", justifyContent: "flex-end", mb: 2 }}>
                  <Button
                    variant="contained"
                    onClick={() => {
                      const blob = new Blob([state.config ?? ""], { type: "application/octet-stream" });
                      const a = document.createElement("a");
                      a.href = URL.createObjectURL(blob);
                      a.download = `${state.staged.name}.conf`;
                      a.click();
                      URL.revokeObjectURL(a.href);
                    }}
                  >
                    Download {state.staged.name}.conf
                  </Button>
                </Box>
                <Typography variant="body2">
                  Import it into WireGuard, switch from the old tunnel to the new one, and connect.
                </Typography>
              </>
            ) : (
              <Typography variant="body2">
                Now save the tunnel in your WireGuard app with the new private key, and reconnect.
              </Typography>
            )}
            <Box sx={{ display: "flex", gap: 1, alignItems: "center", mt: 2 }}>
              <CircularProgress size={16} />
              <Typography variant="body2" color="text.secondary">
                Waiting for the new key's first connection. When it connects, hz moves this device to it and the old key
                stops working. This page may lose its connection for a moment while you switch.
              </Typography>
            </Box>
          </>
        );
      case "ready":
      case "working": {
        const st = state.status;
        const busy = state.kind === "working";
        const keyOK = source === "browser" || /^[A-Za-z0-9+/]{43}=$/.test(publicKey.trim());
        return (
          <>
            {state.kind === "ready" && state.error ? (
              <Alert severity="error" sx={{ mb: 2 }}>
                {state.error}
              </Alert>
            ) : null}
            <Typography sx={{ mb: 1 }}>
              This device: <strong>{st.name}</strong> ({st.address}), key {short(st.publicKey ?? "")}
            </Typography>
            {st.pending ? (
              <Alert severity="info" sx={{ mb: 2 }}>
                Key {short(st.pending.publicKey)} is already staged (by {st.pending.by}) until{" "}
                {new Date(st.pending.expiresAt).toLocaleString()}. Staging another replaces it.
              </Alert>
            ) : null}
            <Typography variant="body2" sx={{ mb: 2 }}>
              The new key is made on this device; hz gets only its public half. It takes this device's place on its first
              connection, keeping the name, address and access. Until then the current key keeps working.
            </Typography>
            <RadioGroup value={source} onChange={(e) => onSource(e.target.value as KeySource)} sx={{ mb: 1 }}>
              <FormControlLabel value="app" control={<Radio />} label="I made the key in my WireGuard app (or with wg genkey)" />
              <FormControlLabel value="browser" control={<Radio />} label="Make the key here, and give me a new config" />
            </RadioGroup>
            {source === "app" ? (
              <>
                <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>
                  In the WireGuard app, edit this tunnel and tap the generate button by the private key, then copy the
                  public key it shows (do not save yet). On a computer: <code>wg genkey | tee new.key | wg pubkey</code>.
                </Typography>
                <TextField
                  fullWidth
                  label="New PUBLIC key"
                  value={publicKey}
                  onChange={(e) => onPublicKey(e.target.value)}
                  error={publicKey !== "" && !keyOK}
                  helperText={publicKey !== "" && !keyOK ? "A WireGuard public key is 44 characters of base64" : " "}
                  slotProps={{ htmlInput: { spellCheck: false, autoCapitalize: "off" } }}
                  sx={{ mb: 1 }}
                />
              </>
            ) : null}
            <TextField
              fullWidth
              label={st.owner ? `Username (this device is ${st.owner}'s)` : "Username"}
              value={username}
              onChange={(e) => onUsername(e.target.value)}
              autoComplete="username"
              sx={{ mb: 2 }}
            />
            <TextField
              fullWidth
              label="Code from your authenticator app"
              value={code}
              onChange={(e) => onCode(e.target.value)}
              autoComplete="one-time-code"
              slotProps={{ htmlInput: { inputMode: "numeric" } }}
              sx={{ mb: 2 }}
            />
            <Box sx={{ display: "flex", justifyContent: "flex-end" }}>
              <Button variant="contained" onClick={onStage} disabled={busy || !keyOK || !username.trim() || !code.trim()}>
                {busy ? "Staging…" : "Stage new key"}
              </Button>
            </Box>
          </>
        );
      }
    }
  })();
  return (
    <Box sx={{ maxWidth: 600, mx: "auto", mt: 6, px: 2 }}>
      <Card>
        <CardContent>
          <Typography variant="h5" gutterBottom>
            Re-key this VPN device
          </Typography>
          {body}
        </CardContent>
      </Card>
    </Box>
  );
}

function RekeyPage() {
  const [state, setState] = useState<RekeyState>({ kind: "loading" });
  const [source, setSource] = useState<KeySource>("app");
  const [publicKey, setPublicKey] = useState("");
  const [username, setUsername] = useState("");
  const [code, setCode] = useState("");

  const load = useCallback(async () => {
    const status = await apiFetch<SelfRekeyStatusResp>("/vpn/self/rekey");
    return status;
  }, []);

  useEffect(() => {
    let live = true;
    load()
      .then((status) => {
        if (!live) return;
        if (!status.name) return setState({ kind: "offvpn" });
        if (status.owner) setUsername(status.owner);
        setState({ kind: "ready", status });
      })
      .catch(() => live && setState({ kind: "offvpn" }));
    return () => {
      live = false;
    };
  }, [load]);

  // While staged, watch for the swap. Errors are expected: the tunnel drops
  // while the device switches keys.
  useEffect(() => {
    if (state.kind !== "staged") return;
    const want = state.staged.pending.publicKey;
    const name = state.staged.name;
    const t = setInterval(() => {
      load()
        .then((s) => {
          if (s.publicKey === want) setState({ kind: "done", name, publicKey: want });
        })
        .catch(() => {});
    }, 3000);
    return () => clearInterval(t);
  }, [state, load]);

  const stage = async () => {
    if (state.kind !== "ready") return;
    const status = state.status;
    setState({ kind: "working", status });
    try {
      let pair: { privateKey: string; publicKey: string } | undefined;
      if (source === "browser") {
        const why = await x25519Unavailable();
        if (why) throw new Error(why);
        pair = await generateWGKeyPair();
      }
      const staged = await apiFetch<SelfRekeyResp>("/vpn/self/rekey", {
        method: "POST",
        body: JSON.stringify({ publicKey: pair ? pair.publicKey : publicKey.trim(), username: username.trim(), code: code.trim() }),
      });
      setCode("");
      if (pair) {
        const config = fillConfig(staged.config, pair.privateKey);
        const qrSvg = await QRCode.toString(config, { type: "svg", margin: 1, width: 240 }).catch(() => "");
        setState({ kind: "staged", status, staged, config, qrSvg });
      } else {
        setState({ kind: "staged", status, staged });
      }
    } catch (e) {
      setCode("");
      setState({ kind: "ready", status, error: (e as Error).message });
    }
  };

  return (
    <RekeyView
      state={state}
      source={source}
      onSource={setSource}
      publicKey={publicKey}
      onPublicKey={setPublicKey}
      username={username}
      onUsername={setUsername}
      code={code}
      onCode={setCode}
      onStage={stage}
    />
  );
}

export const Route = createFileRoute("/rekey")({
  component: RekeyPage,
});
